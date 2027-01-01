package personas

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/antifailure/antifailure/engine/internal/db/triggers"
)

// Emptying the tables that hold live logins.
//
// Masking rewrites a customer's name and leaves the row that still signs in as
// them, because a token is not personal data by any rule a scan applies. This is
// apart from making accounts on purpose. It used to be the last step of that, so a
// project whose personas needed no account kept every real session.

// sessionShape is a table of a framework's, known by its name and its columns. Both
// have to match, because an application may call its own tutoring hours sessions.
// Names are compared in lower case and without underscores.
//
// only is set for a shape made of plain words. It lists every column a framework gives
// that table, and one more column means that the table is the application's own.
type sessionShape struct{ names, columns, only []string }

var sessionNames = []string{"session", "sessions", "usersession", "usersessions", "authsession", "authsessions"}

var sessionShapes = []sessionShape{
	{sessionNames, []string{"sessiontoken"}, nil},                                           // Auth.js: Prisma, Drizzle, Postgres
	{sessionNames, []string{"token", "userid", "expiresat", "ipaddress", "useragent"}, nil}, // Better Auth, which lets an application add columns
	{sessionNames, []string{"token", "userid", "expiresat"}, []string{"id", "token", "userid", "expiresat", "createdat", "updatedat",
		"ipaddress", "useragent", "impersonatedby", "activeorganizationid", "activeteamid"}}, // the same, made by hand
	{sessionNames, []string{"sid", "sess"}, nil},                                                                 // connect-pg-simple
	{sessionNames, []string{"sessionid", "data", "createdat", "updatedat"}, nil},                                 // Rails activerecord-session_store
	{sessionNames, []string{"sessionid", "data"}, []string{"id", "sessionid", "data", "createdat", "updatedat"}}, // the same, without both times
	{sessionNames, []string{"id", "payload", "lastactivity"}, nil},                                               // Laravel
	{[]string{"djangosession"}, []string{"sessionkey", "sessiondata"}, nil},                                      // Django
	{[]string{"authtokentoken"}, []string{"key", "userid"}, nil},                                                 // Django REST framework
	{[]string{"verificationtoken", "verificationtokens"}, []string{"identifier", "token"}, nil},                  // Auth.js
	{[]string{"verification", "verifications"}, []string{"identifier", "value", "expiresat"}, []string{"id", "identifier", "value",
		"expiresat", "createdat", "updatedat"}}, // Better Auth
	{[]string{"personalaccesstokens"}, []string{"tokenableid", "token"}, nil},                                               // Laravel Sanctum
	{[]string{"passwordresettokens", "passwordresets"}, []string{"email", "token"}, nil},                                    // Laravel
	{[]string{"oauthaccesstokens"}, []string{"userid", "clientid", "revoked"}, nil},                                         // Laravel Passport
	{[]string{"oauthauthcodes"}, []string{"userid", "clientid", "revoked"}, nil},                                            // Laravel Passport
	{[]string{"oauthrefreshtokens"}, []string{"accesstokenid", "revoked"}, nil},                                             // Laravel Passport
	{[]string{"oauthaccesstokens", "oauthaccessgrants"}, []string{"resourceownerid", "token"}, nil},                         // Doorkeeper
	{[]string{"userstokens", "usertokens"}, []string{"userid", "token", "context"}, nil},                                    // Phoenix
	{sessionNames, []string{"id", "userid", "expiresat"}, []string{"id", "userid", "expiresat", "secrethash", "createdat"}}, // Lucia
}

// accountNames are the tables in which Auth.js and Better Auth link a person to a
// provider. The row is needed to sign in, so it stays, and only its tokens go.
var accountNames = []string{"account", "accounts"}

var accountTokens = []string{"accesstoken", "refreshtoken", "idtoken", "sessionstate"}

// SessionRules is what the manifest says about these tables.
type SessionRules struct {
	// Named are emptied as well, and Kept are never touched.
	Named, Kept []string
	// Adapters are the schemes the manifest names. Their tables are taken without asking
	// the database whether the scheme is in use.
	Adapters []string
	// Refresh says that a masked copy is being made. A superuser's masking deletes all of the
	// planner's statistics then, so those of a session need not be replaced before.
	Refresh bool
	// Ours were emptied before, and the sessions in them now were made by this run. They
	// are left as they are and looked at.
	Ours []string
	// Before is what EmptiedSessions.Ours was the last time. With it, rows that have come
	// to these tables since are counted.
	Before []OurRows
}

// TableRows is a table and a number of its rows.
type TableRows struct {
	Table string `json:"table"`
	Rows  int64  `json:"rows"`
}

// EmptiedSessions is what was done, and what was not.
type EmptiedSessions struct {
	// Tables were emptied, with the rows they had. One that was empty already is here
	// with none.
	Tables []TableRows `json:"emptied,omitempty"`
	// Removed lost rows with them, because a foreign key says ON DELETE CASCADE.
	Removed []TableRows `json:"removed_with_them,omitempty"`
	// Unlinked kept their rows and lost the reference to a session.
	Unlinked []string `json:"unlinked,omitempty"`
	// Cleared kept their rows and lost the tokens in them.
	Cleared []TableRows `json:"tokens_cleared,omitempty"`
	// Kept would have been emptied, and the manifest keeps them.
	Kept []string `json:"kept,omitempty"`
	// Unknown have rows and look like they hold logins, and nothing here knows them.
	// They are not touched. Whether they hold logins is not to be guessed.
	Unknown []string `json:"not_emptied,omitempty"`
	// Columns have a name that says they let somebody sign in, and no masking rule
	// changes them, as schema.table.column. They are not touched either.
	Columns []string `json:"columns_not_cleared,omitempty"`
	// Unread could not be read, so nothing can be said about them.
	Unread []string `json:"not_read,omitempty"`
	// Missing are the names in auth.sessions that the database has no table for.
	Missing []string `json:"missing,omitempty"`
	// Alike gives for one of Missing the table whose name differs only in upper and lower case.
	Alike map[string]string `json:"-"`
	// Views are stored views with rows that call a function of the application, so nobody can
	// say whether they read one of the tables. Or they can store the planner's statistics.
	Views []string `json:"-"`
	// Ours are the tables of SessionRules.Ours with the rows they have.
	Ours []OurRows `json:"-"`
	// Touched are the tables that hold logins, emptied now or before, and those that lose
	// rows or a reference with them. A stored view can hold a copy of what was in one.
	Touched []uint32 `json:"-"`
	// Taken is what is gone, counted in each column.
	Taken []Taken `json:"-"`
}

// Taken is how many records of a table are gone, or how many filled values of one column
// when Column is set.
type Taken struct {
	Table, Column string
	Count         int64
	How           How
}

// How is what took a record or a value.
type How int

const (
	// WithSession is a record that is a session or went with one.
	WithSession How = iota
	// SessionReference is a value that was the reference to a session.
	SessionReference
	// FurtherReference is one that was the reference to a record that went with a session.
	FurtherReference
	// ProviderToken is a token of an account.
	ProviderToken
)

// Names are the tables that were emptied.
func (e EmptiedSessions) Names() []string {
	out := make([]string, len(e.Tables))
	for i, t := range e.Tables {
		out[i] = t.Table
	}
	return out
}

// Found reports whether there was a session or a token to remove.
func (e EmptiedSessions) Found() bool {
	return slices.ContainsFunc(slices.Concat(e.Tables, e.Cleared), func(t TableRows) bool { return t.Rows > 0 })
}

type sessionTable struct {
	oid     uint32
	name    string // quoted, for a statement
	plain   string // schema.table, for a reader
	columns []string
	// required says of each column whether it is NOT NULL.
	required []bool
	foreign  bool
	// partition is set for one that belongs to a parent. It counts only when it is named.
	partition bool
	// forced says that its policies bind this role although the role owns it.
	forced bool
}

// sessionLockWait bounds the wait for an application that is using a table.
const sessionLockWait = 30 * time.Second

// EmptySessions empties every table that can hold somebody's login: those of the
// frameworks above that the database has, and those the manifest names.
//
// The application's own triggers and rules are held back meanwhile, because one that keeps
// a history would write the tokens down again in a table that nobody empties.
//
// It is one transaction, so a failure leaves nothing half done and the caller can
// refuse the environment. TRUNCATE ... CASCADE is not used. It empties every table
// that references a session, an application's own carts included, whole and without
// a word. Where such a table exists, the sessions are deleted instead, so its
// foreign key does what the application declared for a session that ends.
//
// An error says what was done, to which table, and the SQLSTATE. It never repeats what the
// database said, because that can be a value of a row.
func EmptySessions(ctx context.Context, conn *pgx.Conn, rules SessionRules) (EmptiedSessions, error) {
	out, err := emptySessions(ctx, conn, rules)
	return out, withoutValues(err)
}

// refusal is an error of the database without its words. The cause stays, because whether
// to try again depends on it.
type refusal struct {
	says  string
	cause error
}

func (r *refusal) Error() string { return r.says }
func (r *refusal) Unwrap() error { return r.cause }

func withoutValues(err error) error {
	var said *pgconn.PgError
	if !errors.As(err, &said) {
		return err
	}
	says := strings.ReplaceAll(err.Error(), said.Error(), "the database refused (SQLSTATE "+said.Code+")")
	if said.Message != "" && strings.Contains(says, said.Message) {
		says = "the database refused (SQLSTATE " + said.Code + ")"
	}
	return &refusal{says, err}
}

func emptySessions(ctx context.Context, conn *pgx.Conn, rules SessionRules) (EmptiedSessions, error) {
	var out EmptiedSessions
	tx, err := conn.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL lock_timeout = %d", sessionLockWait.Milliseconds())); err != nil {
		return out, err
	}
	// A policy that hides rows from this role would make a delete leave them and
	// report success. With this it is an error. An owner can lift it, see liftForce.
	if _, err := tx.Exec(ctx, "SET LOCAL row_security = off"); err != nil {
		return out, err
	}
	all, err := readTables(ctx, tx)
	if err != nil {
		return out, fmt.Errorf("reading the tables: %w", err)
	}
	alike := map[string]string{}
	find := func(names []string) (found map[uint32]bool, missing []string, err error) {
		found = map[uint32]bool{}
		for _, name := range names {
			want, err := parseTable(name)
			if err != nil {
				return nil, nil, err
			}
			plain := want.Schema + "." + want.Name
			if i := slices.IndexFunc(all, func(t sessionTable) bool { return t.plain == plain }); i >= 0 {
				found[all[i].oid] = true
			} else {
				missing = append(missing, name)
				if i := slices.IndexFunc(all, func(t sessionTable) bool { return strings.EqualFold(t.plain, plain) }); i >= 0 {
					alike[name] = all[i].plain
				}
			}
		}
		return found, missing, nil
	}
	named, missing, err := find(rules.Named)
	if err != nil {
		return out, err
	}
	for _, name := range missing {
		if err := isNowhere(ctx, tx, name); err != nil {
			return out, err
		}
	}
	out.Missing = missing
	if len(alike) > 0 {
		out.Alike = alike
	}
	alike = map[string]string{}
	kept, _, err := find(rules.Kept)
	if err != nil {
		return out, err
	}
	ours, _, err := find(rules.Ours)
	if err != nil {
		return out, err
	}

	wanted := map[uint32]sessionTable{}
	var tables, accounts, left []sessionTable
	for _, t := range all {
		if t.partition && !named[t.oid] && !ours[t.oid] {
			continue // Its parent stands for it.
		}
		account := isAccount(t)
		known := named[t.oid] || holdsLogins(t, all, rules.Adapters)
		switch {
		case ours[t.oid]:
			left = append(left, t)
		case kept[t.oid]:
			if known || account {
				out.Kept = append(out.Kept, t.plain)
			}
		case known && t.foreign:
			// Its rows are on another server, which can be production's.
			return out, fmt.Errorf("%s reads its rows from another server, so it is not part of this copy", t.plain)
		case known:
			wanted[t.oid] = t
			tables = append(tables, t)
		case account && !t.foreign:
			accounts = append(accounts, t)
		case soundsLikeLogins(t):
			if err := lookAtUnknown(ctx, tx, t, &out); err != nil {
				return out, err
			}
		}
	}
	slices.Sort(out.Kept)
	slices.Sort(out.Unknown)
	slices.Sort(out.Unread)
	byName := func(a, b sessionTable) int { return strings.Compare(a.plain, b.plain) }
	slices.SortFunc(tables, byName)
	slices.SortFunc(accounts, byName)

	if err := keepsItsRows(ctx, tx, wanted, kept); err != nil {
		return out, err
	}
	outside, err := referencesFromOutside(ctx, tx, wanted)
	if err != nil {
		return out, fmt.Errorf("reading the foreign keys: %w", err)
	}
	for _, t := range slices.Concat(tables, accounts) {
		out.Touched = append(out.Touched, t.oid)
	}
	for _, r := range outside {
		out.Touched = append(out.Touched, r.oid)
	}
	forceAgain, err := liftForce(ctx, tx, all, slices.Concat(tables, left), accounts, outside)
	if err != nil {
		return out, err
	}
	putBack, err := holdBackTriggers(ctx, tx, tables, accounts, outside)
	if err != nil {
		return out, err
	}
	for _, t := range accounts {
		rows, err := clearTokens(ctx, tx, t, &out)
		if err != nil {
			return out, err
		}
		if rows > 0 {
			out.Cleared = append(out.Cleared, TableRows{t.plain, rows})
		}
	}
	if len(tables) > 0 {
		renew, err := tablesToRenew(ctx, tx, all, tables, outside, rules.Refresh)
		if err != nil {
			return out, err
		}
		if err := emptyTables(ctx, tx, all, tables, outside, renew, &out); err != nil {
			return out, err
		}
	}
	for _, t := range left {
		rows, err := lookAtOurs(ctx, tx, t, rules.Before)
		if err != nil {
			return out, fmt.Errorf("reading %s: %w", t.plain, err)
		}
		out.Ours = append(out.Ours, rows)
	}
	// A table with a deferred check that has not run yet cannot be altered.
	if _, err := tx.Exec(ctx, "SET CONSTRAINTS ALL IMMEDIATE"); err != nil {
		return out, fmt.Errorf("checking the foreign keys to the emptied tables: %w", err)
	}
	if err := putBack(ctx); err != nil {
		return out, fmt.Errorf("putting the triggers back: %w", err)
	}
	if err := forceAgain(); err != nil {
		return out, err
	}
	return out, tx.Commit(ctx)
}

// isNowhere refuses a name in auth.sessions that the database has, and not as a table. A
// view shows the rows of tables that nobody named, so the sessions would stay in those. A
// name that is nowhere is only reported, because a migration can make that table later.
func isNowhere(ctx context.Context, tx pgx.Tx, name string) error {
	at, err := parseTable(name)
	if err != nil {
		return err
	}
	var kind string
	err = tx.QueryRow(ctx, `SELECT c.relkind::text FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = $1 AND c.relname = $2`, at.Schema, at.Name).Scan(&kind)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("looking for %s: %w", name, err)
	}
	is := "not a table that can be emptied"
	switch kind {
	case "v":
		is = "a view"
	case "m":
		is = "a materialized view"
	}
	return fmt.Errorf("%s, which auth.sessions names, is %s, so the sessions behind it cannot be removed. "+
		"If a migration of this change makes it, leave it out of that migration. Otherwise name the tables that hold its rows instead", name, is)
}

// keepsItsRows refuses to empty anything when a table that the manifest keeps would lose
// rows with that: it is a part of a session table, inherits from one, or a foreign key
// deletes its rows. Or it is above one that loses rows, which are its own rows as well.
// auth.keep_sessions is a promise.
func keepsItsRows(ctx context.Context, tx pgx.Tx, wanted map[uint32]sessionTable, kept map[uint32]bool) error {
	var table, with, via string
	var cascade, partition, above bool
	err := tx.QueryRow(ctx, `WITH RECURSIVE below AS (
		SELECT conrelid AS child, confrelid AS parent, true AS cascade FROM pg_constraint WHERE contype = 'f' AND confdeltype = 'c'
		UNION SELECT inhrelid, inhparent, false FROM pg_inherits),
	lost AS (
		SELECT o AS root, o, false AS cascade FROM unnest($1::oid[]) o
		UNION SELECT l.root, b.child, l.cascade OR b.cascade FROM lost l JOIN below b ON b.parent = l.o),
	shown AS (
		SELECT root, o, cascade, o AS via FROM lost
		UNION SELECT s.root, i.inhparent, s.cascade, s.via FROM shown s JOIN pg_inherits i ON i.inhrelid = s.o)
	SELECT kn.nspname || '.' || k.relname, rn.nspname || '.' || r.relname, vn.nspname || '.' || v.relname, l.cascade, k.relispartition, l.via <> l.o
	FROM shown l JOIN pg_class k ON k.oid = l.o JOIN pg_namespace kn ON kn.oid = k.relnamespace
	JOIN pg_class r ON r.oid = l.root JOIN pg_namespace rn ON rn.oid = r.relnamespace
	JOIN pg_class v ON v.oid = l.via JOIN pg_namespace vn ON vn.oid = v.relnamespace
	WHERE l.o = ANY ($2::oid[]) ORDER BY 6, 1, 2, 4, 3 LIMIT 1`,
		slices.Collect(maps.Keys(wanted)), slices.Collect(maps.Keys(kept))).Scan(&table, &with, &via, &cascade, &partition, &above)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("reading what goes with a session: %w", err)
	}
	why := table + " inherits from " + with
	switch {
	case above:
		why = "the rows of " + via + " are rows of " + table + " as well"
		if cascade {
			why += ", and a foreign key with ON DELETE CASCADE deletes them together with those of " + with
		}
	case cascade:
		why = "a foreign key with ON DELETE CASCADE deletes rows of " + table + " together with those of " + with
	case partition:
		why = table + " is a partition of " + with
	}
	return fmt.Errorf("auth.keep_sessions keeps %s, and it would lose rows when %s is emptied: %s. Nothing was emptied. "+
		"Take %s out of auth.keep_sessions, or add %s to it if that holds no sessions either", table, with, why, table, with)
}

// OurRows is a table whose sessions this run made itself.
type OurRows struct {
	Table string
	Rows  int64
	// Added is how many of the rows were not there before.
	Added int64

	oid uint32
	// key are the columns that tell one session from another, by number, because a
	// migration can rename one.
	key []int16
	// rows are the hashes of those values, and how often each is there.
	rows map[string]int
}

// lookAtOurs reads which sessions a table has. Only a hash of each leaves the database.
//
// What tells them apart are the columns of its unique indexes and every other one that can
// hold a token or a login. A time or a yes and no cannot, and a number only where it refers
// to a row or its name says that it is a person or a code. The application changes the
// others while it runs. They count only where there is nothing else.
//
// A column of that kind that was not one before can have been filled with anything, so a
// row with a value in it counts as added. The text that the column has by default is none.
func lookAtOurs(ctx context.Context, tx pgx.Tx, t sessionTable, before []OurRows) (OurRows, error) {
	out := OurRows{Table: t.plain, oid: t.oid, rows: map[string]int{}}
	was := slices.IndexFunc(before, func(b OurRows) bool { return b.oid == t.oid })
	rows, err := tx.Query(ctx, `SELECT a.attnum, a.attname::text, quote_ident(a.attname), y.typcategory NOT IN ('D', 'T', 'N', 'B') OR EXISTS (SELECT 1 FROM pg_index i
			WHERE i.indrelid = a.attrelid AND i.indisunique AND a.attnum = ANY (i.indkey::int2[])),
		y.typcategory = 'N', EXISTS (SELECT 1 FROM pg_constraint f WHERE f.conrelid = a.attrelid AND f.contype = 'f' AND a.attnum = ANY (f.conkey)),
		coalesce(pg_get_expr(d.adbin, d.adrelid), '')
		FROM pg_attribute a JOIN pg_type y ON y.oid = a.atttypid LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		WHERE a.attrelid = $1 AND a.attnum > 0 AND NOT a.attisdropped ORDER BY a.attnum`, t.oid)
	if err != nil {
		return out, err
	}
	var every, tell []int16
	names, filled := map[int16]string{}, map[int16]string{}
	var number int16
	var name, quoted, byDefault string
	var tells, isNumber, refers bool
	if _, err := pgx.ForEachRow(rows, []any{&number, &name, &quoted, &tells, &isNumber, &refers, &byDefault}, func() error {
		every, names[number] = append(every, number), quoted
		filled[number] = quoted + " IS NOT NULL AND " + quoted + "::text <> ''"
		if constant.MatchString(byDefault) {
			filled[number] += " AND " + quoted + "::text IS DISTINCT FROM (" + byDefault + ")::text"
		}
		if tells || isNumber && (refers || saysWho(name)) {
			tell = append(tell, number)
		}
		return nil
	}); err != nil {
		return out, err
	}
	brought := "false"
	switch {
	case was >= 0:
		out.key = before[was].key
		for _, n := range tell {
			if !slices.Contains(out.key, n) {
				brought += " OR " + filled[n]
			}
		}
	case len(tell) > 0:
		out.key = tell
	default:
		out.key = every
	}
	var columns []string
	for _, n := range out.key {
		if names[n] == "" {
			return out, errors.New("a column that tells its sessions apart was removed, so nobody can say whether they are the same")
		}
		columns = append(columns, names[n])
	}
	if rows, err = tx.Query(ctx, fmt.Sprintf(`SELECT encode(sha256(convert_to(ROW(%s)::text, 'UTF8')), 'hex'), %s FROM %s`,
		strings.Join(columns, ", "), brought, t.name)); err != nil {
		return out, err
	}
	var hash string
	var more bool
	if _, err := pgx.ForEachRow(rows, []any{&hash, &more}, func() error {
		out.Rows++
		out.rows[hash]++
		if was < 0 || more || out.rows[hash] > before[was].rows[hash] {
			out.Added++
		}
		return nil
	}); err != nil {
		return out, err
	}
	return out, nil
}

// constant matches a default that is one text or number, and calls nothing.
var constant = regexp.MustCompile(`^(?:'(?:[^']|'')*'::[\w ".\[\]]+(?:\(\d+\))?|-?[\d.]+|\(-[\d.]+\))$`)

// saysWho reports whether the name of a column of numbers says that the number is a person
// or lets one in. How many of them there are is neither.
func saysWho(column string) bool {
	name := bare(column)
	if strings.HasSuffix(name, "count") && !strings.HasSuffix(name, "account") {
		return false
	}
	return LetsSomebodyIn(column) || strings.HasSuffix(name, "code") || strings.HasSuffix(name, "pin") ||
		slices.ContainsFunc([]string{"user", "account", "member", "owner", "customer", "person", "profile", "identity", "login", "admin", "tokenable", "uid"},
			func(w string) bool { return strings.Contains(name, w) })
}

// holdBackTriggers keeps the application's triggers and rules from seeing what is removed.
// Its foreign keys go on working.
func holdBackTriggers(
	ctx context.Context, tx pgx.Tx, tables, accounts []sessionTable, outside []outsideReference,
) (func(context.Context) error, error) {
	var updated, deleted []string
	for _, t := range accounts {
		updated = append(updated, t.name)
	}
	for _, r := range outside {
		if r.direct && r.forbids() {
			updated = append(updated, r.table) // It loses the reference, see deleteSessions.
		}
	}
	for _, t := range tables {
		deleted = append(deleted, t.name)
	}
	return triggers.HoldBack(ctx, tx, updated, deleted, len(outside) == 0 && len(accounts) == 0)
}

// tablesToRenew are the tables that will have no row left, each before the ones it refers
// to. A superuser needs none of them while a masked copy is made, because the masking then
// deletes all statistics.
//
// A foreign key can take every row of another table along. Which ones is found by doing it
// once and taking it back.
func tablesToRenew(
	ctx context.Context, tx pgx.Tx, all, tables []sessionTable, outside []outsideReference, refresh bool,
) ([]sessionTable, error) {
	var super bool
	if err := tx.QueryRow(ctx, "SELECT rolsuper FROM pg_roles WHERE rolname = current_user").Scan(&super); err != nil || super && refresh {
		return nil, err
	}
	left := slices.Clone(tables)
	if len(outside) > 0 {
		trial, err := tx.Begin(ctx)
		if err != nil {
			return nil, err
		}
		defer func() { _ = trial.Rollback(context.WithoutCancel(ctx)) }()
		var would EmptiedSessions
		if err := emptyTables(ctx, trial, all, tables, outside, nil, &would); err != nil {
			return nil, err
		}
		for _, t := range all {
			if !slices.ContainsFunc(would.Removed, func(r TableRows) bool { return r.Table == t.plain }) {
				continue
			}
			var rows bool
			if err := trial.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+t.name+")").Scan(&rows); err != nil {
				return nil, fmt.Errorf("reading %s: %w", t.plain, err)
			}
			if !rows {
				left = append(left, t)
			}
		}
		if err := trial.Rollback(ctx); err != nil {
			return nil, err
		}
	}
	var out []sessionTable
	for len(left) > 0 {
		oids := make([]uint32, len(left))
		for i, t := range left {
			oids[i] = t.oid
		}
		var next uint32
		// Two that refer to each other have no order, and then the first is taken.
		if err := tx.QueryRow(ctx, `SELECT o FROM unnest($1::oid[]) WITH ORDINALITY u(o, n) ORDER BY EXISTS (SELECT 1 FROM pg_constraint f
			WHERE f.contype = 'f' AND f.confrelid = o AND f.conrelid <> o AND f.conrelid = ANY ($1::oid[])), n LIMIT 1`, oids).Scan(&next); err != nil {
			return nil, err
		}
		i := slices.Index(oids, next)
		out, left = append(out, left[i]), slices.Delete(left, i, i+1)
	}
	return out, nil
}

// renewStatistics replaces what the query planner noted about the rows of tables that are
// about to be emptied. It keeps the most common values of a column as they are, and so a
// real token. ANALYZE says nothing about an empty table, only a superuser may delete the
// notes, and a hosted database gives the auth tables to a role that is not ours. But from
// one row ANALYZE keeps no value. So all rows but one go first, and then that one.
//
// A table above or below one has notes about the same rows, so it is taken as well.
//
// Where this is refused the notes stay. The masking looks for them and stops, and so does
// masking.RefreshViewsOver on a branch.
func renewStatistics(ctx context.Context, tx pgx.Tx, tables []sessionTable) error {
	for _, t := range tables {
		err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
			var related string
			if err := sp.QueryRow(ctx, `WITH RECURSIVE up AS (SELECT $1::oid AS o UNION SELECT i.inhparent FROM pg_inherits i JOIN up ON i.inhrelid = o),
				down AS (SELECT $1::oid AS o UNION SELECT i.inhrelid FROM pg_inherits i JOIN down ON i.inhparent = o)
				SELECT string_agg(o::regclass::text, ', ') FROM (SELECT o FROM up UNION SELECT o FROM down) f`, t.oid).Scan(&related); err != nil {
				return err
			}
			for _, statement := range []string{
				"DELETE FROM %[1]s WHERE (tableoid, ctid) <> (SELECT tableoid, ctid FROM %[1]s LIMIT 1)", "ANALYZE %[2]s", "DELETE FROM %[1]s",
			} {
				if _, err := sp.Exec(ctx, fmt.Sprintf(statement, t.name, related)); err != nil {
					return err
				}
			}
			return nil
		})
		var refused *pgconn.PgError
		if err != nil && (!errors.As(err, &refused) || ctx.Err() != nil) {
			return err
		}
	}
	return nil
}

// liftForce lets the owner of these tables see and change every row in them. The login of
// a copy on the customer's own server owns its tables and may not bypass a policy, so FORCE
// ROW LEVEL SECURITY would stop every run there. The function it returns puts the force
// back, in the same transaction, so nobody else sees the table without it.
func liftForce(
	ctx context.Context, tx pgx.Tx, all, tables, accounts []sessionTable, outside []outsideReference,
) (func() error, error) {
	touched := append(slices.Clone(tables), accounts...)
	for _, t := range all {
		if slices.ContainsFunc(outside, func(r outsideReference) bool { return r.oid == t.oid }) {
			touched = append(touched, t)
		}
	}
	touched = slices.DeleteFunc(touched, func(t sessionTable) bool { return !t.forced })
	alter := func(how string) error {
		for _, t := range touched {
			if _, err := tx.Exec(ctx, "ALTER TABLE "+t.name+" "+how+" ROW LEVEL SECURITY"); err != nil {
				return fmt.Errorf("the row level security of %s: %w", t.plain, err)
			}
		}
		return nil
	}
	return func() error {
		return alter("FORCE")
	}, alter("NO FORCE")
}

// lookAtUnknown says that a table nobody knows has rows. One that cannot be read is
// said to be unread. It does not stop the run, because nothing says it holds logins.
func lookAtUnknown(ctx context.Context, tx pgx.Tx, t sessionTable, out *EmptiedSessions) error {
	if t.foreign {
		out.Unread = append(out.Unread, t.plain)
		return nil
	}
	var rows bool
	err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
		forceAgain, err := liftForce(ctx, sp, nil, []sessionTable{t}, nil, nil)
		if err != nil {
			return err
		}
		if err := sp.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+t.name+")").Scan(&rows); err != nil {
			return err
		}
		return forceAgain()
	})
	var refused *pgconn.PgError
	switch {
	case errors.As(err, &refused):
		out.Unread = append(out.Unread, t.plain)
	case err != nil:
		return fmt.Errorf("reading %s: %w", t.plain, err)
	case rows:
		out.Unknown = append(out.Unknown, t.plain)
	}
	return nil
}

// emptyTables empties them all, and proves it before anything is committed.
func emptyTables(
	ctx context.Context, tx pgx.Tx, all, tables []sessionTable, outside []outsideReference, renew []sessionTable, out *EmptiedSessions,
) error {
	count := func(name string) (n int64, err error) {
		err = tx.QueryRow(ctx, "SELECT count(*) FROM "+name).Scan(&n)
		return n, err
	}
	for _, t := range tables {
		n, err := count(t.name)
		if err != nil {
			return fmt.Errorf("reading %s: %w", t.plain, err)
		}
		out.Tables = append(out.Tables, TableRows{t.plain, n})
		out.take(t, n, filledValues(ctx, tx, t, nil), nil, nil)
	}
	if len(outside) == 0 {
		if err := renewStatistics(ctx, tx, renew); err != nil {
			return err
		}
		names := make([]string, len(tables))
		for i, t := range tables {
			names[i] = t.name
		}
		if _, err := tx.Exec(ctx, "TRUNCATE TABLE "+strings.Join(names, ", ")); err != nil {
			return fmt.Errorf("emptying %s: %w", strings.Join(names, ", "), err)
		}
	} else {
		before, filled := map[string]int64{}, map[string][]int64{}
		of := func(r outsideReference) sessionTable {
			if i := slices.IndexFunc(all, func(t sessionTable) bool { return t.oid == r.oid }); i >= 0 {
				return all[i]
			}
			return sessionTable{oid: r.oid, name: r.table, plain: r.plain} // Made since they were listed.
		}
		for _, r := range outside {
			if _, done := before[r.table]; done {
				continue
			}
			var err error
			if before[r.table], err = count(r.table); err != nil {
				return fmt.Errorf("reading %s: %w", r.plain, err)
			}
			filled[r.table] = filledValues(ctx, tx, of(r), outside)
		}
		changed, err := deleteSessions(ctx, tx, tables, outside, renew)
		if err != nil {
			return err
		}
		said := map[string]bool{}
		for _, r := range outside {
			if said[r.table] {
				continue
			}
			said[r.table] = true
			after, err := count(r.table)
			if err != nil {
				return fmt.Errorf("reading %s: %w", r.plain, err)
			}
			out.take(of(r), before[r.table]-after, filled[r.table], filledValues(ctx, tx, of(r), outside), outside)
			if lost := before[r.table] - after; lost > 0 {
				out.Removed = append(out.Removed, TableRows{r.plain, lost})
			} else if slices.Contains(changed, r.plain) {
				out.Unlinked = append(out.Unlinked, r.plain)
			}
		}
	}
	// A function in the database, behind a check for example, can write a row again.
	for _, t := range tables {
		left, err := count(t.name)
		if err != nil {
			return fmt.Errorf("reading %s: %w", t.plain, err)
		}
		if left > 0 {
			return fmt.Errorf("%s still has %d rows after it was emptied. A function in the database or a running application wrote them", t.plain, left)
		}
	}
	return nil
}

// filledValues counts the filled values of each column, or nothing when this login may not
// read all of them: then a loss there is not known to be ours. A reference that is set to
// its default counts as gone with that.
func filledValues(ctx context.Context, tx pgx.Tx, t sessionTable, outside []outsideReference) (n []int64) {
	asks := make([]string, len(t.columns))
	for i, c := range t.columns {
		q := pgx.Identifier{c}.Sanitize()
		asks[i] = "count(" + q + ")"
		for _, r := range outside {
			if at := slices.Index(r.columns, c); at >= 0 && r.oid == t.oid && r.action == "d" {
				asks[i] = fmt.Sprintf("count(*) FILTER (WHERE %s IS DISTINCT FROM (%s))", q, r.defaults[at])
			}
		}
	}
	if err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
		return sp.QueryRow(ctx, "SELECT ARRAY["+strings.Join(asks, ",")+"]::bigint[] FROM "+t.name).Scan(&n)
	}); err != nil {
		return nil
	}
	return n
}

// take notes the records that are gone from t, and in each column the values that are gone
// between two counts. A table that was emptied has no second count.
func (e *EmptiedSessions) take(t sessionTable, rows int64, before, after []int64, outside []outsideReference) {
	if rows > 0 {
		e.Taken = append(e.Taken, Taken{Table: t.plain, Count: rows})
	}
	if outside != nil && len(after) != len(before) {
		return
	}
	for i, n := range before {
		if outside != nil {
			n -= after[i]
		}
		if n <= 0 {
			continue
		}
		how := WithSession
		for _, r := range outside {
			if r.oid == t.oid && r.action != "c" && slices.Contains(r.columns, t.columns[i]) {
				if how = FurtherReference; r.direct {
					how = SessionReference
					break
				}
			}
		}
		e.Taken = append(e.Taken, Taken{t.plain, t.columns[i], n, how})
	}
}

func isAccount(t sessionTable) bool {
	has := func(names ...string) bool {
		return slices.ContainsFunc(t.columns, func(c string) bool { return slices.Contains(names, bare(c)) })
	}
	return slices.Contains(accountNames, bareName(t)) && has("provider", "providerid") &&
		has("provideraccountid", "accountid") && has("accesstoken", "refreshtoken")
}

// isProviderToken reports whether a column of an account table is one that is cleared.
func isProviderToken(column string) bool { return slices.Contains(accountTokens, bare(column)) }

// clearTokens removes the provider's tokens and leaves the row. A column that may not
// be null gets the empty text.
func clearTokens(ctx context.Context, tx pgx.Tx, t sessionTable, out *EmptiedSessions) (int64, error) {
	var set, held, asks, names []string
	for i, c := range t.columns {
		if !isProviderToken(c) {
			continue
		}
		q, empty := pgx.Identifier{c}.Sanitize(), "NULL"
		if t.required[i] {
			empty = "''"
		}
		set, held = append(set, q+" = "+empty), append(held, q+" IS DISTINCT FROM "+empty)
		names, asks = append(names, c), append(asks, "count(*) FILTER (WHERE "+held[len(held)-1]+")")
	}
	var had []int64
	if err := tx.QueryRow(ctx, "SELECT ARRAY["+strings.Join(asks, ",")+"] FROM "+t.name).Scan(&had); err != nil {
		return 0, fmt.Errorf("reading %s: %w", t.plain, err)
	}
	for i, n := range had {
		if n > 0 {
			out.Taken = append(out.Taken, Taken{t.plain, names[i], n, ProviderToken})
		}
	}
	update := fmt.Sprintf("UPDATE %s SET %s WHERE %s", t.name, strings.Join(set, ", "), strings.Join(held, " OR "))
	done, err := tx.Exec(ctx, update)
	if err != nil {
		return 0, fmt.Errorf("clearing the tokens in %s: %w", t.plain, err)
	}
	var left bool
	if err := tx.QueryRow(ctx, fmt.Sprintf("SELECT EXISTS (SELECT 1 FROM %s WHERE %s)", t.name, strings.Join(held, " OR "))).Scan(&left); err != nil {
		return 0, fmt.Errorf("reading %s: %w", t.plain, err)
	}
	if left {
		return 0, fmt.Errorf("%s still has tokens after they were cleared. A function in the database or a running application wrote them", t.plain)
	}
	return done.RowsAffected(), nil
}

// readTables lists the ordinary and partitioned tables, and their partitions. A table with a partition on another server
// counts as being there.
func readTables(ctx context.Context, tx pgx.Tx) ([]sessionTable, error) {
	rows, err := tx.Query(ctx, `
		SELECT c.oid, n.nspname, c.relname, array_agg(a.attname::text ORDER BY a.attnum), array_agg(a.attnotnull ORDER BY a.attnum),
		  c.relkind = 'f' OR EXISTS (
		    WITH RECURSIVE below AS (
		      SELECT inhrelid FROM pg_inherits WHERE inhparent = c.oid
		      UNION SELECT i.inhrelid FROM pg_inherits i JOIN below b ON i.inhparent = b.inhrelid)
		    SELECT 1 FROM below b JOIN pg_class k ON k.oid = b.inhrelid WHERE k.relkind = 'f'),
		  c.relforcerowsecurity AND row_security_active(c.oid), c.relispartition
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
		WHERE c.relkind IN ('r', 'p', 'f') AND c.relpersistence <> 't'
		  AND n.nspname <> 'information_schema' AND n.nspname !~ '^pg_'
		GROUP BY c.oid, n.nspname, c.relname, c.relkind, c.relforcerowsecurity, c.relispartition`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sessionTable
	for rows.Next() {
		var t sessionTable
		var space, name string
		if err := rows.Scan(&t.oid, &space, &name, &t.columns, &t.required, &t.foreign, &t.forced, &t.partition); err != nil {
			return nil, err
		}
		t.name, t.plain = pgx.Identifier{space, name}.Sanitize(), space+"."+name
		out = append(out, t)
	}
	return out, rows.Err()
}

// holdsLogins reports whether a table is a framework's session or token table: one
// of the scheme the manifest names, one of a scheme whose own table is there, or one
// of the shapes above.
func holdsLogins(t sessionTable, all []sessionTable, adapters []string) bool {
	for _, scheme := range BuiltinSchemes {
		if slices.Contains(scheme.Sessions, t.plain) && (slices.Contains(adapters, scheme.Name) ||
			slices.ContainsFunc(all, func(o sessionTable) bool { return o.plain == scheme.Probe })) {
			return true
		}
	}
	name, columns := bareName(t), make([]string, len(t.columns))
	for i, c := range t.columns {
		columns[i] = bare(c)
	}
	return slices.ContainsFunc(sessionShapes, func(s sessionShape) bool {
		return slices.Contains(s.names, name) && !without(s.columns, columns) && (s.only == nil || !without(columns, s.only))
	})
}

// without reports whether one of want is missing in have.
func without(want, have []string) bool {
	return slices.ContainsFunc(want, func(c string) bool { return !slices.Contains(have, c) })
}

// LetsSomebodyIn reports whether the name of a column says that its value is a way to
// sign in.
func LetsSomebodyIn(column string) bool {
	words := strings.FieldsFunc(strings.ToLower(column), func(r rune) bool { return r == '_' })
	if slices.Contains(words, "otp") || slices.Contains(words, "magic") {
		return true
	}
	return slices.ContainsFunc([]string{"remembertoken", "resettoken", "resetpasswordtoken", "passwordresettoken", "confirmationtoken",
		"magiclink", "magictoken", "magiccode", "otpcode", "otpsecret", "apikey", "sessiontoken", "accesstoken", "refreshtoken",
	}, func(w string) bool { return strings.Contains(bare(column), w) })
}

func bare(s string) string { return strings.ReplaceAll(strings.ToLower(s), "_", "") }

func bareName(t sessionTable) string { return bare(t.plain[strings.Index(t.plain, ".")+1:]) }

// soundsLikeLogins reports whether the name of a table, or a column of a token's, says
// that somebody should look.
func soundsLikeLogins(t sessionTable) bool {
	return strings.Contains(bareName(t), "session") || strings.Contains(bareName(t), "token") ||
		slices.ContainsFunc(t.columns, func(c string) bool {
			return slices.Contains([]string{"sessiontoken", "accesstoken", "refreshtoken"}, bare(c))
		}) ||
		// A framework's table with a column more, which is only named.
		slices.Contains([]string{"verification", "verifications"}, bareName(t)) &&
			slices.ContainsFunc(t.columns, func(c string) bool { return bare(c) == "identifier" }) &&
			slices.ContainsFunc(t.columns, func(c string) bool { return bare(c) == "value" })
}

// MayHoldLogins reports whether a table of a database that is not emptied should be
// named, by its name and its columns.
func MayHoldLogins(name string, columns []string) bool {
	t := sessionTable{plain: "." + name, columns: columns}
	return soundsLikeLogins(t) || holdsLogins(t, nil, nil)
}

// outsideReference is a foreign key of a table that stays, to one that is emptied.
type outsideReference struct {
	oid uint32
	// direct is false for one that only a cascade reaches.
	direct       bool
	table, plain string
	columns      []string
	// defaults are what ON DELETE SET DEFAULT writes, one for each column.
	defaults []string
	action   string
	nullable bool
}

// forbids says that the key stops a delete: NO ACTION and RESTRICT.
func (r outsideReference) forbids() bool { return r.action == "a" || r.action == "r" }

// referencesFromOutside follows ON DELETE CASCADE as far as it goes, because the rows
// it takes from one table can take rows from the next.
func referencesFromOutside(ctx context.Context, tx pgx.Tx, wanted map[uint32]sessionTable) ([]outsideReference, error) {
	inside := map[uint32]bool{}
	var next []uint32
	for oid := range wanted {
		inside[oid], next = true, append(next, oid)
	}
	var out []outsideReference
	for depth := 0; len(next) > 0; depth++ {
		found, err := referencesTo(ctx, tx, next)
		if err != nil {
			return nil, err
		}
		next = nil
		for _, r := range found {
			if inside[r.oid] {
				continue
			}
			r.direct = depth == 0
			out = append(out, r)
			if r.action == "c" && !slices.Contains(next, r.oid) {
				next = append(next, r.oid)
			}
		}
		for _, oid := range next {
			inside[oid] = true
		}
	}
	return out, nil
}

func referencesTo(ctx context.Context, tx pgx.Tx, oids []uint32) ([]outsideReference, error) {
	rows, err := tx.Query(ctx, `
		SELECT c.oid, n.nspname, c.relname, f.confdeltype::text,
		  array_agg(a.attname::text ORDER BY a.attnum), bool_and(NOT a.attnotnull),
		  array_agg(coalesce(pg_get_expr(d.adbin, d.adrelid), 'NULL') ORDER BY a.attnum)
		FROM pg_constraint f
		JOIN pg_class c ON c.oid = f.conrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_attribute a ON a.attrelid = f.conrelid AND a.attnum = ANY(f.conkey)
		LEFT JOIN pg_attrdef d ON d.adrelid = a.attrelid AND d.adnum = a.attnum
		WHERE f.contype = 'f' AND f.conparentid = 0 AND f.confrelid = ANY($1)
		GROUP BY f.oid, c.oid, n.nspname, c.relname, f.confdeltype ORDER BY 2, 3, f.oid`, oids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []outsideReference
	for rows.Next() {
		var r outsideReference
		var space, name string
		if err := rows.Scan(&r.oid, &space, &name, &r.action, &r.columns, &r.nullable, &r.defaults); err != nil {
			return nil, err
		}
		r.table, r.plain = pgx.Identifier{space, name}.Sanitize(), space+"."+name
		out = append(out, r)
	}
	return out, rows.Err()
}

// deleteSessions deletes the rows, letting each foreign key do what it declares. A
// key that forbids it loses its value where it may be empty.
func deleteSessions(ctx context.Context, tx pgx.Tx, tables []sessionTable, outside []outsideReference, renew []sessionTable) ([]string, error) {
	var also []string
	for _, r := range outside {
		if !r.direct {
			continue
		}
		var set, held []string
		for _, c := range r.columns {
			q := pgx.Identifier{c}.Sanitize()
			set, held = append(set, q+" = NULL"), append(held, q+" IS NOT NULL")
		}
		where := strings.Join(held, " AND ")
		var refers bool
		if err := tx.QueryRow(ctx, fmt.Sprintf("SELECT EXISTS (SELECT 1 FROM %s WHERE %s)", r.table, where)).Scan(&refers); err != nil {
			return nil, fmt.Errorf("reading %s: %w", r.plain, err)
		}
		if !refers {
			continue
		}
		if !slices.Contains(also, r.plain) {
			also = append(also, r.plain)
		}
		if !r.forbids() {
			continue
		}
		if !r.nullable {
			return nil, fmt.Errorf("%s needs the sessions it refers to, and its foreign key does not say what to do without them. "+
				"Add %s to auth.sessions to empty it as well", r.plain, r.plain)
		}
		if _, err := tx.Exec(ctx, fmt.Sprintf("UPDATE %s SET %s WHERE %s", r.table, strings.Join(set, ", "), where)); err != nil {
			return nil, fmt.Errorf("taking the reference to a session out of %s: %w", r.plain, err)
		}
	}

	if err := renewStatistics(ctx, tx, renew); err != nil {
		return nil, err
	}

	// One of these can refer to another, so a table that has to wait is tried again
	// after the rest. Each round empties at least one or gives up.
	for left := tables; len(left) > 0; {
		var waiting []sessionTable
		var refused error
		for _, t := range left {
			err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
				_, err := sp.Exec(ctx, "DELETE FROM "+t.name)
				return err
			})
			var pg *pgconn.PgError
			switch {
			case err == nil:
			case errors.As(err, &pg) && (pg.Code == "23503" || pg.Code == "23001"):
				waiting, refused = append(waiting, t), fmt.Errorf("emptying %s: %w", t.plain, err)
			default:
				return nil, fmt.Errorf("emptying %s: %w", t.plain, err)
			}
		}
		if len(waiting) == len(left) {
			return nil, refused
		}
		left = waiting
	}
	return also, nil
}

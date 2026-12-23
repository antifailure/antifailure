package personas

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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
type sessionShape struct{ names, columns []string }

var sessionNames = []string{"session", "sessions", "usersession", "usersessions", "authsession", "authsessions"}

var sessionShapes = []sessionShape{
	{sessionNames, []string{"sessiontoken"}},                                                   // Auth.js: Prisma, Drizzle, Postgres
	{sessionNames, []string{"token", "userid", "expiresat"}},                                   // Better Auth
	{sessionNames, []string{"sid", "sess"}},                                                    // connect-pg-simple
	{sessionNames, []string{"sessionid", "data"}},                                              // Rails activerecord-session_store
	{sessionNames, []string{"id", "payload", "lastactivity"}},                                  // Laravel
	{[]string{"djangosession"}, []string{"sessionkey", "sessiondata"}},                         // Django
	{[]string{"authtokentoken"}, []string{"key", "userid"}},                                    // Django REST framework
	{[]string{"verificationtoken", "verificationtokens"}, []string{"identifier", "token"}},     // Auth.js
	{[]string{"verification", "verifications"}, []string{"identifier", "value", "expiresat"}},  // Better Auth
	{[]string{"personalaccesstokens"}, []string{"tokenableid", "token"}},                       // Laravel Sanctum
	{[]string{"passwordresettokens", "passwordresets"}, []string{"email", "token"}},            // Laravel
	{[]string{"oauthaccesstokens"}, []string{"userid", "clientid", "revoked"}},                 // Laravel Passport
	{[]string{"oauthauthcodes"}, []string{"userid", "clientid", "revoked"}},                    // Laravel Passport
	{[]string{"oauthrefreshtokens"}, []string{"accesstokenid", "revoked"}},                     // Laravel Passport
	{[]string{"oauthaccesstokens", "oauthaccessgrants"}, []string{"resourceownerid", "token"}}, // Doorkeeper
	{[]string{"userstokens", "usertokens"}, []string{"userid", "token", "context"}},            // Phoenix
}

// luciaColumns are all that Lucia's table has. Its three names are plain words, so a
// table with any other column is not taken for one.
var luciaColumns = []string{"id", "userid", "expiresat", "secrethash", "createdat"}

// EmptiedSessions is what was done.
type EmptiedSessions struct {
	// Tables were emptied, as schema.table.
	Tables []string
	// Also names tables outside that list whose rows a foreign key changed with them.
	Also []string
	// Unknown are tables with rows whose name says session or token and that nothing
	// here knows. They are not touched. Whether they hold logins is not to be guessed.
	Unknown []string
	// Missing are the names in auth.sessions that the database has no table for.
	Missing []string
}

type sessionTable struct {
	oid     uint32
	name    string // quoted, for a statement
	plain   string // schema.table, for a reader
	columns []string
	foreign bool
}

// sessionLockWait bounds the wait for an application that is using a table.
const sessionLockWait = 30 * time.Second

// EmptySessions empties every table that can hold somebody's login: those of the
// frameworks above that the database has, and those the manifest names.
//
// It is one transaction, so a failure leaves nothing half done and the caller can
// refuse the environment. TRUNCATE ... CASCADE is not used. It empties every table
// that references a session, an application's own carts included, whole and without
// a word. Where such a table exists, the sessions are deleted instead, so its
// foreign key does what the application declared for a session that ends.
func EmptySessions(ctx context.Context, conn *pgx.Conn, named []string) (EmptiedSessions, error) {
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
	// report success. With this it is an error.
	if _, err := tx.Exec(ctx, "SET LOCAL row_security = off"); err != nil {
		return out, err
	}
	all, err := readTables(ctx, tx)
	if err != nil {
		return out, fmt.Errorf("reading the tables: %w", err)
	}

	wanted := map[uint32]sessionTable{}
	for _, t := range all {
		if holdsLogins(t, all) {
			wanted[t.oid] = t
		}
	}
	for _, name := range named {
		want, err := parseTable(name)
		if err != nil {
			return out, err
		}
		plain := want.Schema + "." + want.Name
		i := slices.IndexFunc(all, func(t sessionTable) bool { return t.plain == plain })
		if i < 0 {
			out.Missing = append(out.Missing, name)
			continue
		}
		wanted[all[i].oid] = all[i]
	}
	for _, t := range all {
		if _, known := wanted[t.oid]; known || t.foreign || !soundsLikeLogins(t) {
			continue
		}
		var rows bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM "+t.name+")").Scan(&rows); err != nil {
			return out, fmt.Errorf("reading %s: %w", t.plain, err)
		}
		if rows {
			out.Unknown = append(out.Unknown, t.plain)
		}
	}
	slices.Sort(out.Unknown)
	if len(wanted) == 0 {
		return out, nil
	}
	tables := make([]sessionTable, 0, len(wanted))
	for _, t := range wanted {
		// Its rows are on another server, which can be production's.
		if t.foreign {
			return out, fmt.Errorf("%s reads its rows from another server, so it is not part of this copy", t.plain)
		}
		tables = append(tables, t)
	}
	slices.SortFunc(tables, func(a, b sessionTable) int { return strings.Compare(a.plain, b.plain) })

	outside, err := referencesFromOutside(ctx, tx, wanted)
	if err != nil {
		return out, fmt.Errorf("reading the foreign keys: %w", err)
	}
	if len(outside) == 0 {
		names := make([]string, len(tables))
		for i, t := range tables {
			names[i] = t.name
		}
		if _, err := tx.Exec(ctx, "TRUNCATE TABLE "+strings.Join(names, ", ")); err != nil {
			return out, err
		}
	} else if out.Also, err = deleteSessions(ctx, tx, tables, outside); err != nil {
		return out, err
	}
	for _, t := range tables {
		out.Tables = append(out.Tables, t.plain)
	}
	return out, tx.Commit(ctx)
}

// readTables lists the ordinary and partitioned tables. A partition is left out,
// because its parent stands for it. A table with a partition on another server
// counts as being there.
func readTables(ctx context.Context, tx pgx.Tx) ([]sessionTable, error) {
	rows, err := tx.Query(ctx, `
		SELECT c.oid, n.nspname, c.relname, array_agg(a.attname::text),
		  c.relkind = 'f' OR EXISTS (
		    WITH RECURSIVE below AS (
		      SELECT inhrelid FROM pg_inherits WHERE inhparent = c.oid
		      UNION SELECT i.inhrelid FROM pg_inherits i JOIN below b ON i.inhparent = b.inhrelid)
		    SELECT 1 FROM below b JOIN pg_class k ON k.oid = b.inhrelid WHERE k.relkind = 'f')
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
		WHERE c.relkind IN ('r', 'p', 'f') AND NOT c.relispartition AND c.relpersistence <> 't'
		  AND n.nspname <> 'information_schema' AND n.nspname !~ '^pg_'
		GROUP BY c.oid, n.nspname, c.relname, c.relkind`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sessionTable
	for rows.Next() {
		var t sessionTable
		var space, name string
		if err := rows.Scan(&t.oid, &space, &name, &t.columns, &t.foreign); err != nil {
			return nil, err
		}
		t.name, t.plain = pgx.Identifier{space, name}.Sanitize(), space+"."+name
		out = append(out, t)
	}
	return out, rows.Err()
}

// holdsLogins reports whether a table is a framework's session or token table: one
// of a scheme whose own table is there, or one of the shapes above.
func holdsLogins(t sessionTable, all []sessionTable) bool {
	for _, scheme := range BuiltinSchemes {
		if slices.Contains(scheme.Sessions, t.plain) &&
			slices.ContainsFunc(all, func(o sessionTable) bool { return o.plain == scheme.Probe }) {
			return true
		}
	}
	name, columns := bareName(t), make([]string, len(t.columns))
	for i, c := range t.columns {
		columns[i] = bare(c)
	}
	without := func(want, have []string) bool {
		return slices.ContainsFunc(want, func(c string) bool { return !slices.Contains(have, c) })
	}
	if slices.Contains(sessionNames, name) && !without(luciaColumns[:3], columns) && !without(columns, luciaColumns) {
		return true
	}
	return slices.ContainsFunc(sessionShapes, func(s sessionShape) bool {
		return slices.Contains(s.names, name) && !without(s.columns, columns)
	})
}

func bare(s string) string { return strings.ReplaceAll(strings.ToLower(s), "_", "") }

func bareName(t sessionTable) string { return bare(t.plain[strings.Index(t.plain, ".")+1:]) }

func soundsLikeLogins(t sessionTable) bool {
	return strings.Contains(bareName(t), "session") || strings.Contains(bareName(t), "token")
}

// outsideReference is a foreign key of a table that stays, to one that is emptied.
type outsideReference struct {
	table, plain string
	columns      []string
	action       string
	nullable     bool
}

func referencesFromOutside(ctx context.Context, tx pgx.Tx, wanted map[uint32]sessionTable) ([]outsideReference, error) {
	oids := make([]uint32, 0, len(wanted))
	for oid := range wanted {
		oids = append(oids, oid)
	}
	rows, err := tx.Query(ctx, `
		SELECT n.nspname, c.relname, f.confdeltype::text,
		  array_agg(a.attname::text ORDER BY a.attnum), bool_and(NOT a.attnotnull)
		FROM pg_constraint f
		JOIN pg_class c ON c.oid = f.conrelid
		JOIN pg_namespace n ON n.oid = c.relnamespace
		JOIN pg_attribute a ON a.attrelid = f.conrelid AND a.attnum = ANY(f.conkey)
		WHERE f.contype = 'f' AND f.conparentid = 0 AND f.confrelid = ANY($1) AND NOT f.conrelid = ANY($1)
		GROUP BY f.oid, n.nspname, c.relname, f.confdeltype ORDER BY 1, 2, f.oid`, oids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []outsideReference
	for rows.Next() {
		var r outsideReference
		var space, name string
		if err := rows.Scan(&space, &name, &r.action, &r.columns, &r.nullable); err != nil {
			return nil, err
		}
		r.table, r.plain = pgx.Identifier{space, name}.Sanitize(), space+"."+name
		out = append(out, r)
	}
	return out, rows.Err()
}

// deleteSessions deletes the rows, letting each foreign key do what it declares. A
// key that forbids it loses its value where it may be empty.
func deleteSessions(ctx context.Context, tx pgx.Tx, tables []sessionTable, outside []outsideReference) ([]string, error) {
	var also []string
	for _, r := range outside {
		var set, held []string
		for _, c := range r.columns {
			q := pgx.Identifier{c}.Sanitize()
			set, held = append(set, q+" = NULL"), append(held, q+" IS NOT NULL")
		}
		where := strings.Join(held, " AND ")
		var refers bool
		if err := tx.QueryRow(ctx, fmt.Sprintf("SELECT EXISTS (SELECT 1 FROM %s WHERE %s)", r.table, where)).Scan(&refers); err != nil {
			return nil, err
		}
		if !refers {
			continue
		}
		if !slices.Contains(also, r.plain) {
			also = append(also, r.plain)
		}
		if r.action != "a" && r.action != "r" { // NO ACTION and RESTRICT
			continue
		}
		if !r.nullable {
			return nil, fmt.Errorf("%s needs the sessions it refers to, and its foreign key does not say what to do without them. "+
				"Add %s to auth.sessions to empty it as well", r.plain, r.plain)
		}
		if _, err := tx.Exec(ctx, fmt.Sprintf("UPDATE %s SET %s WHERE %s", r.table, strings.Join(set, ", "), where)); err != nil {
			return nil, err
		}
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

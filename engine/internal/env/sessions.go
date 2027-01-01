package env

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/antifailure/antifailure/engine/internal/datastore/mysql"
	"github.com/antifailure/antifailure/engine/internal/db/pgcopy"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/verify"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const sessionsStay = "real people's sessions could not be removed from the copy of the database"

// emptySessionsAt is replaced by the tests whose database is not a real one. Beside an
// error it returns what was emptied all the same, when only a view could not be filled again.
var emptySessionsAt = func(ctx context.Context, url string, rules personas.SessionRules) (personas.EmptiedSessions, error) {
	var done personas.EmptiedSessions
	// A new branch of a hosted provider can restart once after it says it is ready.
	err := pgcopy.RetryRead(ctx, pgcopy.ConnectPolicy{}, func(ctx context.Context) error {
		conn, err := pgx.Connect(ctx, url)
		if err != nil {
			return err
		}
		defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
		now, err := personas.EmptySessions(ctx, conn, rules)
		if err != nil {
			return err
		}
		if done.Touched == nil {
			done = now // Another try after this one finds nothing left to count.
		}
		if _, err := conn.Exec(ctx, "SET lock_timeout = '30s'"); err != nil {
			return err
		}
		done.Views, err = masking.RefreshViewsOver(ctx, conn, now.Touched)
		return err
	})
	return done, err
}

// sessionRules is what the manifest says about these tables.
func (o *Orchestrator) sessionRules() personas.SessionRules {
	if o.opts.Manifest == nil || o.opts.Manifest.Auth == nil {
		return personas.SessionRules{}
	}
	a := o.opts.Manifest.Auth
	rules := personas.SessionRules{Named: a.Sessions, Kept: a.KeepSessions, Adapters: []string{string(a.Adapter)}}
	if a.Adapter == schema.AuthSupabaseAPI {
		rules.Adapters = []string{string(schema.AuthSupabase)}
	}
	return rules
}

// bothRules are the rules for a database that two releases use. What either of them names
// is emptied, and only what both keep is kept.
func bothRules(a, b personas.SessionRules) personas.SessionRules {
	return personas.SessionRules{
		Named: slices.Concat(a.Named, b.Named), Adapters: slices.Concat(a.Adapters, b.Adapters),
		Kept: slices.DeleteFunc(slices.Clone(a.Kept), func(t string) bool { return !slices.Contains(b.Kept, t) }),
	}
}

// emptySessions removes real people's sessions from a branch the provider has just
// made. It does not ask what the personas are: the rows are there because the data
// was copied. A golden is emptied when it is made, in maskDatabase. This is the second
// barrier, for a golden that was not, and for a table that was named since.
//
// first is the result of the call before the migrations, and nil in that call itself.
// It lets the later one say only what is new.
func (o *Orchestrator) emptySessions(
	ctx context.Context, s *session, b provider.Branch, first *personas.EmptiedSessions,
) (personas.EmptiedSessions, error) {
	if s.dbProv == nil && !o.opts.Manifest.HasPostgres() {
		return personas.EmptiedSessions{}, nil // database.provider is none, so nothing was copied
	}
	return o.emptySessionsBy(ctx, s, b, o.sessionRules(), first != nil)
}

// afterFailedStart is the error of a run whose application did not start and whose sessions
// could not be emptied afterwards. The sessions come first, because everybody who reads the
// code of a run reads the first one. The start error, which shareStart cleaned, is in the text.
func (o *Orchestrator) afterFailedStart(sessions, start error) error {
	why := sessions.Error()
	var coded *aferrors.Error
	if aferrors.As(sessions, &coded) && coded.Code() == aferrors.AFDB053 {
		why = coded.Fields["reason"]
	}
	why = o.opts.Redactor.String(strings.TrimSuffix(why, ".") + ". Before that, the app copy did not start: " + start.Error())
	return aferrors.Wrap(aferrors.ReportedCause(start, why), aferrors.AFDB053, "reason", why)
}

// emptySessionsBy is emptySessions with rules of the caller's. running says that an
// application is using the branch.
func (o *Orchestrator) emptySessionsBy(
	ctx context.Context, s *session, b provider.Branch, rules personas.SessionRules, running bool,
) (personas.EmptiedSessions, error) {
	var none personas.EmptiedSessions
	refuse := func(d doubt, source bool) (personas.EmptiedSessions, error) {
		// Before anything is removed, so that the removal knows what it leaves.
		return none, o.refuseToTouch(ctx, s, b.EnvID, d.why, heldNote{Ref: b.ProviderRef, Source: source, Unsure: d.unsure})
	}
	url, err := s.dbProv.ConnString(ctx, b, provider.ConnDirect)
	if err != nil {
		return refuse(doubt{why: err.Error()}, false) // which takes nothing back that was found before
	}
	o.opts.Redactor.Register(url.Reveal())
	// The provider made this branch, and that is the proof that it is a copy. This is
	// the second one, for a provider that is wrong about it.
	if d := o.mayBeProduction(ctx, s, b.EnvID, b.ProviderRef, func(provider.Branch) (secrets.Value, error) { return url, nil }); d.why != "" {
		return refuse(d, true)
	}
	// One that somebody made the main database of its project keeps its name, so af up finds it.
	// Without an answer nobody can say that it did not. A provider that has no such question is
	// not one that does not answer, and there the run goes on.
	w := o.lookFor(ctx, s, b.EnvID, b.ProviderRef, heldNote{}, false)
	if w.unseen != nil {
		return refuse(doubt{why: "nobody can say whether the database " + w.name + " is still the copy, so nothing in it was touched: " + w.unseen.Error()}, false)
	}
	if w.other != "" {
		return refuse(doubt{why: "the database " + w.name + " is not the copy any more, so nothing in it was touched. " + strings.TrimSuffix(w.other, ".")}, false)
	}
	// Written down first, because a run that is killed in between says nothing.
	left := o.viewsLeft(ctx, s, b.EnvID)
	if err := o.noteViewsLeft(ctx, s, b.EnvID, true); err != nil {
		return none, err
	}
	done, err := emptySessionsAt(ctx, url.Reveal(), rules)
	if err != nil && running && ctx.Err() == nil {
		// The application can hold a lock for a moment. If the tables are empty by now and
		// only a view was in the way, the first try knows how many rows they had.
		var again personas.EmptiedSessions
		if again, err = emptySessionsAt(ctx, url.Reveal(), rules); done.Touched == nil {
			done = again
		}
		done.Views = again.Views
	}
	left = left || done.Found()
	if err != nil {
		if !left {
			_ = o.noteViewsLeft(ctx, s, b.EnvID, false) // when it stays, a view is named once too often
		}
		return refuse(doubt{why: err.Error()}, false)
	}
	if !left {
		// Where nothing was left, now or at an earlier start, the views were filled from empty
		// tables when the masked copy was made.
		done.Views = nil
	}
	if err := o.noteViewsLeft(ctx, s, b.EnvID, len(done.Views) > 0); err != nil {
		return none, err
	}
	if err := o.noteHeld(ctx, s, b.EnvID, nil); err != nil {
		return none, err
	}
	return done, nil
}

// emptyGoldenSessions does the same to a golden candidate, beside the masking.
func (o *Orchestrator) emptyGoldenSessions(ctx context.Context, conn *pgx.Conn) error {
	rules := o.sessionRules()
	rules.Refresh = true
	done, err := personas.EmptySessions(ctx, conn, rules)
	if err != nil {
		return aferrors.Coded(aferrors.AFDB053, "reason", o.opts.Redactor.String(err.Error()))
	}
	o.goldenSessions = &done
	for _, line := range sessionLines(done) {
		o.progress(line)
	}
	return nil
}

// noteLoginColumns records the columns whose name says they let somebody sign in and
// that no masking rule names. Most such names have a rule built in, so this is about the
// rest. It does not ask the plan for its unclassified columns: a number is not one of
// those, and a code to sign in can be a number.
func (o *Orchestrator) noteLoginColumns(tables []masking.Table, plan masking.Plan) {
	if o.goldenSessions == nil {
		return
	}
	ruled := map[string]bool{}
	for _, t := range append(slices.Clone(plan.Tables), plan.Unwritten...) {
		// A reviewed one is kept on purpose.
		for _, a := range append(slices.Clone(t.Columns), t.Reviewed...) {
			ruled[a.Table.String()+"."+a.Column.Name] = true
		}
	}
	for _, t := range tables {
		if slices.Contains(o.goldenSessions.Names(), t.String()) || slices.Contains(o.goldenSessions.Kept, t.String()) {
			continue
		}
		for _, c := range t.Columns {
			name, kind := t.String()+"."+c.Name, strings.ToLower(c.Type)
			// When it was sent, or whether it is on, lets nobody in.
			if kind == "boolean" || kind == "date" || strings.HasPrefix(kind, "time") || kind == "interval" {
				continue
			}
			if personas.LetsSomebodyIn(c.Name) && !ruled[name] {
				o.goldenSessions.Columns = append(o.goldenSessions.Columns, name)
			}
		}
	}
	slices.Sort(o.goldenSessions.Columns)
	for _, line := range sessionLines(personas.EmptiedSessions{Columns: o.goldenSessions.Columns}) {
		o.progress(line)
	}
}

// goldenSaysNothing is said of a golden whose attestation has no word about sessions.
const goldenSaysNothing = "not recorded: what was emptied when the masked copy was made. Its attestation does not say"

// SessionsReport says what happened to the sessions of real people in the copy.
type SessionsReport struct {
	// Golden is what was emptied when the golden was made. It is nil for one that does
	// not record it.
	Golden *personas.EmptiedSessions `json:"golden"`
	// Branch is what was emptied before anything started, and Migrated what was found
	// after the migrations.
	Branch   personas.EmptiedSessions `json:"branch"`
	Migrated personas.EmptiedSessions `json:"after_migrations"`
	// Renamed are tables of auth.sessions that were there before the migrations and
	// are not there now.
	Renamed []string `json:"renamed,omitempty"`
	// Stores are sentences about the MySQL datastores, which are not emptied.
	Stores []string `json:"stores,omitempty"`
}

// Lines are the sentences for a person. One table is said once.
func (r SessionsReport) Lines() []string {
	var out []string
	add := func(e personas.EmptiedSessions) {
		for _, line := range sessionLines(e) {
			if !slices.Contains(out, line) {
				out = append(out, line)
			}
		}
	}
	// A migration can make a table that was missing, so the last word counts.
	early := func(e personas.EmptiedSessions) personas.EmptiedSessions { e.Missing = nil; return e }
	if r.Golden != nil {
		add(early(*r.Golden))
	} else {
		out = append(out, goldenSaysNothing)
	}
	add(early(r.Branch))
	// The services had started by then, so these sessions could have been used.
	late := r.Migrated
	late.Missing = slices.DeleteFunc(slices.Clone(late.Missing), func(name string) bool { return slices.Contains(r.Renamed, name) })
	late.Tables, late.Cleared = nil, nil
	add(late)
	for _, t := range append(slices.Clone(r.Migrated.Tables), r.Migrated.Cleared...) {
		if t.Rows > 0 {
			out = append(out, fmt.Sprintf("emptied only after your services had started: %s, %d rows, because the migrations had to run first", t.Table, t.Rows))
		}
	}
	for _, name := range r.Renamed {
		out = append(out, fmt.Sprintf("a migration renamed or removed %s, which auth.sessions names. "+
			"If it has a new name, add that as well and keep the old one", name))
	}
	return append(out, r.Stores...)
}

// viewsNotCleaned is said of stored views that may show what was in the tables.
func viewsNotCleaned(views []string) string {
	return fmt.Sprintf("not cleaned: %s. It calls a function of your app or can store statistics of the database, so it may hold real people's sessions. "+
		"List every session table in auth.sessions by the name it has in production and make a new masked copy, or leave the view without rows there "+
		"(REFRESH MATERIALIZED VIEW ... WITH NO DATA)", strings.Join(views, ", "))
}

// sessionLines names tables and columns and never a value.
func sessionLines(e personas.EmptiedSessions) []string {
	var out []string
	counted := func(tables []personas.TableRows, format string) {
		for _, t := range tables {
			if t.Rows > 0 {
				out = append(out, fmt.Sprintf(format, t.Table, t.Rows))
			}
		}
	}
	counted(e.Tables, "emptied: %s, %d rows, so nobody real is signed in to the copy")
	counted(e.Removed, "removed with those sessions: %s, %d rows, because its foreign key says ON DELETE CASCADE")
	for _, t := range e.Unlinked {
		out = append(out, "kept without the reference to a session: "+t)
	}
	counted(e.Cleared, "tokens cleared: %s, %d rows. The rows are kept")
	for _, t := range e.Kept {
		out = append(out, "not emptied: "+t+", because auth.keep_sessions keeps it")
	}
	if len(e.Unknown) > 0 {
		out = append(out, fmt.Sprintf("not emptied: %s. It may hold real people's sessions, and Antifailure does not know. "+
			"If so, add it to auth.sessions in antifailure.yaml. If not, add it to auth.keep_sessions", strings.Join(e.Unknown, ", ")))
	}
	for _, c := range e.Columns {
		i := strings.LastIndex(c, ".")
		out = append(out, fmt.Sprintf("not cleared: %s may let somebody sign in, and no masking rule changes it. "+
			"To clear it, add this masking rule, or another transform if the column may not be null: {table: %s, column: %s, transform: nullify}", c, strings.TrimPrefix(c[:i], "public."), c[i+1:]))
	}
	for _, name := range e.Missing {
		line := fmt.Sprintf("no such table in this copy: %s, named in auth.sessions, so nothing was emptied for it", name)
		if e.Alike[name] != "" {
			line += ". There is " + e.Alike[name] + ", and upper and lower case have to match"
		}
		out = append(out, line)
	}
	if len(e.Views) > 0 {
		out = append(out, viewsNotCleaned(e.Views))
	}
	if len(e.Unread) > 0 {
		out = append(out, fmt.Sprintf("not read: %s. It may hold real people's sessions, and nothing in it was touched", strings.Join(e.Unread, ", ")))
	}
	return out
}

// sessionsReport puts the passes together, with what the golden records about itself.
func (o *Orchestrator) sessionsReport(ctx context.Context, s *session, version string, branch, migrated personas.EmptiedSessions) *SessionsReport {
	r := &SessionsReport{Branch: branch, Migrated: migrated}
	if s.dbProv == nil {
		r.Golden = &personas.EmptiedSessions{} // There is no masked copy that could have recorded it.
		return r
	}
	if goldens, err := s.dbProv.ListGoldens(ctx); err == nil {
		for _, g := range goldens {
			var att verify.Attestation
			if g.ID == version && json.Unmarshal([]byte(g.Attestation), &att) == nil {
				r.Golden = att.Report.Sessions
			}
		}
	}
	for _, name := range migrated.Missing {
		if !slices.Contains(branch.Missing, name) {
			r.Renamed = append(r.Renamed, name)
		}
	}
	return r
}

// storeTables is replaced by the tests, which have no MySQL.
var storeTables = mysql.Catalog

// storeSessions names the tables of the MySQL datastores that may hold sessions. Only
// Postgres is emptied, so without this nobody would hear of them.
func (o *Orchestrator) storeSessions(ctx context.Context, urls map[string]secrets.Value) []string {
	var out []string
	for _, ds := range o.opts.Manifest.Datastores {
		url, ok := urls[DatastoreURLVar(ds.Name)]
		if !ok || ds.Engine != "mysql" || ds.SourceURLEnv == "" {
			continue // Without a source its golden holds no rows.
		}
		tables, _, err := storeTables(ctx, url)
		if err != nil {
			out = append(out, fmt.Sprintf("not read: the tables of the MySQL datastore %s, which may hold real people's sessions", ds.Name))
			continue
		}
		var found []string
		for _, t := range tables {
			columns := make([]string, len(t.Columns))
			for i, c := range t.Columns {
				columns[i] = c.Name
			}
			if personas.MayHoldLogins(t.Name, columns) && !slices.Contains(o.sessionRules().Kept, t.Name) {
				found = append(found, t.Name)
			}
		}
		if len(found) > 0 {
			slices.Sort(found)
			out = append(out, fmt.Sprintf("not emptied: %s in the MySQL datastore %s. They may hold real people's sessions, and "+
				"Antifailure empties those tables only in Postgres. Give their columns a masking rule", strings.Join(found, ", "), ds.Name))
		}
	}
	return out
}

package insights

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// Applier runs a project's pending migrations against one database.
//
// It is an interface because the two ways to do it are genuinely different.
// A project whose migrations are SQL files is applied statement by statement
// from here, which is the only way to get an honest duration for each one. A
// project whose migrations are Ruby or Python has to be applied by its own
// tool, inside its own image, because only that tool knows what SQL they
// become. Running the tool on the workstation instead would use whatever
// gems, packages and interpreter the workstation happens to have, and a
// rehearsal that does not match the deploy is a rehearsal of the wrong thing.
type Applier interface {
	// Name identifies the applier in the report.
	Name() string
	// Apply runs the pending migrations, in order. Statements are returned
	// when the applier knows what it ran, and nil when it does not.
	Apply(ctx context.Context, url secrets.Value, pending []Migration) ([]StatementTiming, error)
}

// StatementTiming is one statement and what it cost.
type StatementTiming struct {
	// Migration and Index locate the statement in the repository.
	Migration string `json:"migration,omitempty"`
	Index     int    `json:"index,omitempty"`
	// SQL is the statement, normalised for display.
	SQL string `json:"sql"`
	// MS is how long it took.
	MS float64 `json:"ms"`
	// Rewrote names the tables Postgres rewrote while running it, reported by
	// the database rather than inferred from the statement. A rewrite is the
	// difference between a migration that returns instantly and one that
	// holds an ACCESS EXCLUSIVE lock for the length of a full table copy.
	Rewrote []string `json:"rewrote,omitempty"`
}

// Rehearsal is what happened when the migrations ran against the branch.
type Rehearsal struct {
	// Tool is the migration tool that was recognised.
	Tool Tool `json:"tool,omitempty"`
	// Applier says how the migrations were run.
	Applier string `json:"applier"`
	// Pending is the migrations that had not been applied to the branch.
	Pending []Migration `json:"pending,omitempty"`
	// Statements is every statement and its duration, in the order they ran.
	Statements []StatementTiming `json:"statements,omitempty"`
	// TotalMS is the whole run, which is more than the sum of the statements
	// because the tool's own work counts against a deploy window too.
	TotalMS float64 `json:"total_ms"`
	// Locks is the strongest lock seen on each table while it ran.
	Locks []LockHold `json:"locks,omitempty"`
	// Lint is what the statements would do to a table this size.
	Lint []LintFinding `json:"lint,omitempty"`
	// BranchRows is what the branch held in each table before the migrations
	// ran, keyed the way the lock sampler names a relation. It is the
	// denominator every timing above was measured over, and it is recorded
	// rather than recomputed because a timing without the size it was taken
	// at is a number nobody can put anywhere.
	BranchRows map[string]int64 `json:"branch_rows,omitempty"`
	// Extrapolations state what each lock would cost at production's row
	// counts, and ProfileCollectedAt dates the profile they came from. Empty
	// when there is no profile, which Missing then says.
	Extrapolations     []Extrapolation `json:"extrapolations,omitempty"`
	ProfileCollectedAt time.Time       `json:"profile_collected_at,omitempty"`
	// Recorded is what the project's own tool had written to its history when it
	// finished. The rolling deploy check compares its own copy with it, because
	// a command that ends well may still have applied nothing. Nil when the
	// history could not be read, and for a tool whose files are SQL.
	Recorded map[string]bool `json:"-"`
	// Unmoved says that the history reads the same as before the tool ran. The
	// project's command can still have changed something its tool does not record.
	Unmoved bool `json:"-"`
	// Unseen says that the project's own tool ran, and that nobody knows what it
	// changed: the tool's files are not SQL and the server could not be asked.
	Unseen bool `json:"unseen,omitempty"`
	// Failed and Error record a migration that did not apply. This is the
	// AF-DB-030 case, and it is a finding rather than an error from the
	// rehearsal itself: the rehearsal did its job.
	Failed bool   `json:"failed"`
	Error  string `json:"error,omitempty"`
	// Declined says that it did not apply because Antifailure refused to run one of
	// its statements. Nobody knows then whether it works.
	Declined bool `json:"declined,omitempty"`
	// Missing says what could not be measured, and why.
	Missing []string `json:"missing,omitempty"`
}

// Broke reports a migration that was run and did not apply, which is what would have
// happened in production.
func (r *Rehearsal) Broke() bool { return r != nil && r.Failed && !r.Declined }

// LargeTableRows is the default row count above which a table is large enough
// that a rewrite or a blocking lock on it is an outage rather than a pause.
//
// It mirrors engine/internal/manifest's default, and a test asserts they agree.
const LargeTableRows = 100_000

// Rehearse applies the pending migrations to a branch and reports what
// happened.
//
// conn must be a connection to the branch, and watch a second connection to
// the same database, because a lock held by a statement in flight is not
// visible from the session holding it.
//
// The branch must be a fresh one. Migrations are not required to be
// idempotent and most are not, so a rehearsal against a branch something else
// has already migrated measures the wrong thing or fails outright.
func Rehearse(
	ctx context.Context,
	conn, watch *pgx.Conn,
	url secrets.Value,
	set MigrationSet,
	applier Applier,
	largeRows int,
) (Rehearsal, error) {
	if largeRows <= 0 {
		largeRows = LargeTableRows
	}
	r := Rehearsal{Tool: set.Tool, Applier: applier.Name()}
	if set.Reason != "" {
		r.Missing = append(r.Missing, set.Reason)
	}

	applied, err := set.Applied(ctx, conn)
	if err != nil {
		r.Missing = append(r.Missing,
			"the migration tool's history table could not be read, so every migration on "+
				"disk is treated as pending: "+short(err))
	} else if applied == nil && set.Tool == ToolSQLDir && set.shipped == nil {
		// Said out loud, because a rehearsal of forty files that production
		// applied months ago would fail on the first CREATE TABLE and read
		// as a broken migration rather than as a ledger nobody named.
		r.Missing = append(r.Missing,
			"no ledger table was found on the branch under "+strings.Join(ledgerTables, " or ")+
				", so every file in "+set.Dir+" is treated as pending. Name the table the "+
				"project's runner writes under database.migrations.table")
	}
	r.Pending = set.Pending(applied)
	if clash := set.clashNote(applied); clash != "" {
		r.Missing = append(r.Missing, clash)
	}

	// The schema is captured before anything runs, because that is the state
	// the migrations will meet. Capturing it afterwards would lint the new
	// schema against itself and never find a dropped column in a view.
	schema, err := CaptureSchema(ctx, conn)
	if err != nil {
		return r, err
	}
	// Recorded before anything runs, for the same reason the schema is: this
	// is the size the timings below were measured at, and a migration that
	// adds rows would leave a count taken afterwards describing a table the
	// statements never met.
	if len(schema.Rows) > 0 {
		r.BranchRows = make(map[string]int64, len(schema.Rows))
		for name, n := range schema.Rows {
			r.BranchRows[name] = n
		}
	}

	var stmts []Statement
	for _, m := range r.Pending {
		stmts = append(stmts, Split(m.Name, m.SQL)...)
	}
	if len(stmts) > 0 {
		r.Lint = Lint(stmts, schema, largeRows)
	}

	// What the server did comes from the server. Event triggers record every
	// DDL command and its duration, and every table Postgres rewrote, neither
	// of which is knowable from the statement: whether an ALTER TABLE rewrites
	// depends on the type the column is coming from, and how long a statement
	// took is not observable from outside when somebody else's tool is sending
	// it. It needs a superuser, which is true on a local branch and often not
	// on a hosted one, so a refusal is reported rather than fatal.
	watcher, stopCapture, err := installCapture(ctx, conn)
	if err != nil {
		r.Missing = append(r.Missing,
			"the server could not be asked what the migrations did, because installing an "+
				"event trigger needs a superuser and this role is not one. Statement timings "+
				"come from the applier where it knows them, and a rewrite is only reported "+
				"when the statement makes it obvious: "+short(err))
	} else {
		defer stopCapture()
	}

	// Everything on this database except the two connections the rehearsal
	// itself is holding. The applier's connection is not one we can name: the
	// SQL applier opens its own, and an applier that runs a migrate command in
	// a container opens one we never see.
	var exclude []int32
	if p, err := backendPID(ctx, conn); err == nil {
		exclude = append(exclude, p)
	}
	collect := watchLocks(ctx, watch, exclude, LockSampleInterval)

	before := Recorded(ctx, conn, set.Tool)

	clock := startStopwatch()
	timings, applyErr := applier.Apply(ctx, url, r.Pending)
	r.TotalMS = clock.elapsedMS()

	r.Locks = collect()
	// The lint said which lock this migration would ask for. The sampler now
	// says how long it actually held it against production's row counts, and
	// that number is the length of the queue the missing lock_timeout would
	// have let build up.
	annotateLockTimeout(r.Lint, r.Locks)
	r.Statements = timings
	if watcher != nil {
		// The applier may have finished before the server did, which is
		// normal when it ran somewhere else.
		waitForQuiet(ctx, conn, 5*time.Second)
		if len(r.Statements) == 0 {
			// The applier does not know what it ran, which is the case for
			// every tool whose migrations are not SQL we can read. The server
			// does, so this is where a Rails or Django migration gets its
			// per-statement timing.
			r.Statements = watcher.timings(ctx)
		}
		attachRewrites(&r, watcher.rewrites(ctx))
	}

	if !set.SQLAvailable() {
		r.Recorded = Recorded(ctx, conn, set.Tool)
		same := before != nil && r.Recorded != nil && maps.Equal(before, r.Recorded)
		r.Unmoved = same
		r.Unseen = watcher == nil && len(r.Statements) == 0 && !same
	}

	if applyErr != nil {
		r.Failed = true
		r.Error = short(applyErr)
		var refused declined
		r.Declined = errors.As(applyErr, &refused)
	}
	return r, nil
}

// annotateLockTimeout folds what the sampler saw into the lock_timeout
// finding.
//
// The rule fires from the SQL, because it has to fire before the migrations
// run and on a migration that turns out to be quick. What the rehearsal adds
// is the measurement: how long that lock was really held on a table with
// production's row counts, which is how long every query arriving behind it
// would have waited in production. A claim about queueing is an argument; a
// second and a half of ACCESS EXCLUSIVE on a table holding forty million rows
// is the thing that makes somebody add the line.
//
// It mutates in place because LintFinding is carried by value in a slice the
// caller already owns, and a copy returned here would be a second list nothing
// reads.
func annotateLockTimeout(findings []LintFinding, locks []LockHold) {
	for i := range findings {
		if findings[i].Rule != RuleNoLockTimeout || findings[i].Table == "" {
			continue
		}
		for _, l := range locks {
			if l.Table != findings[i].Table || l.HeldMS <= 0 {
				continue
			}
			findings[i].Detail += fmt.Sprintf(
				" This rehearsal held %s on %s for at least %s, which is how long production's "+
					"queries would have been queued behind it.",
				l.Mode, l.Table, duration(l.HeldMS))
			if l.Blocking {
				findings[i].Detail +=
					" Another session was seen waiting on it even here, on a branch nothing " +
						"else is using."
			}
			break
		}
	}
}

// attachRewrites puts each rewritten table against the statement that caused
// it, matching on the order the two were recorded in.
func attachRewrites(r *Rehearsal, rewrites []recordedRewrite) {
	if len(rewrites) == 0 {
		return
	}
	if len(r.Statements) == 0 {
		// Nothing to attach them to, so report them as statements of their
		// own rather than losing them.
		for _, rw := range rewrites {
			r.Statements = append(r.Statements, StatementTiming{
				SQL: normalise(rw.Statement), Rewrote: []string{rw.Table},
			})
		}
		return
	}
	for _, rw := range rewrites {
		matched := false
		for i := range r.Statements {
			if strings.EqualFold(
				strings.Join(strings.Fields(r.Statements[i].SQL), " "),
				normalise(rw.Statement)) {
				r.Statements[i].Rewrote = append(r.Statements[i].Rewrote, rw.Table)
				matched = true
				break
			}
		}
		if !matched {
			for i := range r.Statements {
				if strings.Contains(fold(r.Statements[i].SQL), strings.ToUpper(rw.Table)) &&
					strings.HasPrefix(fold(r.Statements[i].SQL), "ALTER TABLE") {
					r.Statements[i].Rewrote = append(r.Statements[i].Rewrote, rw.Table)
					matched = true
					break
				}
			}
		}
		if !matched && len(r.Statements) > 0 {
			last := len(r.Statements) - 1
			r.Statements[last].Rewrote = append(r.Statements[last].Rewrote, rw.Table)
		}
	}
}

// Slowest returns the statements that took longest, worst first.
func (r Rehearsal) Slowest(n int) []StatementTiming {
	out := append([]StatementTiming(nil), r.Statements...)
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j].MS > out[j-1].MS; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	if n > 0 && len(out) > n {
		out = out[:n]
	}
	return out
}

// Rewrote lists every table the run rewrote.
func (r Rehearsal) Rewrote() []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range r.Statements {
		for _, t := range s.Rewrote {
			if !seen[t] {
				seen[t] = true
				out = append(out, t)
			}
		}
	}
	return out
}

// SQLApplier applies a set of SQL migrations statement by statement.
//
// Each statement is timed on its own, which is the point: a migration file is
// reported as one number by every tool that runs it, and the number somebody
// needs is which statement inside it took the ninety seconds.
type SQLApplier struct {
	// Progress receives a line per migration, already safe to print.
	Progress func(string)
}

// Name identifies the applier.
func (*SQLApplier) Name() string { return "sql" }

// Apply runs every statement, stopping at the first failure.
//
// Each migration runs in its own transaction, so a failure leaves the branch in
// the state a real failed deploy would leave production in. A file that holds a
// statement Postgres refuses inside a transaction, such as CREATE INDEX
// CONCURRENTLY, is the exception: see fileTx.
func (a *SQLApplier) Apply(
	ctx context.Context, url secrets.Value, pending []Migration,
) ([]StatementTiming, error) {
	conn, err := pgx.Connect(ctx, url.Reveal())
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()

	var out []StatementTiming
	for _, m := range pending {
		if a.Progress != nil {
			a.Progress("rehearsing " + m.Name)
		}
		// Only Drizzle's migrations carry a time, and Drizzle keeps every
		// statement in a transaction.
		tx := &fileTx{conn: conn, whole: m.When > 0}
		for _, st := range Split(m.Name, m.SQL) {
			clock := startStopwatch()
			ran, err := tx.exec(ctx, st.SQL)
			ms := clock.elapsedMS()
			if ran {
				out = append(out, StatementTiming{
					Migration: st.Migration, Index: st.Index,
					SQL: normalise(st.SQL), MS: ms,
				})
			}
			if err != nil {
				tx.rollback(ctx)
				return out, fmt.Errorf("%s statement %d: %w", m.Name, st.Index, err)
			}
		}
		if err := tx.commit(ctx); err != nil {
			return out, fmt.Errorf("%s: %w", m.Name, err)
		}
	}
	return out, nil
}

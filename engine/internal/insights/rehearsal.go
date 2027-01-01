package insights

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/schema"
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
	// FileMS bounds the hold through commit, even if the sampler saw a lock
	// just once. FileTables includes other tables the transaction locked.
	FileMS     float64  `json:"-"`
	FileTables []string `json:"-"`
	removals   []removal
	// raw is SQL as it was sent.
	raw string
	// session is the name of the session that sent it, when the server told it.
	session string
	// limit is whose statement_timeout it ran with.
	limit ownLimit
	// Migration and Index locate the statement in the repository.
	Migration string `json:"migration,omitempty"`
	Index     int    `json:"index,omitempty"`
	// SQL is the statement, normalised for display.
	SQL string `json:"sql"`
	// MS is how long it took.
	MS float64 `json:"ms"`
	// Replayed means the previous release already had this statement, and it only ran here
	// because the copy started empty.
	Replayed bool `json:"-"`
	// RewriteUncertain means a fallback attributed a rewrite to this line.
	RewriteUncertain bool `json:"-"`
	// RewriteGuessed means that no statement had the text Postgres reported.
	RewriteGuessed bool `json:"-"`
	// Rewrote names the tables Postgres rewrote while running it, reported by
	// the database rather than inferred from the statement. A rewrite is the
	// difference between a migration that returns instantly and one that
	// holds an ACCESS EXCLUSIVE lock for the length of a full table copy.
	Rewrote []string `json:"rewrote,omitempty"`
}

// AdviceSQL hides values on lines that a short lock adds to the report.
func (s StatementTiming) AdviceSQL() string {
	if s.raw != "" {
		return shown(s.raw)
	}
	return shown(s.SQL)
}

// A command can send several statements in one call. Read past the display limit.
func (s StatementTiming) CommandStatements() []Statement {
	if s.raw != "" {
		return Split(s.Migration, redact.PostgresStatement(s.raw))
	}
	return Split(s.Migration, s.SQL)
}

// RepeatCommand checks the new statements on the rolling copy. A successful
// exit alone could mean that the command ran against a different database.
func RepeatCommand(ctx context.Context, url secrets.Value, applier Applier, want []Statement) error {
	if len(want) == 0 {
		_, err := applier.Apply(ctx, url, nil)
		return err
	}
	conn, err := pgx.Connect(ctx, url.Reveal())
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()
	watcher, stop, err := installCapture(ctx, conn)
	if err != nil {
		return fmt.Errorf("could not watch the migration command on the previous release's copy: %w", err)
	}
	defer stop()
	if _, err := applier.Apply(ctx, url, nil); err != nil {
		return err
	}
	waitForQuiet(ctx, conn, 5*time.Second)
	seen := make(map[string]bool)
	for _, timing := range watcher.timings(ctx) {
		for _, st := range timing.CommandStatements() {
			seen[st.SQL] = true
		}
	}
	for _, st := range want {
		if !seen[st.SQL] {
			return fmt.Errorf("the previous release's copy did not record %s", shown(st.SQL))
		}
	}
	return nil
}

// Rehearsal is what happened when the migrations ran against the branch.
type Rehearsal struct {
	RecordNotes []string `json:"record_notes,omitempty"`
	// RecordsUnread is the part of RecordNotes that a healthy run does not have: records
	// that should have been counted and were not.
	RecordsUnread []string       `json:"records_unread,omitempty"`
	External      bool           `json:"external,omitempty"`
	Records       []RecordChange `json:"records,omitempty"`
	digests       map[string]string
	completed     int // Files committed, including ones without statements.
	// applied is what the history held before, and base what the base branch has.
	applied map[string]bool
	base    *Base
	// startedEmpty says that nobody has deployed to the copy.
	startedEmpty bool
	// started says that the start of the app is compared, and not a list of
	// migrations. usual is what the version before the change loses at every start.
	started bool
	usual   map[recordPlace]int64
	// values are the filled values that changed.
	values *Values
	// moving are the tables that were still changing when they were counted.
	moving map[string]bool
	// emptied is what Antifailure itself removed when the change was started.
	emptied Emptied
	// RecordsCompared is how many tables with records were compared as a whole, after
	// something was done to the database. It is zero when a loss was excused.
	RecordsCompared int `json:"records_compared,omitempty"`
	// Only records from this many finished files survived an interruption.
	CommittedFiles int  `json:"committed_files,omitempty"`
	RecordsSkipped bool `json:"records_skipped,omitempty"`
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
	// Waits is who had to wait for a table and how long. Nil when nobody could look.
	Waits []Wait `json:"waits,omitempty"`
	// LocksNotObserved says that Locks is empty because nothing saw the
	// migrations' locks, not because they took none. Missing says why.
	LocksNotObserved bool `json:"locks_not_observed,omitempty"`
	// LocksUnreadMS is the longest time in which nobody looked at the locks while
	// migrations ran, and never more than the longest of them ran. A lock that long can
	// have gone unseen. LocksCutOff says that the looks ended before the migrations did.
	LocksUnreadMS float64 `json:"locks_unread_ms,omitempty"`
	LocksCutOff   bool    `json:"locks_cut_off,omitempty"`
	// LocksUnreadWhy is the error of the first look that failed.
	LocksUnreadWhy string `json:"locks_unread_why,omitempty"`
	// Lint is what the statements would do to a table this size.
	Lint []LintFinding `json:"lint,omitempty"`
	// SourceRows contains only exact counts from a verified full source copy.
	SourceRows map[string]int64 `json:"-"`
	LargeRows  int              `json:"-"`
	// BranchRows is what the branch held in each table before the migrations
	// ran, keyed the way the lock sampler names a relation. It is the
	// denominator every timing above was measured over, and it is recorded
	// rather than recomputed because a timing without the size it was taken
	// at is a number nobody can put anywhere.
	BranchRows map[string]int64 `json:"branch_rows,omitempty"`
	// Slow is every statement that production would stop, or nearly. See compareLimits.
	Slow []SlowStatement `json:"slow_for_production,omitempty"`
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
	// Failed means the migrations did not finish. Broke says whether the
	// failure counts against the migration.
	Failed bool   `json:"failed"`
	Error  string `json:"error,omitempty"`
	// Declined covers refusals and interruptions for older readers.
	Declined bool `json:"declined,omitempty"`
	// Interrupted means the test copy could not finish. OwnTimeout names
	// the limit set by the migration when that caused a real failure.
	Interrupted Interruption `json:"interrupted,omitempty"`
	OwnTimeout  string       `json:"own_timeout,omitempty"`
	// Missing says what could not be measured, and why.
	Missing []string `json:"missing,omitempty"`
}

// Files reads the migrations of a release for another copy of the same database. It knows
// what the rehearsal knew of the base branch, so it picks the same files.
func (r *Rehearsal) Files(fsys fs.FS, m *schema.Manifest) MigrationSet {
	set := Locate(fsys, m)
	if r != nil {
		set.base, set.startedEmpty = r.base, r.startedEmpty
	}
	return set
}

// Broke reports a migration that was run and did not apply, which is what would have
// happened in production.
func (r *Rehearsal) Broke() bool { return r != nil && r.Failed && !r.Declined && r.Interrupted == "" }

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
	r := Rehearsal{Tool: set.Tool, Applier: applier.Name(), LargeRows: largeRows}
	if set.Reason != "" {
		r.Missing = append(r.Missing, set.Reason)
	}

	r.digests = make(map[string]string)
	set.digests = r.digests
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
			"no ledger table was found on the branch under "+strings.Join(ledgerTables, ", ")+
				", so every file in "+set.Dir+" is treated as pending. Name the table the "+
				"project's runner writes under database.migrations.table")
	}
	r.applied, r.base, r.startedEmpty = applied, set.base, set.startedEmpty
	r.Pending = set.Pending(applied)
	for _, note := range []string{set.clashNote(applied), set.undoNote(r.Pending, applied)} {
		if note != "" {
			r.Missing = append(r.Missing, note)
		}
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
		stmts = append(stmts, m.Statements()...)
	}
	if len(stmts) > 0 {
		r.Lint = Lint(stmts, schema, largeRows)
	}

	r.External = !set.SQLAvailable() && set.Tool != ToolNone
	checkRecords := len(r.Pending) > 0 || r.External
	var original *recordSnapshot
	if checkRecords {
		// Before the event triggers, because the copies are no part of the migration.
		original = settledRecords(ctx, conn, nil, recordTime)
		r.values = NewValues(conn)
		r.values.Keep(ctx, &Records{snap: original})
		r.values.Triggers(ctx)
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
	var helpers []uint32
	if checkRecords && watcher != nil {
		if err := conn.QueryRow(ctx, `SELECT ARRAY['af_insights_ddl'::regclass::oid,'af_insights_rewrites'::regclass::oid]`).Scan(&helpers); err != nil {
			return r, err
		}
	}

	before := Recorded(ctx, conn, set.Tool)

	waits := newWaitLog(ctx, watch)
	locks := watchLocks(ctx, watch, exclude, LockSampleInterval, waits)
	clock := startStopwatch()
	runsTransactions := r.apply(ctx, url, applier, locks)
	r.TotalMS = max(0, clock.elapsedMS()-locks.waitedMS())
	r.Locks = locks.finish()
	annotateLockTimeout(r.Lint, r.Locks)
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
	r.Waits = waits.result(r.Statements)

	if r.Interrupted != "" {
		if checkRecords {
			r.compareCommitted(ctx, original, func() *recordSnapshot {
				return settledRecords(ctx, conn, helpers, 3*recordTime)
			})
		}
		return r, nil
	}
	// A tool's history that reads the same before and after says that the command
	// applied nothing. One that cannot be read says neither.
	after := Recorded(ctx, conn, set.Tool)
	readable := before != nil && after != nil
	same := readable && maps.Equal(before, after)
	if !set.SQLAvailable() {
		r.Recorded = after
		if readable {
			nameRan(r.Waits, before, after)
		}
		r.Unmoved = same
		r.Unseen = watcher == nil && len(r.Statements) == 0 && !same
	}

	// An empty list of locks reads as migrations that locked nothing. Where a
	// lock could have been missed, that has to be said.
	looks, refused, sampleErr := locks.observed()
	ran := len(r.Pending) > 0
	if !runsTransactions {
		// A project's own command has no pending files to count. Its history
		// says whether it applied anything, and where there is none to read,
		// what the server recorded does.
		ran = ran || (readable && !same)
		if !readable {
			ran = ran || len(r.Statements) > 0 || r.Unseen || set.Tool == ToolCommand
		}
	}
	switch {
	case runsTransactions && refused > 0:
		r.LocksNotObserved = len(r.Locks) == 0
		r.Missing = append(r.Missing, fmt.Sprintf("the locks of %d of %d migrations were not "+
			"all observed, because pg_locks could not be read before their COMMIT (%s)",
			refused, len(r.Pending), short(sampleErr)))
	case len(r.Locks) > 0:
	case runsTransactions:
		// A statement that cannot run in a transaction has no COMMIT to look
		// before, so its locks are seen only by the periodic reads.
		if anyRunsAlone(stmts, serverMajor(conn)) {
			r.LocksNotObserved = true
			r.Missing = append(r.Missing, notObserved(r.TotalMS, looks, sampleErr))
		}
	default:
		if ran {
			r.LocksNotObserved = true
			r.Missing = append(r.Missing, notObserved(r.TotalMS, looks, sampleErr))
		}
	}

	// Looks that came late, were refused or stopped leave more of a lock unseen.
	if ran || len(r.Locks) > 0 {
		// No lock was held for longer than the migration ran, so a longer time without
		// a look says nothing more. A project's own command is timed as a whole.
		most := time.Duration(r.TotalMS * float64(time.Millisecond))
		if runsTransactions {
			most = locks.longestFile()
		}
		apart := min(locks.apart(), most)
		r.LocksUnreadMS = float64(apart) / float64(time.Millisecond)
		r.LocksCutOff = locks.cutOff && apart > WideGap
		if sampleErr != nil {
			r.LocksUnreadWhy = short(sampleErr)
		}
		if apart > WideGap {
			r.Missing = append(r.Missing, fmt.Sprintf(LocksUnread+"%s at a "+
				"time, so a lock may have been held that much longer than the report says, or not seen",
				duration(r.LocksUnreadMS)))
		}
	}

	if checkRecords {
		now := settledRecords(ctx, conn, helpers, 3*recordTime)
		r.values.Compare(ctx, &Records{snap: now})
		r.compareRecords(original, now)
	}
	return r, nil
}

// apply keeps the completed work even when a later statement stopped the run.
func (r *Rehearsal) apply(ctx context.Context, url secrets.Value, applier Applier, locks *sampler) bool {
	var err error
	watched, transactions := applier.(transactionApplier)
	if transactions {
		r.Statements, r.completed, err = watched.applyWatched(ctx, url, r.Pending, locks)
	} else {
		r.Statements, err = applier.Apply(ctx, url, r.Pending)
	}
	if err != nil {
		r.stop(err)
		if r.Interrupted != "" {
			var failure *applyFailure
			if errors.As(err, &failure) {
				r.RecordsSkipped = !failure.isolated
			} else {
				// A connection failure before the first file leaves nothing to compare.
				r.RecordsSkipped = !transactions || r.completed > 0
			}
		}
	}
	return transactions
}

// LocksUnread opens the note about a time without a look. The gate knows the
// project's limit, and says it as a finding when a lock over it fits in that time.
const LocksUnread = "pg_locks was not read for up to "

// anyRunsAlone reports whether one of the statements ran outside a transaction.
func anyRunsAlone(stmts []Statement, major int) bool {
	return slices.ContainsFunc(stmts, func(st Statement) bool { return runsAlone(st.SQL, major) })
}

// notObserved says why no lock in a rehearsal by a project's own command, or by a
// statement that has no transaction to look into, does
// not mean that its migrations took none.
func notObserved(totalMS float64, looks int, err error) string {
	const notNone = "; no table locked here does not mean no lock was taken"
	if err != nil {
		return "the locks these migrations took were not observed, because pg_locks could not " +
			"be read while they ran (" + short(err) + ")" + notNone
	}
	reads := "reads"
	if looks == 1 {
		reads = "read"
	}
	return fmt.Sprintf("no lock was seen in %d %s of pg_locks while these migrations ran for "+
		"%s, one every %s, and a lock held for less than that can fall between two reads%s",
		looks, reads, duration(totalMS), LockSampleInterval, notNone)
}

// annotateLockTimeout adds the observed hold. It cannot predict the wait
// for another session to release its lock in production.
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
				" This migration test held locks on %s for at least %s, the strongest was %s. In "+
					"production, a query that one of them blocks waits until it is released.",
				l.Table, duration(l.HeldMS), l.Mode)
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
		// Keep the old display fallback. Only a unique match against the
		// original SQL is strong enough to change a warning.
		index, matches := -1, 0
		for i, st := range r.Statements {
			if st.raw != "" && st.raw == rw.Statement {
				if index < 0 {
					index = i
				}
				matches++
			}
		}
		if index < 0 {
			index = slices.IndexFunc(r.Statements, func(st StatementTiming) bool {
				return strings.EqualFold(normalise(st.SQL), normalise(rw.Statement))
			})
		}
		if index < 0 {
			index = slices.IndexFunc(r.Statements, func(st StatementTiming) bool {
				return strings.Contains(fold(st.SQL), strings.ToUpper(rw.Table)) &&
					strings.HasPrefix(fold(st.SQL), "ALTER TABLE")
			})
		}
		if index < 0 {
			index = len(r.Statements) - 1
		}
		st := &r.Statements[index]
		st.Rewrote = append(st.Rewrote, rw.Table)
		st.RewriteUncertain = st.RewriteUncertain || matches != 1
		st.RewriteGuessed = st.RewriteGuessed || matches == 0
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

// transactionApplier is an applier that opens and commits each migration's
// transaction itself, so it can let the lock sampler look just before each
// COMMIT, when everything the transaction still has locked can be seen.
//
// An applier that hands the migrations to the project's own tool cannot: the
// tool commits when it likes, in a process the rehearsal does not drive, and
// its locks are seen only if a periodic sample happens to land on them.
type transactionApplier interface {
	applyWatched(
		ctx context.Context, url secrets.Value, pending []Migration, locks *sampler,
	) ([]StatementTiming, int, error)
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
	out, _, err := a.applyWatched(ctx, url, pending, nil)
	return out, err
}

// applyWatched is Apply, with the lock sampler asked to look just before each
// COMMIT when locks is not nil.
func (a *SQLApplier) applyWatched(
	ctx context.Context, url secrets.Value, pending []Migration, locks *sampler,
) ([]StatementTiming, int, error) {
	config, err := pgx.ParseConfig(url.Reveal())
	if err != nil {
		return nil, 0, err
	}
	config.RuntimeParams["application_name"] = MigrationSession
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()

	var out []StatementTiming
	if locks != nil {
		defer locks.nextFile()
	}
	limits := newMigrationLimits()
	for i, m := range pending {
		if a.Progress != nil {
			a.Progress("rehearsing " + m.Name)
		}
		if locks != nil {
			locks.nextFile()
		}
		// Only Drizzle's migrations carry a time, and Drizzle keeps every
		// statement in a transaction.
		tx := &fileTx{conn: conn, limits: limits, whole: m.When > 0}
		start := len(out)
		file := startStopwatch()
		var notes []removal
		if locks != nil {
			tx.beforeCommit = locks.beforeCommit
		}
		for _, st := range splitStatements(m.Name, m.body(), func(line string) {
			if n, ok := parseRemoval(line); ok {
				notes = append(notes, n)
			}
		}) {
			clock := startStopwatch()
			ran, err := tx.exec(ctx, st.SQL)
			ms := clock.elapsedMS()
			if ran {
				out = append(out, StatementTiming{
					Migration: st.Migration, Index: st.Index,
					SQL: normalise(st.SQL), raw: st.SQL, MS: ms, limit: limits.ran,
				})
			}
			if err != nil {
				failure := &applyFailure{err, conn.IsClosed(), !tx.partial}
				tx.rollback(ctx)
				var pgErr *pgconn.PgError
				if url.Source() == "pgurl" && errors.As(err, &pgErr) && pgErr.Code == "42501" && strings.HasPrefix(pgErr.Message, "must be owner of extension ") {
					return out, i, declined("Not checked: this migration changes an extension, and the login of a copy may not do that")
				}
				return out, i, fmt.Errorf("%s statement %d: %w", m.Name, st.Index, verifyResource(ctx, url, failure, probeResource))
			}
		}
		if err := tx.commit(ctx); err != nil {
			failure := &applyFailure{err, conn.IsClosed(), false}
			return out, i, fmt.Errorf("%s: %w", m.Name, verifyResource(ctx, url, failure, probeResource))
		}
		if len(out) > start {
			out[start].removals = notes
			if locks != nil {
				ms, tables := file.elapsedMS(), locks.tablesInFile()
				for j := start; j < len(out); j++ {
					out[j].FileMS, out[j].FileTables = ms, tables
				}
			}
		}
	}
	return out, len(pending), nil
}

package masking

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/db/triggers"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
	"github.com/antifailure/antifailure/engine/internal/verify"
)

// The executor reads a chunk, computes the masked values in Go, and writes
// them back, one row at a time within a chunked transaction.
//
// Computing in Go rather than in SQL is not a performance choice. The
// transforms are deterministic functions of a key that never goes near the
// database, which is what makes the same customer map to the same fake
// customer across every table and every refresh. A database side function
// would need the key in the database, and a key in the database is a key in
// every backup of it.
//
// It can checkpoint per chunk, through a Checkpointer, so that an interrupted
// run resumes rather than starting over. That matters more than it sounds on a
// large table: a masking run that cannot resume is one that has to be restarted
// from the beginning every time somebody's laptop sleeps.
//
// No command passes a Checkpointer yet. `af golden refresh` and `af mask apply`
// both build executors without one, so an interrupted run of either starts from
// the beginning, and InterruptedError says so rather than promising a resume.
// The path is kept, and tested, for the checkpointer that is still to be wired.

// Checkpointer records progress so a run can resume.
//
// An interface rather than the state database directly, so the executor can be
// tested without one and so a hosted runner can put checkpoints somewhere else.
type Checkpointer interface {
	// Save records that a table is masked up to a row's address, encoded by
	// the executor as one value per primary key column.
	Save(ctx context.Context, table, key string) error
	// Load returns where a table got to, and whether there is a record.
	Load(ctx context.Context, table string) (string, bool, error)
	// Clear forgets a run's progress.
	Clear(ctx context.Context) error
}

// Progress reports how far a run has got.
type Progress struct {
	Table    string
	Rows     int64
	Total    int64
	Chunk    int
	Resumed  bool
	Finished bool
}

// Executor applies a plan to a database.
type Executor struct {
	key   *Key
	clock clock.Clock
	// checkpoints records progress, and may be nil for a run that does not
	// need to resume.
	checkpoints Checkpointer
	// report receives progress, and may be nil. reportMu serializes the calls:
	// parallel workers (execute_parallel.go) report from their own goroutines.
	report   func(Progress)
	reportMu sync.Mutex
	// keys counts what was replaced of the keys inside JSON.
	keys Keys
	// parallel is the most workers a run may use, and connect opens each one its
	// own connection. A run is parallel only when both are set and no checkpoints
	// are kept (execute_parallel.go).
	parallel int
	connect  func(ctx context.Context) (*pgx.Conn, error)
	// fks are the foreign keys prepareForeignKeys read for this run, kept so the
	// parallel planner does not read them a second time.
	fks []foreignKey
	// inherits are the tables that inherit from another one, for the same planner.
	inherits []inheritance
	// notLooked are the columns of Plan.NotLooked, and written the rows that were
	// written of each table that was not resumed.
	notLooked map[columnRef]bool
	// noneLeftOut are columns that this login may not write and that no key leaves a row
	// out of, so the run sends their table no write.
	noneLeftOut map[columnRef]bool
	written     sync.Map
	// computed are the columns the database computes from others.
	computed computedColumns
	// noReplica maps a table to the constraint that forbids running it under the
	// replica role (its rewritten columns are referenced, or it cascades).
	noReplica map[string]string
	// atOnce and keyMoves name tables that cannot be read page by page (selfReach).
	atOnce, keyMoves map[string]bool
	// orphansBefore counts the rows without a parent that each key had before the run.
	orphansBefore map[string]int64
	// wroteInReplica names the tables that were written in the replica role.
	wroteInReplica *sync.Map
	// childSideRewrite names the tables with a rewritten foreign key column.
	childSideRewrite map[string]bool
	// allowDeferred is ExecutorOptions.AllowDeferredKeys.
	allowDeferred bool
	// cutOff is ExecutorOptions.CutOff.
	cutOff []string
	// emptied is ExecutorOptions.Emptied.
	emptied bool
	// deferredKeys are the foreign keys masked together with their tables, in one
	// transaction (execute_deferred.go). deferredTables names those tables, which
	// never take the replica role and are never checkpointed.
	deferredKeys   []foreignKey
	deferredTables map[string]bool
	// beforeKeyCheck is a test seam: when set, applyDeferredGroup calls it on the
	// group's transaction right before SET CONSTRAINTS ALL IMMEDIATE, so a test can
	// break a row and watch the foreign key refuse it. Production code never sets it.
	beforeKeyCheck func(ctx context.Context, tx pgx.Tx) error
}

// ExecutorOptions configure an executor.
type ExecutorOptions struct {
	Key         *Key
	Clock       clock.Clock
	Checkpoints Checkpointer
	Progress    func(Progress)
	// AllowDeferredKeys lets a foreign key whose parent and child are rewritten by
	// the same keyed transform with the same Link be masked in one transaction, with
	// the key deferred until just before that transaction commits. Off by default:
	// a plan that needs it is refused with the usual message.
	//
	// Set only where the plan was made with WithDeferredKeys, so the plan that is
	// read and the plan that runs agree (the env test checks each call site). Only
	// the golden refresh and MaskApply set it, and both write a copy af created: an
	// executor is only ever given the target connection, so nothing it writes is a
	// source or a production database.
	AllowDeferredKeys bool
	// Parallel is the most tables a run rewrites at once, each on its own
	// connection. 0 or 1 is the serial run. Tables that must be written together
	// (a cascade, a deferred group, a foreign key a rewrite can reach) always run
	// on one connection, in the order a serial run uses (execute_parallel.go).
	//
	// The number of workers is also capped by the CPUs and by the connections the
	// target has free, and a run with fewer than two workers is serial.
	Parallel int
	// Connect opens another connection to the same target for a parallel worker.
	// The executor closes every connection it opens. Without it, or with
	// Checkpoints set, a run is serial whatever Parallel says.
	Connect func(ctx context.Context) (*pgx.Conn, error)
	// CutOff is what the function CutOff removed from this database before the run. A view may still
	// show rows from there, so the run has to know. The result does not repeat it.
	CutOff []string
	// Emptied says that rows were removed from this database before the run. A materialized
	// view can still hold them, so all are filled again.
	Emptied bool
}

// NewExecutor returns an executor for a key.
func NewExecutor(opts ExecutorOptions) (*Executor, error) {
	if opts.Key == nil {
		return nil, errors.New("masking: an executor needs a key")
	}
	if opts.Clock == nil {
		opts.Clock = clock.New()
	}
	return &Executor{
		key: opts.Key, clock: opts.Clock,
		checkpoints: opts.Checkpoints, report: opts.Progress,
		allowDeferred: opts.AllowDeferredKeys,
		parallel:      opts.Parallel, connect: opts.Connect, cutOff: opts.CutOff, emptied: opts.Emptied,
	}, nil
}

// Result is what a run did.
type Result struct {
	// Refused means plan validation stopped before the first write.
	Refused bool
	// Tables is how many tables were rewritten.
	Tables int
	// Rows is how many rows were rewritten.
	Rows int64
	// Duration is how long it took.
	Duration time.Duration
	// Resumed reports whether the run picked up from a checkpoint.
	Resumed bool
	// CopiedUnchanged names the columns the plan left exactly as they were
	// because no rule covered them and the default could not empty them.
	// Carried on the result so that the command that ran the plan can say
	// so beside its own success line, rather than leaving the fact in a plan
	// nobody re-reads.
	CopiedUnchanged []string
	// NotLooked is Plan.NotLooked, as the run found it.
	NotLooked []string
	// Left is what was cleaned outside the tables.
	Left Leftovers
}

// stageNamePattern is what a schema or table name must look like before it
// may appear in a phase name. A quoted identifier can hold a space, a newline
// or a sentence, and a phase name reaches the terminal, the event stream and
// the lifecycle tools, so only a plain identifier is written there.
var stageNamePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]{0,62}$`)

// stageTable names a table for a timing stage: "schema.name" when both parts
// are plain identifiers, and the fixed word "other" otherwise.
func stageTable(t Table) string {
	if !stageNamePattern.MatchString(t.Schema) || !stageNamePattern.MatchString(t.Name) {
		return "other"
	}
	return t.Schema + "." + t.Name
}

// deferredGroupStage names the timing stage of a deferred group by its first
// table, with the number of further tables in the group after a plus sign.
// Identifiers only: no row value reaches a phase name.
func deferredGroupStage(g deferredGroup) string {
	if len(g.tables) == 0 {
		return "mask/deferred"
	}
	name := "mask/" + stageTable(g.tables[0].Table)
	if n := len(g.tables) - 1; n > 0 {
		name += "+" + strconv.Itoa(n)
	}
	return name
}

// rowsDetail is the short note a masking stage carries on its timing.
func rowsDetail(rows int64) string {
	return strconv.FormatInt(rows, 10) + " rows"
}

// Apply runs a plan against a database.
//
// A plan with unresolved problems is refused. Running one partly is worse than
// not starting: the data is neither real nor safe and nothing says which rows
// are which.
func (e *Executor) Apply(ctx context.Context, conn *pgx.Conn, plan Plan) (Result, error) {
	if !plan.Runnable() {
		return Result{Refused: true}, fmt.Errorf("masking: the plan has %d problems and will not be run; %s",
			len(plan.Problems), describeProblems(plan.Problems))
	}
	started := e.clock.Now()
	res := Result{CopiedUnchanged: plan.CopiedUnchangedNames()}
	if err := refuseHiddenRows(ctx, conn, plan); err != nil {
		return Result{Refused: true}, err
	}
	if err := refuseReplicaSession(ctx, conn); err != nil {
		return Result{Refused: true}, interruption(ctx, err, "nothing yet", 0, false)
	}
	if err := refuseStoredStatistics(ctx, conn, plan, e.emptied); err != nil {
		return Result{Refused: true}, interruption(ctx, err, "nothing yet", 0, false)
	}
	removed, err := CutOff(ctx, conn)
	if err != nil {
		return Result{Refused: true}, err
	}
	res.Left.Removed = removed
	if err := e.prepareForeignKeys(ctx, conn, plan); err != nil {
		return Result{Refused: true}, interruption(ctx, err, "nothing yet", 0, false)
	}
	if err := refuseMissingRights(ctx, conn, plan); err != nil {
		return Result{Refused: true}, interruption(ctx, err, "nothing yet", 0, false)
	}
	plan = childrenFirst(plan, keyEdges(e.fks))
	if workers, units := e.parallelUnits(ctx, conn, plan); workers >= 2 {
		return e.applyParallel(ctx, conn, plan, units, workers, res, started)
	}

	// Deferred groups go first. Each is one transaction, so it is whole or not
	// written at all, and it takes no checkpoint, so a resumed run never sees it as
	// partly done.
	for _, g := range e.deferredGroups(plan) {
		rows, err := e.maskGroup(ctx, conn, g)
		if err != nil {
			res.Duration = e.clock.Since(started)
			return res, interruption(ctx, err, g.tables[0].Table.String(), res.Rows, false)
		}
		res.Rows += rows
		res.Tables += len(g.tables)
	}

	for _, tp := range plan.Tables {
		if e.deferredTables[tp.Table.String()] {
			continue
		}
		rows, resumed, err := e.maskTable(ctx, conn, tp)
		res.Rows += rows
		res.Resumed = res.Resumed || resumed
		if err != nil {
			res.Duration = e.clock.Since(started)
			// Resumable is what the checkpoint promises for this table, not what the
			// store said. A table with no primary key is never checkpointed, and
			// neither is one whose key is rewritten, which is read whole (readWhole).
			return res, interruption(ctx, err, tp.Table.String(), res.Rows,
				e.checkpoints != nil && len(tp.OrderBy) > 0 && e.resumable(tp))
		}
		res.Tables++
	}
	if err := e.maskUnreached(ctx, conn, plan, &res); err != nil {
		res.Duration = e.clock.Since(started)
		return res, err
	}
	if err := e.checkForeignKeys(ctx, conn, plan); err != nil {
		res.Duration = e.clock.Since(started)
		return res, err
	}
	if err := e.everyRowSeen(ctx, conn, plan); err != nil {
		res.Duration = e.clock.Since(started)
		return res, err
	}
	if err := e.clearLeftovers(ctx, conn, plan, &res); err != nil {
		res.Duration = e.clock.Since(started)
		return res, err
	}
	res.Duration = e.clock.Since(started)
	return res, nil
}

// maskGroup rewrites one deferred group, inside its timing stage.
func (e *Executor) maskGroup(ctx context.Context, conn *pgx.Conn, g deferredGroup) (int64, error) {
	var rows int64
	err := phasetime.StageDetail(ctx, deferredGroupStage(g), func() (string, error) {
		var err error
		rows, err = e.applyDeferredGroup(ctx, conn, g)
		return rowsDetail(rows), err
	})
	return rows, err
}

// maskTable rewrites one table, inside its timing stage.
func (e *Executor) maskTable(ctx context.Context, conn *pgx.Conn, tp TablePlan) (int64, bool, error) {
	var rows int64
	var resumed bool
	err := phasetime.StageDetail(ctx, "mask/"+stageTable(tp.Table), func() (string, error) {
		var err error
		rows, resumed, err = e.applyTable(ctx, conn, tp)
		return rowsDetail(rows), err
	})
	return rows, resumed, err
}

// emit hands one progress report to the caller's callback, one at a time.
// Parallel workers report from their own goroutines, and the caller counts with
// a plain variable.
func (e *Executor) emit(p Progress) {
	if e.report == nil {
		return
	}
	e.reportMu.Lock()
	defer e.reportMu.Unlock()
	e.report(p)
}

// interruption is the error for a run that failed at table. When the context
// ended, the failure is an InterruptedError saying how far the run got; otherwise
// the store's error is returned unchanged.
//
// Asked of the context and not of the error, because the error is whatever the
// store said about the statement in flight. A cancellation that takes the
// connection down with it arrives as unexpected EOF, with no cancellation in its
// chain.
func interruption(ctx context.Context, err error, table string, rows int64, resumable bool) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return &InterruptedError{Table: table, Rows: rows, Resumable: resumable, cause: ctxErr, store: err}
	}
	return err
}

// InterruptedError is what Apply returns when its context ends during a run.
//
// It replaces what the store said. A control C during `af golden refresh` used
// to print "masking: writing public.customers: unexpected EOF", which reads as a
// broken database and says nothing anybody can act on. What matters is the rows:
// how many were written, that the chunk in flight was not, and whether running
// again carries on or starts over. The store's error stays in the chain for
// anyone who wants it.
type InterruptedError struct {
	// Table is the table being rewritten when the run stopped.
	Table string
	// Rows is how many rows the run wrote and committed before it stopped.
	Rows int64
	// Resumable reports whether progress was being recorded for that table, so
	// that the next run with the same checkpoints carries on after the last
	// chunk that committed.
	Resumable bool

	cause error
	store error
}

func (e *InterruptedError) Error() string {
	stopped := "was interrupted"
	if errors.Is(e.cause, context.DeadlineExceeded) {
		stopped = "was interrupted when its deadline passed"
	}
	// Neutral about what to do next, because the right answer depends on the
	// caller: a refresh can simply run again from the source, and a branch that
	// is now partly masked cannot be masked again, since masking a masked value
	// changes it. The caller adds that sentence.
	next := "nothing records where it got to, so a run cannot carry on from here"
	if e.Resumable {
		next = "the next run with the same checkpoints resumes after the last chunk that committed"
	}
	return fmt.Sprintf("masking %s while rewriting %s, after %d rows were written and committed; "+
		"the chunk in flight was rolled back, and %s", stopped, e.Table, e.Rows, next)
}

// Unwrap returns the context's reason and the store's error, so errors.Is finds
// context.Canceled whatever the store reported.
func (e *InterruptedError) Unwrap() []error { return []error{e.cause, e.store} }

func describeProblems(problems []Assignment) string {
	parts := make([]string, 0, len(problems))
	for _, p := range problems {
		parts = append(parts, fmt.Sprintf("%s.%s: %s", p.Table, p.Column.Name, p.Problem))
	}
	return strings.Join(parts, "; ")
}

// rewritesKey reports whether the plan rewrites a column of the table's own
// primary key, which is the order its chunks are read in.
func rewritesKey(tp TablePlan) bool {
	for _, k := range tp.OrderBy {
		for _, c := range tp.Columns {
			if c.Column.Name == k {
				return true
			}
		}
	}
	return false
}

// readWhole returns the plan to run for a table: unchanged, or with no chunking
// when the table's primary key is itself rewritten.
//
// A chunk resumes after the last key the one before it read, and a rewrite
// moves a key: one masked in an earlier chunk lands anywhere in the order,
// including after the resume point, where a later chunk reads it again and
// masks the masked value. A column elsewhere that shares the link, masked once,
// then no longer joins it. A table that fits in one chunk is not spared: the
// loop stops at a chunk that reads nothing, so it reads once more after the
// last real key and finds every key that was masked to a value past it. That
// is a few keys of a table of random ones, and every key when the real ones
// sort before the masked ones. Read whole, every row is read before any is
// written, at the cost of holding the table's rewritten columns in memory,
// which is what a table with no key at all already costs.
func readWhole(tp TablePlan) TablePlan {
	// An indexed replacement may need a value held in a later chunk.
	if rewritesKey(tp) || canStageShape(tp.Table) && tp.swapsTextKeys() {
		tp.ChunkSize = 0
	}
	return tp
}

// wholeTable is readWhole for this run, which knows more than the plan: a primary key
// can change without being rewritten (keyMoves). It also reports whether the rows are
// written in one statement, for a table whose own rows change behind the statement that
// writes another one (atOnce): the database changes them when the statement is over,
// and none has to be found again.
func (e *Executor) wholeTable(tp TablePlan) (TablePlan, bool) {
	tp = readWhole(tp)
	table := tp.Table.String()
	if e.atOnce[table] || e.keyMoves[table] {
		tp.ChunkSize = 0
	}
	return tp, e.atOnce[table]
}

// everyRowSeen compares the rows that were written of each table with those that it holds
// when the run is over. A row that something else added on the way was never masked, and
// one that a page skipped or wrote twice shows here too. A resumed table does not count:
// its first rows were written by another run.
func (e *Executor) everyRowSeen(ctx context.Context, conn *pgx.Conn, plan Plan) error {
	var counts []string
	var tables []TablePlan
	for _, tp := range plan.Tables {
		if _, ok := e.written.Load(tp.Table.String()); ok {
			counts = append(counts, fmt.Sprintf("(SELECT count(*) FROM %s%s)", alone(tp.Table), tp.Table.dialect().Qualify(tp.Table)))
			tables = append(tables, tp)
		}
	}
	if len(counts) == 0 {
		return nil
	}
	var held []int64
	if err := conn.QueryRow(ctx, "SELECT ARRAY["+strings.Join(counts, ", ")+"]").Scan(&held); err != nil {
		return fmt.Errorf("masking: counting the rows after masking: %s", sqlState(err))
	}
	for i, tp := range tables {
		if written, _ := e.written.Load(tp.Table.String()); held[i] != written.(int64) {
			return fmt.Errorf("masking: %s holds %d rows and %d were written, so the table changed while it was masked and some rows can keep real values. "+
				"Let nothing else write to the copy, and run masking again on a new one", tp.Table, held[i], written)
		}
	}
	return nil
}

// resumable reports whether the table is written in chunks.
func (e *Executor) resumable(tp TablePlan) bool {
	tp, _ = e.wholeTable(tp)
	return tp.ChunkSize > 0
}

// applyTable rewrites one table, chunk by chunk.
func (e *Executor) applyTable(ctx context.Context, conn *pgx.Conn, tp TablePlan) (int64, bool, error) {
	if len(tp.Columns) == 0 {
		return 0, false, nil
	}
	tp, _ = e.wholeTable(tp)

	var after []string
	resumed := false
	if e.checkpoints != nil && (tp.ChunkSize > 0 || rewritesKey(tp) || e.keyMoves[tp.Table.String()]) {
		saved, ok, err := e.checkpoints.Load(ctx, tp.Table.String())
		if err != nil {
			return 0, false, err
		}
		if ok {
			if after, err = decodeCheckpoint(tp, saved); err != nil {
				return 0, false, err
			}
			resumed = true
		}
	}

	var total int64
	chunk := 0
	for {
		n, last, err := e.applyChunk(ctx, conn, tp, after)
		if err != nil {
			return total, resumed, err
		}
		total += n
		chunk++
		if n == 0 {
			break
		}
		after = last
		if e.checkpoints != nil && tp.ChunkSize > 0 {
			// Saved after the chunk is committed, so a crash between the two
			// re-runs a chunk rather than skipping one. Masking a row twice is
			// harmless because the transforms are deterministic; skipping one
			// ships real data.
			if err := e.checkpoints.Save(ctx, tp.Table.String(), encodeCheckpoint(after)); err != nil {
				return total, resumed, err
			}
		}
		e.emit(Progress{
			Table: tp.Table.String(), Rows: total, Total: tp.Rows(),
			Chunk: chunk, Resumed: resumed,
		})
		if tp.ChunkSize == 0 {
			break
		}
	}
	if !resumed {
		e.written.Store(tp.Table.String(), total)
	}
	e.emit(Progress{Table: tp.Table.String(), Rows: total, Total: tp.Rows(), Finished: true})
	return total, resumed, nil
}

// applyChunk reads a chunk and writes it back inside one transaction.
//
// The read is inside the transaction rather than before it so that both see
// one snapshot. That matters most for a table with no primary key, which is
// addressed by ctid: a physical row identifier is only meaningful within the
// transaction that read it, and updating by one from an earlier snapshot would
// silently match nothing.
//
// The transaction is this function's own, so each chunk commits on its own. A
// caller that needs several writes to commit or roll back together calls
// applyChunkOn with a transaction it owns.
func (e *Executor) applyChunk(
	ctx context.Context, conn *pgx.Conn, tp TablePlan, after []string,
) (int64, []string, error) {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return 0, nil, fmt.Errorf("masking: starting a transaction for %s: %w", tp.Table, err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	chunk, err := e.applyChunkOn(ctx, tx, tp, after)
	if err != nil {
		return 0, nil, err
	}
	if chunk.rows == 0 {
		return 0, after, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, nil, fmt.Errorf("masking: committing %s: %w", tp.Table, err)
	}
	// Checked after the commit, on the connection, because the state the table
	// is left in is the one that matters.
	if len(chunk.triggers) > 0 {
		if err := e.verifyTriggers(ctx, conn, tp, chunk.triggers); err != nil {
			return 0, nil, err
		}
	}
	return chunk.rows, chunk.last, nil
}

// chunkRow is one row of a chunk: its address, then the current values of the
// columns being rewritten.
type chunkRow struct {
	key    []string
	values []*string
}

// chunkWrite is what applyChunkOn did to the transaction it was given.
type chunkWrite struct {
	rows int64
	// last is the address of the chunk's last row, where the next chunk starts.
	last []string
	// triggers are the table's UPDATE triggers as they were before the chunk
	// suspended them. verifyTriggers checks them once the caller has committed.
	triggers []triggers.Trigger
}

// applyChunkOn reads a chunk and rewrites it on a transaction the caller owns.
//
// It neither begins nor commits. Its writes are visible on tx alone until the
// caller commits or rolls back. The triggers it suspends are put back before it
// returns, still inside tx, so a caller that commits leaves them as they were.
// Checkpoints and the trigger check after a commit belong to the caller.
func (e *Executor) applyChunkOn(
	ctx context.Context, tx pgx.Tx, tp TablePlan, after []string,
) (chunkWrite, error) {
	batch, err := readChunk(ctx, tx, tp, after)
	if err != nil {
		return chunkWrite{}, err
	}
	if len(batch) == 0 {
		return chunkWrite{last: after}, nil
	}

	// The application's own UPDATE triggers would refuse the rewrite (a guard on
	// an append only audit table did), so they are suspended for this
	// transaction and put back before it commits.
	triggersBefore, err := readUserTriggers(ctx, tx, tp.Table.dialect().Qualify(tp.Table))
	if err != nil {
		return chunkWrite{}, fmt.Errorf("masking: reading the triggers of %s: %w", tp.Table, err)
	}
	restoreTriggers, err := e.suspendTriggers(ctx, tx, tp)
	if err != nil {
		return chunkWrite{}, err
	}

	last, err := e.writeChunk(ctx, tx, tp, batch)
	if err != nil {
		return chunkWrite{}, err
	}
	if err := restoreTriggers(ctx); err != nil {
		return chunkWrite{}, err
	}
	return chunkWrite{rows: int64(len(batch)), last: last, triggers: triggersBefore}, nil
}

// readChunk reads the rows after an address on tx. Each row carries its address
// first, then the values of the columns being rewritten.
func readChunk(ctx context.Context, tx pgx.Tx, tp TablePlan, after []string) ([]chunkRow, error) {
	swaps := tp.swapsTextKeys()
	if swaps && !canStageShape(tp.Table) {
		return nil, fmt.Errorf("masking: plan %s again with string_remap. %s", tp.Table, chunkedWhy)
	}
	if swaps {
		// Bound the query too. Closing a result can drain the rest of it.
		tp.ChunkSize = maxShapeRows + 1
	}
	selectSQL, args := tp.selectChunk(after)
	rows, err := tx.Query(ctx, selectSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("masking: reading %s: %w", tp.Table, err)
	}
	defer rows.Close()

	width := tp.AddressWidth()
	var batch []chunkRow
	for rows.Next() {
		// A stale estimate must not put an unbounded table in memory.
		if swaps && len(batch) >= maxShapeRows {
			return nil, fmt.Errorf("masking: %s has more than %d rows. Run ANALYZE on it and plan again, or use string_remap", tp.Table, maxShapeRows)
		}
		vals, scanErr := rows.Values()
		if scanErr != nil {
			return nil, fmt.Errorf("masking: reading %s: %w", tp.Table, scanErr)
		}
		if len(vals) != width+len(tp.Columns) {
			return nil, fmt.Errorf("masking: reading %s: a chunk row has %d columns and the plan "+
				"expects %d key columns and %d values", tp.Table, len(vals), width, len(tp.Columns))
		}
		r := chunkRow{key: make([]string, width)}
		for j := 0; j < width; j++ {
			r.key[j] = fmt.Sprint(vals[j])
		}
		for i := range tp.Columns {
			r.values = append(r.values, toStringPtr(vals[width+i]))
		}
		batch = append(batch, r)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("masking: reading %s: %w", tp.Table, err)
	}
	return batch, nil
}

// Replaced says which columns had keys inside JSON that were replaced.
func (e *Executor) Replaced() []verify.ReplacedKeys { return e.keys.Replaced() }

// writeChunk computes the masked values for a chunk and writes them on tx. It
// returns the address of the last row written.
func (e *Executor) writeChunk(ctx context.Context, tx pgx.Tx, tp TablePlan, batch []chunkRow) ([]string, error) {
	for i, a := range tp.Columns {
		if indexedShape(a) {
			if err := e.stageShape(ctx, tx, tp, batch, i); err != nil {
				return nil, err
			}
		}
	}
	if _, atOnce := e.wholeTable(tp); atOnce {
		return e.writeAtOnce(ctx, tx, tp, batch)
	}
	stmt := tp.Compile()
	var last []string

	// One round trip for the whole chunk, not one per row: at 40 ms to the
	// database a row at a time was about 17 rows a second, and a 388 thousand row
	// copy took hours (fourth Posthouse proof, P4-5). The statements and their
	// order are the same, inside the same transaction.
	pipeline := &pgx.Batch{}
	for _, r := range batch {
		masked, err := e.maskRow(tp, r)
		if err != nil {
			return nil, err
		}
		params := make([]any, 0, len(tp.Columns)+len(r.key))
		for _, k := range r.key {
			params = append(params, k)
		}
		for _, v := range masked {
			params = append(params, v)
		}
		pipeline.Queue(stmt.SQL, params...)
		last = r.key
	}
	br := tx.SendBatch(ctx, pipeline)
	for range batch {
		tag, err := br.Exec()
		if err != nil {
			_ = br.Close()
			return nil, fmt.Errorf("masking: writing %s: %w", tp.Table, err)
		}
		// Each statement addresses one row that was read a moment ago on this
		// transaction, and Postgres reports no error when it changes nothing: a row
		// security policy, or a rule that acts instead of the update. The row still
		// holds its real values, and counting it as masked is how that went unseen.
		if tag.RowsAffected() == 0 {
			_ = br.Close()
			return nil, fmt.Errorf("masking: a row of %s was read and its update changed no row, so its real values would stay and the run stops. "+
				"Two things do this. If a row security policy lets this role read a row it may not update, run masking as the table's owner, or "+
				"as a role the policy does not apply to. If it has a rewrite rule "+
				"for UPDATE that this role cannot switch off, drop that rule (DROP RULE)", tp.Table)
		}
	}
	if err := br.Close(); err != nil {
		return nil, fmt.Errorf("masking: writing %s: %w", tp.Table, err)
	}
	return last, nil
}

// maskRow computes the masked values of one row, in the plan's column order.
func (e *Executor) maskRow(tp TablePlan, r chunkRow) ([]*string, error) {
	out := make([]*string, len(tp.Columns))
	for i, c := range tp.Columns {
		if indexedShape(c) {
			out[i] = r.values[i]
			continue
		}
		transform, ok := Lookup(c.Transform)
		if !ok {
			return nil, fmt.Errorf("masking: no transform called %s", c.Transform)
		}
		masked, err := transform.Apply(e.key, e.keys.Column(tp.Table, c), r.values[i])
		if err != nil {
			return nil, fmt.Errorf("masking: %s.%s: %w", tp.Table, c.Column.Name, err)
		}
		out[i] = masked
	}
	return out, nil
}

// writeAtOnce writes every row that was read in one statement (wholeTable).
func (e *Executor) writeAtOnce(ctx context.Context, tx pgx.Tx, tp TablePlan, batch []chunkRow) ([]string, error) {
	width := tp.AddressWidth()
	lists := make([][]*string, width+len(tp.Columns))
	for _, r := range batch {
		masked, err := e.maskRow(tp, r)
		if err != nil {
			return nil, err
		}
		for i := range r.key {
			lists[i] = append(lists[i], &r.key[i])
		}
		for i, v := range masked {
			lists[width+i] = append(lists[width+i], v)
		}
	}
	params := make([]any, len(lists))
	for i := range lists {
		params[i] = lists[i]
	}
	tag, err := tx.Exec(ctx, updateAtOnce(tp), params...)
	if err != nil {
		return nil, fmt.Errorf("masking: writing %s: %w", tp.Table, err)
	}
	if tag.RowsAffected() != int64(len(batch)) {
		return nil, fmt.Errorf("masking: %d rows of %s were read and the update changed %d, so real values would stay and the run stops. "+
			"Run masking as the table's owner", len(batch), tp.Table, tag.RowsAffected())
	}
	return batch[len(batch)-1].key, nil
}

// selectChunk builds the read for one chunk, in the table's own dialect.
func (tp TablePlan) selectChunk(after []string) (string, []any) {
	q := tp.Table.dialect().SelectChunk(tp, after)
	return q.SQL, q.Args
}

// checkpointPrefix marks a checkpoint that carries a row's whole address.
const checkpointPrefix = "keys:"

// encodeCheckpoint records a row's address, one value per primary key column.
func encodeCheckpoint(address []string) string {
	b, _ := json.Marshal(address)
	return checkpointPrefix + string(b)
}

// decodeCheckpoint reads back an address, and refuses one it cannot trust.
//
// A checkpoint without the prefix was written when a row was addressed by the
// text of its first key column alone and pages were ordered by that text. It is
// refused rather than read: it names no whole address, and its position in text
// order is not a position in the key's order, so resuming from it could skip
// rows, and a skipped row ships what production had. An address with a different
// number of values than the key has columns means the key changed since it was
// written, and is refused for the same reason.
func decodeCheckpoint(tp TablePlan, saved string) ([]string, error) {
	restart := fmt.Sprintf("clear the masking checkpoints and mask %s from the beginning", tp.Table)
	if !strings.HasPrefix(saved, checkpointPrefix) {
		return nil, fmt.Errorf("masking: the checkpoint for %s was written by a version that addressed "+
			"a row by the text of its first key column alone, and resuming from it could skip rows; %s",
			tp.Table, restart)
	}
	var address []string
	if err := json.Unmarshal([]byte(strings.TrimPrefix(saved, checkpointPrefix)), &address); err != nil {
		return nil, fmt.Errorf("masking: the checkpoint for %s cannot be read (%w); %s", tp.Table, err, restart)
	}
	if len(tp.OrderBy) == 0 || len(address) != len(tp.OrderBy) {
		return nil, fmt.Errorf("masking: the checkpoint for %s names %d key values and the table's "+
			"primary key has %d columns, so the key changed since it was written; %s",
			tp.Table, len(address), len(tp.OrderBy), restart)
	}
	return address, nil
}

// toStringPtr converts a scanned value to the shape a transform takes.
//
// Null is a pointer to nothing rather than an empty string, because the two
// mean different things in every schema and a transform that cannot tell them
// apart turns every missing value into a present one.
func toStringPtr(v any) *string {
	if v == nil {
		return nil
	}
	switch value := v.(type) {
	case string:
		return &value
	case []byte:
		s := string(value)
		return &s
	default:
		s := fmt.Sprint(value)
		return &s
	}
}

// PreviewRow is one column's value before and after.
type PreviewRow struct {
	Column string
	Before string
	After  string
}

// Preview transforms a few rows in memory and writes nothing.
//
// Somebody iterating on rules has to see the output before committing to it,
// and the alternative, applying and looking, is irreversible on a branch they
// may want to keep.
func Preview(
	ctx context.Context, conn *pgx.Conn, tp TablePlan, key *Key, rows int,
) ([][]PreviewRow, error) {
	limited := tp
	limited.ChunkSize = rows
	selectSQL, args := limited.selectChunk(nil)

	result, err := conn.Query(ctx, selectSQL, args...)
	if err != nil {
		return nil, fmt.Errorf("masking: reading %s: %w", tp.Table, err)
	}
	defer result.Close()

	var out [][]PreviewRow
	for result.Next() {
		vals, scanErr := result.Values()
		if scanErr != nil {
			return nil, scanErr
		}
		var row []PreviewRow
		for i, c := range tp.Columns {
			before := toStringPtr(vals[tp.AddressWidth()+i])
			col := (*Keys)(nil).Column(tp.Table, c)
			transform, ok := Lookup(c.Transform)
			if !ok {
				continue
			}
			after, applyErr := transform.Apply(key, col, before)
			if applyErr != nil {
				return nil, fmt.Errorf("masking: %s.%s: %w", tp.Table, c.Column.Name, applyErr)
			}
			row = append(row, PreviewRow{
				Column: c.Column.Name,
				Before: orNull(before),
				After:  orNull(after),
			})
		}
		out = append(out, row)
	}
	return out, result.Err()
}

// orNull renders a value, distinguishing a missing one from an empty one.
func orNull(v *string) string {
	if v == nil {
		return "(null)"
	}
	return *v
}

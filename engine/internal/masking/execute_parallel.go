package masking

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"sort"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// Parallel masking.
//
// A run rewrites its tables in units. A unit is tables that must be written in
// one order by one connection, because each one's result depends on another's
// or they share rows; units do not share rows, so they can be written at the same
// time, each on its own connection. Within a unit the order is the serial order:
// deferred groups first, then the other tables in plan order.
//
// Two tables are in one unit when any of these holds:
//
//   - a foreign key joins them and a column the run changes (reach) is on either side
//     of it, so a rewrite on one side is checked or cascaded into the other;
//   - a foreign key joins them with a non-NO ACTION update or delete action and
//     the parent is in the plan, so the database writes the child when the parent
//     is rewritten;
//   - they are in the same deferred group, which is one transaction and never
//     split;
//   - one inherits from the other. A parent is read and rewritten together with the
//     rows of every table under it, so two workers would write the same rows: the one
//     that came second found a row without a key moved, changed nothing, and stopped
//     the run.
//
// Tables outside the plan take part in the joining too, so two plan tables that
// both reach one child through a foreign key end up in the same unit.
//
// The masked values do not depend on the schedule: each value is a function of
// the key and the value it had, and the key is the same on every connection.
// Triggers are suspended and foreign keys checked on each connection exactly as a
// serial run does it. checkForeignKeys runs once, on the main connection, after
// every worker has finished.

// parallelReservedConns is how many connections the target keeps back for other
// clients when a parallel run counts the connections it can open.
const parallelReservedConns = 5

// unionFind joins table names. It is not safe for concurrent use.
type unionFind struct {
	parent map[string]string
}

func newUnionFind() *unionFind { return &unionFind{parent: map[string]string{}} }

func (u *unionFind) find(x string) string {
	p, seen := u.parent[x]
	if !seen {
		u.parent[x] = x
		return x
	}
	if p == x {
		return x
	}
	r := u.find(p)
	u.parent[x] = r
	return r
}

func (u *unionFind) union(a, b string) {
	ra, rb := u.find(a), u.find(b)
	if ra != rb {
		u.parent[ra] = rb
	}
}

// maskUnits groups a plan's tables into units that can be written independently.
//
// fks is every foreign key in the database and deferredKeys the ones masked in a
// deferred group. inherits is every pair of tables where one inherits from the
// other, and computed the columns the database computes from others. Units are ordered by their first table in plan order. Within a
// unit the deferred groups come first, each group's tables in plan order and the
// groups in the order they first appear, then the other tables in plan order.
// That is the order a serial run writes them in, restricted to the unit.
func maskUnits(plan Plan, fks []foreignKey, deferredKeys []foreignKey, inherits []inheritance, computed computedColumns) [][]TablePlan {
	changes := reachOf(rewrittenColumns(plan), keyEdges(fks), computed)
	planned := map[string]bool{}
	for _, tp := range plan.Tables {
		planned[tp.Table.String()] = true
	}
	deferred := map[string]bool{}
	for _, f := range deferredKeys {
		deferred[f.childPlan()] = true
		deferred[f.parentPlan()] = true
	}

	units := newUnionFind()
	for _, f := range fks {
		cascades := planned[f.parentPlan()] && (f.onUpdate != "a" || f.onDelete != "a")
		if cascades || changes.touches(f.parentPlan(), f.parentCols) || changes.touches(f.childPlan(), f.childCols) {
			units.union(f.childPlan(), f.parentPlan())
		}
	}
	for _, i := range inherits {
		units.union(i.child, i.parent)
	}
	groups := newUnionFind()
	for _, f := range deferredKeys {
		units.union(f.childPlan(), f.parentPlan())
		groups.union(f.childPlan(), f.parentPlan())
	}

	index := map[string]int{}
	var out [][]TablePlan
	for _, tp := range plan.Tables {
		r := units.find(tp.Table.String())
		i, seen := index[r]
		if !seen {
			i = len(out)
			index[r] = i
			out = append(out, nil)
		}
		out[i] = append(out[i], tp)
	}

	for i, unit := range out {
		var grouped [][]TablePlan
		groupAt := map[string]int{}
		var rest []TablePlan
		for _, tp := range unit {
			name := tp.Table.String()
			if !deferred[name] {
				rest = append(rest, tp)
				continue
			}
			r := groups.find(name)
			gi, seen := groupAt[r]
			if !seen {
				gi = len(grouped)
				groupAt[r] = gi
				grouped = append(grouped, nil)
			}
			grouped[gi] = append(grouped[gi], tp)
		}
		var ordered []TablePlan
		for _, g := range grouped {
			ordered = append(ordered, g...)
		}
		out[i] = append(ordered, rest...)
	}
	return out
}

// chooseWorkers is how many workers a parallel run uses. maxConns and backends
// are the target's max_connections and its current sessions, the run's own
// connection among them, so the workers need the free slots beyond those,
// keeping parallelReservedConns back. Fewer than two means a serial run.
func chooseWorkers(parallel, units, cpus int, maxConns, backends int64) int {
	n := parallel
	if units < n {
		n = units
	}
	if cpus < n {
		n = cpus
	}
	free := maxConns - backends - parallelReservedConns
	if free < 0 {
		free = 0
	}
	if free < int64(n) {
		n = int(free)
	}
	return n
}

// connectionHeadroom reads the target's connection limit and how many sessions
// are open on it.
func connectionHeadroom(ctx context.Context, conn *pgx.Conn) (maxConns, backends int64, err error) {
	err = conn.QueryRow(ctx,
		`SELECT current_setting('max_connections')::int8, (SELECT count(*) FROM pg_stat_activity)`).
		Scan(&maxConns, &backends)
	return maxConns, backends, err
}

// parallelUnits decides whether a run is parallel. It returns the workers to use
// and the units they share, or zero workers for a serial run. A run is serial
// when Parallel is below two, there is no Connect, checkpoints are kept, the plan
// has one unit, or the target has room for fewer than two workers. A headroom
// that cannot be read also gives a serial run: the parallel path is a speed-up,
// never a requirement.
func (e *Executor) parallelUnits(ctx context.Context, conn *pgx.Conn, plan Plan) (int, [][]TablePlan) {
	if e.parallel < 2 || e.connect == nil || e.checkpoints != nil {
		return 0, nil
	}
	units := maskUnits(plan, e.fks, e.deferredKeys, e.inherits, e.computed)
	if len(units) < 2 {
		return 0, nil
	}
	maxConns, backends, err := connectionHeadroom(ctx, conn)
	if err != nil {
		return 0, nil
	}
	workers := chooseWorkers(e.parallel, len(units), runtime.NumCPU(), maxConns, backends)
	if workers < 2 {
		return 0, nil
	}
	return workers, units
}

// parallelRun is the state the workers share. Every field is guarded by mu.
type parallelRun struct {
	cancel context.CancelFunc

	mu     sync.Mutex
	err    error
	rows   int64
	tables int
}

// fail records a worker's error and stops the other workers. Only the first
// error is kept. A worker that stopped because a sibling cancelled the run
// reports an interruption, which is dropped here because an error was already
// recorded before the cancel.
func (r *parallelRun) fail(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return
	}
	r.err = err
	r.cancel()
}

func (r *parallelRun) add(rows int64, tables int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.rows += rows
	r.tables += tables
}

func (r *parallelRun) totals() (int64, int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.rows, r.tables, r.err
}

// unitQueue hands units to workers, largest first.
type unitQueue struct {
	mu    sync.Mutex
	order []int
	next  int
}

func (q *unitQueue) take() (int, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.next >= len(q.order) {
		return 0, false
	}
	i := q.order[q.next]
	q.next++
	return i, true
}

// pending returns the first unit no worker has taken.
func (q *unitQueue) pending() (int, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.next >= len(q.order) {
		return 0, false
	}
	return q.order[q.next], true
}

// applyParallel rewrites the units on workers connections at once.
func (e *Executor) applyParallel(
	ctx context.Context, conn *pgx.Conn, plan Plan, units [][]TablePlan, workers int,
	res Result, started time.Time,
) (Result, error) {
	unitOf := map[string]int{}
	for i, u := range units {
		for _, tp := range u {
			unitOf[tp.Table.String()] = i
		}
	}
	groupsOf := make([][]deferredGroup, len(units))
	for _, g := range e.deferredGroups(plan) {
		i := unitOf[g.tables[0].Table.String()]
		for _, tp := range g.tables {
			if unitOf[tp.Table.String()] != i {
				res.Duration = e.clock.Since(started)
				return res, errors.New("masking: a deferred group would be split between workers, which is a bug in the unit rule")
			}
		}
		groupsOf[i] = append(groupsOf[i], g)
	}

	// Largest first, so the long units start while the short ones fill the gaps.
	weight := make([]int64, len(units))
	order := make([]int, len(units))
	for i, u := range units {
		order[i] = i
		for _, tp := range u {
			weight[i] += tp.Rows()
		}
	}
	sort.SliceStable(order, func(a, b int) bool { return weight[order[a]] > weight[order[b]] })
	queue := &unitQueue{order: order}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	run := &parallelRun{cancel: cancel}

	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			e.parallelWorker(runCtx, run, queue, groupsOf, units)
		}()
	}
	wg.Wait()

	rows, tables, err := run.totals()
	res.Rows, res.Tables = rows, tables
	if err == nil {
		// Every worker stopped without an error, so the context ended while units
		// were still waiting. Say so the way a serial run does.
		if i, ok := queue.pending(); ok {
			cause := ctx.Err()
			if cause == nil {
				cause = context.Canceled
			}
			err = &InterruptedError{Table: units[i][0].Table.String(), Rows: rows, cause: cause}
		}
	}
	res.Duration = e.clock.Since(started)
	if err != nil {
		return res, err
	}
	if err := e.maskUnreached(ctx, conn, plan, &res); err != nil {
		res.Duration = e.clock.Since(started)
		return res, err
	}
	if err := e.checkForeignKeys(ctx, conn, plan); err != nil {
		return res, err
	}
	if err := e.everyRowSeen(ctx, conn, plan); err != nil {
		return res, err
	}
	// On the main connection, once every worker has finished: a view can read
	// tables from several units.
	if err := e.clearLeftovers(ctx, conn, plan, &res); err != nil {
		return res, err
	}
	return res, nil
}

// parallelWorker takes units until none are left or the run stops. It opens its
// own connection and closes it when it returns.
func (e *Executor) parallelWorker(
	ctx context.Context, run *parallelRun, queue *unitQueue, groupsOf [][]deferredGroup, units [][]TablePlan,
) {
	conn, err := e.connect(ctx)
	if err != nil {
		// A connection the run's own end cut short was not refused by anybody.
		// Recorded, it was the first error and so the one reported: a control C
		// while a worker was still connecting read as a database that would not
		// answer. What did end the run is recorded by whoever saw it, or by the
		// units still waiting.
		if ctx.Err() != nil {
			return
		}
		run.fail(fmt.Errorf("masking: opening a connection for a parallel worker (%s)", sqlState(err)))
		return
	}
	defer func() { _ = conn.Close(context.Background()) }()

	for ctx.Err() == nil {
		i, ok := queue.take()
		if !ok {
			return
		}
		if err := e.runUnit(ctx, conn, groupsOf[i], units[i], run); err != nil {
			run.fail(err)
			return
		}
	}
}

// runUnit writes one unit on conn, in the serial order.
func (e *Executor) runUnit(
	ctx context.Context, conn *pgx.Conn, groups []deferredGroup, unit []TablePlan, run *parallelRun,
) error {
	for _, g := range groups {
		rows, err := e.maskGroup(ctx, conn, g)
		if err != nil {
			r, _, _ := run.totals()
			return interruption(ctx, err, g.tables[0].Table.String(), r, false)
		}
		run.add(rows, len(g.tables))
	}
	for _, tp := range unit {
		if e.deferredTables[tp.Table.String()] {
			continue
		}
		rows, _, err := e.maskTable(ctx, conn, tp)
		// Counted before the check, as the serial run does: a table that failed
		// part way has written the chunks it committed.
		run.add(rows, 0)
		if err != nil {
			r, _, _ := run.totals()
			return interruption(ctx, err, tp.Table.String(), r, false)
		}
		run.add(0, 1)
	}
	return nil
}

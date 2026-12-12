package local

import (
	"context"
	"errors"
	"sync"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// schedItem is one service as the scheduler sees it. It carries no docker
// types, so the ordering rules can be tested without a daemon.
type schedItem struct {
	Name         string
	DependsOn    []string
	HasMigration bool
}

// schedFuncs are the two steps the scheduler runs for an item, by index.
type schedFuncs struct {
	// Migrate runs the item's schema migration. It is only called for items
	// with HasMigration.
	Migrate func(ctx context.Context, i int) error
	// Launch starts the item and returns once it is ready.
	Launch func(ctx context.Context, i int) error
}

// runScheduled starts the items at the same time wherever the rules allow, and
// returns when every goroutine it started has returned.
//
//   - An item launches only after every item it depends on has launched and
//     become ready.
//   - Migrations run one at a time, in index order. An item starts only after
//     the migrations of every earlier item have finished, so the schema moves in
//     the order the serial start moved it, and no service runs against a schema
//     an earlier one has yet to migrate.
//   - An item's own migration runs before its launch.
//   - An item without a migration may launch while an earlier item is still
//     waiting to become ready. That is the point of starting in parallel.
//   - The first failure cancels the shared context. Anything still waiting
//     stops at once, and nothing is left running after this returns.
//   - The error returned is the one from the lowest-index item that failed for
//     its own reason. An error that only echoes the cancellation is not
//     reported, and the dependents of a failed item never run.
//
// items must be in dependency order, which startOrder produces: every
// dependency has a lower index than the item that needs it. The result reports,
// for each index, whether its launch was attempted.
func runScheduled(ctx context.Context, items []schedItem, fns schedFuncs) ([]bool, error) {
	n := len(items)
	index := make(map[string]int, n)
	for i, it := range items {
		index[it.Name] = i
	}
	deps := make([][]int, n)
	for i, it := range items {
		for _, name := range it.DependsOn {
			j, ok := index[name]
			if !ok {
				// startOrder refuses this before anything starts. It is checked
				// again here so that a caller building items by hand cannot
				// leave the scheduler waiting on a dependency that never comes.
				return nil, aferrors.Coded(aferrors.AFRUN042, "service", it.Name, "missing", name)
			}
			if j >= i {
				// Also refused by startOrder. A dependency that does not come
				// earlier is a cycle, or a list that was never sorted, and
				// either way the item would wait on something that waits on it.
				return nil, aferrors.Coded(aferrors.AFRUN041, "cycle", it.Name+" -> "+name)
			}
			deps[i] = append(deps[i], j)
		}
	}

	run, cancel := context.WithCancel(ctx)
	defer cancel()

	// ready[i] is closed when item i is ready. schema[i] is closed once the
	// migrations of items 0 through i have all finished, which an item with no
	// migration reaches as soon as the item before it has.
	ready := make([]chan struct{}, n)
	schema := make([]chan struct{}, n)
	for i := range items {
		ready[i] = make(chan struct{})
		schema[i] = make(chan struct{})
	}

	// Each goroutine writes only its own index, and every read happens after
	// wg.Wait, so none of these slices needs a lock.
	attempted := make([]bool, n)
	errs := make([]error, n)
	own := make([]bool, n)

	fail := func(i int, err error) {
		// Decided before the cancel, so that an error which is only the echo of
		// an earlier failure is not mistaken for a failure of its own.
		echo := (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) && run.Err() != nil
		errs[i], own[i] = err, !echo
		cancel()
	}

	// waitDeps blocks until every dependency of item i is ready.
	waitDeps := func(i int) bool {
		for _, j := range deps[i] {
			if !waitFor(run, ready[j]) {
				return false
			}
		}
		return true
	}

	var wg sync.WaitGroup
	for i := range items {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if !items[i].HasMigration {
				// Nothing to migrate here, so this item passes the schema
				// signal on as soon as the one before it has. Holding it until
				// its own dependencies were ready would hold back every item
				// after it for no reason the schema rule asks for.
				if i > 0 && !waitFor(run, schema[i-1]) {
					fail(i, run.Err())
					return
				}
				close(schema[i])
			} else {
				// A migration is a start, so the dependencies come first.
				if !waitDeps(i) {
					fail(i, run.Err())
					return
				}
				if i > 0 && !waitFor(run, schema[i-1]) {
					fail(i, run.Err())
					return
				}
				if err := fns.Migrate(run, i); err != nil {
					fail(i, err)
					return
				}
				close(schema[i])
			}
			if !waitDeps(i) {
				fail(i, run.Err())
				return
			}
			// Checked again so that a run cancelled while this item was
			// migrating does not go on to create containers it no longer needs.
			if run.Err() != nil {
				fail(i, run.Err())
				return
			}
			attempted[i] = true
			if err := fns.Launch(run, i); err != nil {
				fail(i, err)
				return
			}
			close(ready[i])
		}(i)
	}
	wg.Wait()

	var echoErr error
	for i := range items {
		if errs[i] == nil {
			continue
		}
		if own[i] {
			return attempted, errs[i]
		}
		if echoErr == nil {
			echoErr = errs[i]
		}
	}
	if echoErr == nil {
		return attempted, nil
	}
	// Nothing failed for its own reason, so the cancellation came from the
	// caller, and that is the answer the caller should see.
	if err := ctx.Err(); err != nil {
		return attempted, err
	}
	return attempted, echoErr
}

// waitFor blocks until ch is closed, and reports false if ctx ends first.
//
// Checked after the select as well. Both can be ready at once, and the select
// picks either, so without the check an item could start after the run had
// already been cancelled.
func waitFor(ctx context.Context, ch <-chan struct{}) bool {
	select {
	case <-ch:
	case <-ctx.Done():
		return false
	}
	return ctx.Err() == nil
}

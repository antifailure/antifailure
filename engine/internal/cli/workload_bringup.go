package cli

import (
	"context"
	"fmt"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/workload"
)

// environmentOf is the part of the orchestrator that finding and starting needs.
type environmentOf interface {
	Find(ctx context.Context, onlyDatabase bool) (env.Found, error)
	UpIfNone(ctx context.Context, onlyDatabase bool) (found env.Found, mine bool, err error)
}

// bringUpIfNone is what a run does before its work: use the environment of this
// branch when there is one, and start one when there is none.
//
// The machine is often new, so there may be nothing to find. On a cluster or a
// machine that is kept, there may be one that somebody is using. The answer is the
// one of workload.Options.BringUp: only what this run made may be removed by it.
func bringUpIfNone(e *Env, o environmentOf, onlyDatabase bool) func(context.Context) (bool, string, error) {
	return func(ctx context.Context) (bool, string, error) {
		found, err := o.Find(ctx, onlyDatabase)
		if err != nil {
			return false, "", err
		}
		if found.There {
			return false, "", unusable(found)
		}
		e.Out.Section("No environment is up for this branch, so starting one")
		found, mine, err := o.UpIfNone(ctx, onlyDatabase)
		if err != nil {
			return mine, found.Left, err
		}
		return mine, found.Left, unusable(found)
	}
}

func unusable(f env.Found) error {
	if f.Stopped == "" {
		return nil
	}
	return fmt.Errorf("the one of this branch is there and not ready: %s. "+
		"It may still be starting, so try again in a few minutes. This run left it as it is. "+
		"If it stays like this, run af up to start it again", f.Stopped)
}

// cleanWorkloadResult takes the secrets out of what a start, the work or a removal
// said. A failing service can print one, and the result goes to a file and to the
// console.
func cleanWorkloadResult(res *workload.Result, clean func(string) string) {
	res.Detail = clean(res.Detail)
	cleanTeardown(res.Teardown, clean)
}

func cleanTeardown(td *workload.TeardownResult, clean func(string) string) {
	if td == nil {
		return
	}
	td.Error = clean(td.Error)
	for i := range td.Pending {
		td.Pending[i].Reason = clean(td.Pending[i].Reason)
	}
}

package cli

import (
	"context"
	"fmt"
	"slices"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// hostCheckCPUs is how many processors nothing else is using a run needs before
// checks marked beside run while the environments are up. A test suite
// takes every processor it can get for minutes, and up to three environments
// are being driven and timed at the same moment.
const hostCheckCPUs = 24

// checksRunner is the orchestrator, as an interface so that the orderings below
// have tests that need no daemon.
type checksRunner interface {
	RunChecks(ctx context.Context, only []string) ([]check.Result, error)
}

// earlyChecks are the checks marked beside that name no service, begun while the
// environment is being driven. A nil one is a run that makes every check at the end.
type earlyChecks struct {
	cancel  context.CancelFunc
	done    chan struct{}
	results []check.Result
	err     error
}

// checkNames splits the manifest's checks into those that may begin early and the
// rest, each in the order written. Only a check marked beside may: any other could
// need what the workflows or a check before it left behind. One in an image waits
// too: when either group ends, the network its packages came over is removed, and
// the other group could be using it.
func checkNames(m *schema.Manifest) (early, late []string) {
	for _, c := range m.Checks {
		if c.Beside && c.Service == "" && c.Image == "" {
			early = append(early, c.Name)
		} else {
			late = append(late, c.Name)
		}
	}
	return early, late
}

// startHostChecks begins the checks that may run early, and returns nil when
// there are none.
func startHostChecks(
	ctx context.Context, o checksRunner, m *schema.Manifest, record func(func() error) error,
) *earlyChecks {
	names, _ := checkNames(m)
	if len(names) == 0 {
		return nil
	}
	ctx, cancel := context.WithCancel(ctx)
	c := &earlyChecks{cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(c.done)
		defer func() {
			// In a goroutine a panic would end the process with the environments
			// still up.
			if v := recover(); v != nil {
				c.err = fmt.Errorf("the checks panicked: %v", v)
			}
		}()
		_ = record(func() error {
			c.results, c.err = o.RunChecks(ctx, names)
			return c.err
		})
	}()
	return c
}

// stop ends checks nobody will read and returns once their processes are gone.
// After finished ones it does nothing.
func (c *earlyChecks) stop() {
	if c != nil {
		c.cancel()
		<-c.done
	}
}

// collect makes the checks that could not begin early, waits for the ones already
// begun, and returns one result for every check in the order the manifest lists
// them. A check with no result was not run, and that is a blocked row: a note
// alone would let the run pass without it. only is what the run was asked for, and
// nothing begins early unless that is every check.
func (c *earlyChecks) collect(ctx context.Context, o checksRunner, m *schema.Manifest, only []string) ([]check.Result, error) {
	if c == nil {
		return o.RunChecks(ctx, only)
	}
	early, late := checkNames(m)
	var results []check.Result
	var err error
	if len(late) > 0 {
		results, err = o.RunChecks(ctx, late)
	}
	<-c.done
	byName := map[string]check.Result{}
	for _, r := range append(results, c.results...) {
		byName[r.Name] = r
	}
	all := make([]check.Result, 0, len(m.Checks))
	for _, s := range m.Checks {
		r, ok := byName[s.Name]
		if !ok {
			why := err
			if slices.Contains(early, s.Name) {
				why = c.err
			}
			r = check.Result{
				Name: s.Name, Verdict: check.VerdictBlocked, Command: s.Command, Service: s.Service,
				Detail: fmt.Sprintf("was not run: %v", why),
			}
		}
		all = append(all, r)
	}
	return all, nil
}

package cli

import (
	"context"
	"fmt"
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/security"
)

// The base twin, started while the candidate is being driven.
//
// THE COST THIS REMOVES. A change to code is compared with the commit it is
// based on, which means a second environment, brought up and driven through
// every exploration and workflow. It ran last, after everything else had
// finished, and it was the longest phase of the whole check: 207 of 482
// seconds on the run that was measured. Neither environment reads anything of
// the other's. They have their own containers, network, database branch, inbox
// and egress log, so the second one was waiting for nothing.
//
// Nothing is compared differently. The same twin is built from the same options
// and read by the same family. Only when it starts has changed.

// overlapCPUs is how many processors both environments need before they run
// together. One environment and the browsers driving it fill the four that a
// GitHub hosted runner has, so with fewer than twice that the overlap would
// make pages slow and report the machine's slowness as the change's.
const overlapCPUs = 8

// canOverlapBaseline says whether the base twin may run beside the candidate.
//
// Never when load runs beside the agents: that load's latency is held to a
// threshold, and it would be measured against a second environment's work.
func canOverlapBaseline(cpus int, concurrentLoad bool) bool {
	return cpus >= overlapCPUs && !concurrentLoad
}

// availableCPUs is how many processors nothing else is using.
//
// GOMAXPROCS honours a container's own limit, which NumCPU does not. It says
// nothing about the neighbours: on a machine that runs twelve jobs at once,
// each of them is told about all of its processors. With two pull requests on it, three environments
// for one of them left the others' tests short, and four that watch the clock
// failed. So what the machine is already doing comes off first.
func availableCPUs() int {
	limit := runtime.GOMAXPROCS(0)
	if limit < runtime.NumCPU() {
		// A limit of its own, so the machine's load is not this run's to count.
		return limit
	}
	raw, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return limit
	}
	return freeCPUs(limit, string(raw))
}

// freeCPUs takes the load of the last minute off. A line it cannot read is no
// reason to run slower than before, so it takes nothing off.
func freeCPUs(cpus int, loadavg string) int {
	first, _, _ := strings.Cut(loadavg, " ")
	load, err := strconv.ParseFloat(first, 64)
	if err != nil || load < 0 {
		return cpus
	}
	return max(0, cpus-int(math.Ceil(load)))
}

// earlyBaseline is the change reader the security collector is given, with the
// base twin already on its way. The zero reader and every method on a nil
// *earlyBaseline are safe, so a run that never starts one needs no branch.
type earlyBaseline struct {
	changeReader
	cancel context.CancelFunc
	done   chan struct{}
	twin   *env.BaselineTwin
	err    error
}

// startBaseline begins the base twin when a family this change selects reads
// one, and returns nil when none does. A change that cannot be read returns nil
// as well: the collector reads it again and says why, in the one place that is
// said.
func startBaseline(
	ctx context.Context, o changeReader, reg *security.Registry, change env.ChangeOptions,
	opts env.BaselineTwinOptions, record func(func() error) error,
) *earlyBaseline {
	if reg == nil || len(reg.Families()) == 0 {
		return nil
	}
	profile, err := o.Change(ctx, change)
	if err != nil || !security.SelectionsWantBaseline(security.Select(reg, profile)) {
		return nil
	}
	return beginBaseline(ctx, o, opts, record)
}

// beginBaseline begins the base twin.
func beginBaseline(
	ctx context.Context, o changeReader, opts env.BaselineTwinOptions, record func(func() error) error,
) *earlyBaseline {
	ctx, cancel := context.WithCancel(ctx)
	b := &earlyBaseline{changeReader: o, cancel: cancel, done: make(chan struct{})}
	go func() {
		defer close(b.done)
		defer func() {
			// In a goroutine a panic ends the process before either environment
			// is torn down. As an error it becomes the collector's note that the
			// base could not be measured.
			if v := recover(); v != nil {
				b.twin, b.err = nil, fmt.Errorf("the app copy of the old version crashed: %v", v)
			}
		}()
		_ = record(func() error {
			b.twin, b.err = o.BaselineTwin(ctx, opts)
			return b.err
		})
	}()
	return b
}

// BaselineTwin answers the collector with the twin that was started, waiting
// for it if it is not finished.
func (b *earlyBaseline) BaselineTwin(
	context.Context, env.BaselineTwinOptions,
) (*env.BaselineTwin, error) {
	b.wait()
	return b.twin, b.err
}

// wait returns when the base twin is finished and torn down.
func (b *earlyBaseline) wait() {
	if b != nil {
		<-b.done
	}
}

// refused is every host no rule mentions that the target branch asked for too. It
// waits for the base twin.
func (b *earlyBaseline) refused() []string {
	b.wait()
	if b == nil || b.twin == nil {
		return nil
	}
	return b.twin.RefusedBefore
}

// stop ends a base twin nobody is going to read and returns once it is torn
// down. After a finished one it does nothing.
func (b *earlyBaseline) stop() {
	if b != nil {
		b.cancel()
		<-b.done
	}
}

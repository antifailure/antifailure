package env

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// Found is what a run finds of its branch's environment before it touches it.
type Found struct {
	// There says that what the run needs exists, so nothing has to be started.
	There bool
	// Stopped says what is not ready when the services exist and nothing can run on
	// them: not one is running, or the one that a run opens does not answer.
	Stopped string
	// Left says that a part of the environment exists that is not enough to run
	// on, such as a hosted database whose services went away with their machine.
	// Whoever starts the rest did not make that part, and must not remove it. It
	// is the name of that part.
	Left string
}

// Find looks for the environment of this branch and changes nothing. A run that
// only needs the database asks for that alone.
//
// An environment past its lifetime counts for as long as it stands: ending it is
// the work of af env reap.
func (o *Orchestrator) Find(ctx context.Context, onlyDatabase bool) (Found, error) {
	if o.opts.Manifest.ChecksOnly() {
		return Found{There: true}, nil
	}
	onlyDatabase = onlyDatabase || len(o.opts.Manifest.Services) == 0
	if onlyDatabase {
		if there, err := o.databaseThere(ctx); err != nil || there != "" {
			return Found{There: there != ""}, err
		}
	}
	for until := time.Now().Add(startWait); ; {
		status, err := o.Status(ctx)
		if err != nil {
			return Found{}, err
		}
		if onlyDatabase {
			if len(status.Services) == 0 {
				return Found{}, nil
			}
			return Found{Left: "a part without its database (" + states(status.Services) + ")"}, nil
		}
		if len(status.Services) == 0 {
			left, err := o.databaseThere(ctx)
			return Found{Left: left}, err
		}
		if !CopyIsUp(status) {
			return Found{There: true, Stopped: states(status.Services)}, nil
		}
		why := o.notYet(ctx, status.Services)
		if err := ctx.Err(); err != nil {
			return Found{}, err
		}
		if why == "" {
			return Found{There: true}, nil
		}
		if !time.Now().Before(until) {
			return Found{There: true, Stopped: why}, nil
		}
		select {
		case <-ctx.Done():
		case <-time.After(startWait / 60):
		}
	}
}

// startWait is how long a run waits for a service that somebody else is starting.
var startWait = 30 * time.Second

// notYet says what is missing of the service that a run opens, or nothing.
//
// The services of one environment start one after another, so another one can be up
// before this one exists. An optional one can be left out for good, but the one that
// a run opens is never optional.
//
// Docker calls a container running before its program listens, and a run that starts
// then blames the application. So a service on this machine is asked what af up asks.
// Any answer counts, and so does a slow one. A cluster is not asked: it knows when a
// service is ready.
func (o *Orchestrator) notYet(ctx context.Context, running []provider.RunningService) string {
	name, at := openedService(o.opts.Manifest, running)
	want := cmp.Or(name, o.opts.Manifest.OpenedService())
	if at == "" {
		if want == "" || slices.ContainsFunc(running, func(r provider.RunningService) bool { return r.Name == want }) {
			return ""
		}
		return want + " is not started yet"
	}
	port, here := strings.CutPrefix(at, "http://127.0.0.1:")
	number, err := strconv.Atoi(port)
	if !here || err != nil {
		return ""
	}
	health := ""
	for _, s := range o.opts.Manifest.Services {
		if s.Name == want {
			health = s.HealthPath
		}
	}
	err = local.Ask(ctx, health, number)
	if hungUp(err) {
		return want + " does not answer"
	}
	return ""
}

// hungUp reports whether nothing listens, or what listens ended the connection.
// Windows has its own numbers for a reset and a refusal, and the names in package
// syscall do not match them.
func hungUp(err error) bool {
	const windowsReset, windowsRefused = syscall.Errno(10054), syscall.Errno(10061)
	for _, one := range []error{io.EOF, syscall.ECONNRESET, syscall.ECONNREFUSED, windowsReset, windowsRefused} {
		if errors.Is(err, one) {
			return true
		}
	}
	return false
}

// errFound ends an Up because somebody else was faster.
var errFound = errors.New("this branch has an environment")

// UpIfNone is Up for a run that starts an environment only when there is none. It
// looks again under the lock, because the answer from before the lock is old.
//
// mine says that everything there is was made by this call, also when it failed
// half way, and then the run removes it. It is false when the start was refused.
func (o *Orchestrator) UpIfNone(ctx context.Context, onlyDatabase bool) (found Found, mine bool, err error) {
	result, err := o.up(ctx, false, func() error {
		var err error
		if found, err = o.Find(ctx, onlyDatabase); err == nil && found.There {
			err = errFound
		}
		return err
	})
	if errors.Is(err, errFound) {
		return found, false, nil
	}
	return found, result != nil && result.Made && found.Left == "", err
}

// madeSince reports whether this environment got something new since the lock was
// taken. A record gets a new time when what it names is there. One that an earlier
// run left open keeps its old time until then, so it does not count for a start that
// was stopped in between. For the database, session.began knows that.
func (o *Orchestrator) madeSince(ctx context.Context, s *session, locked time.Time) bool {
	// A run that was stopped has things to remove as well.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	records, err := s.journal.Pending(ctx, o.envID)
	if err != nil {
		o.progress(fmt.Sprintf("what this run made could not be read, so it will not be removed: %v", err))
	}
	return slices.ContainsFunc(records, func(r journal.Record) bool {
		return r.UpdatedAt.UnixMilli() >= locked.UnixMilli()
	})
}

// databaseThere names what the provider holds of this environment, or nothing.
// It asks the provider and not the journal, which knows only this machine.
func (o *Orchestrator) databaseThere(ctx context.Context) (string, error) {
	if o.opts.Manifest.Database == nil {
		return "", nil
	}
	s, err := o.openReading(ctx)
	if err != nil {
		return "", err
	}
	defer s.close()
	inventory, err := s.dbProv.Inventory(ctx)
	if err != nil {
		return "", err
	}
	for _, r := range inventory {
		if r.EnvID == o.envID {
			return "the database " + cmp.Or(r.Labels["name"], r.ID, r.EnvID), nil
		}
	}
	return "", nil
}

func states(services []provider.RunningService) string {
	var out []string
	for _, s := range services {
		out = append(out, s.Name+" is "+s.State)
	}
	return strings.Join(out, ", ")
}

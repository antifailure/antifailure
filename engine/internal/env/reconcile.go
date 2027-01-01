package env

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// Reconciliation: the half of the journal that had never run.
//
// engine/internal/journal opens with "the rule the whole product rests on:
// everything that is created has a recorded, compensating deletion", and the
// recording half was real. The compensating half was not. Journal.Replay had no
// caller anywhere in the engine, journal.NewRegistry had none either, so there
// was no deleter registry for Replay to consult even in principle, and
// Journal.Commit was never called so no record had ever left the intent state.
// Records went in and nothing ever read them or removed them.
//
// It was invisible because `af down` works, and it works by sweeping the Docker
// daemon for the environment's labels. That is a real teardown and it covers
// the common case completely. What a label sweep cannot cover is exactly the
// set the journal exists for: a resource created in the instant before a crash,
// a resource at a provider that is not the local daemon, and every kind in the
// journal's own list that no sweep looks for. It also meant the journal table
// grew forever on every machine, because nothing ever marked a record
// compensated.
//
// The replay runs at the END of teardown and nowhere else. Running it at the
// start of `af up` would be worse than not running it at all: an environment
// that is up has live journal records by design, and replaying them would
// delete the environment somebody had just asked for. The records are a
// description of what exists, not of what is owed, until teardown says
// otherwise.

// reconcile compensates whatever the label sweep did not.
//
// It is additive to the sweep rather than a replacement for it. The sweep is
// faster and finds resources the journal never heard of, which is the case
// after a crash between the intent and the commit; the replay finds resources
// the sweep cannot see. Running both and merging what each leaves behind is the
// only combination where neither gap is silent.
//
// When dockerDown is true, the Docker client path is skipped entirely (the
// cliErr branch in deleters is used), and the runtime's own container/network/volume
// Skipped records are dropped from the pending list because the single runtime
// pending sentence already covers them. When dockerDown is false, each Docker
// deleter call is bounded by 30s so a daemon that dies halfway through cannot
// hang the replay. The journal records stay live (not compensated) so the next
// af down finishes them.
func (o *Orchestrator) reconcile(ctx context.Context, s *session, envID string, td *Teardown, dockerDown bool, finish string) {
	var cli *client.Client
	var cliErr error
	if !dockerDown {
		cli, cliErr = dockerutil.Client()
		if cliErr == nil {
			defer func() { _ = cli.Close() }()
		}
	} else {
		// When dockerDown is true, we don't even try to open the Docker client.
		// This matches the cliErr branch in deleters.
		cliErr = fmt.Errorf("docker daemon is down")
	}
	registry, err := o.deleters(s, cli, cliErr)
	if err != nil {
		// Reported as pending rather than swallowed. Being unable to build the
		// registry means nothing can be compensated, and reporting a clean
		// teardown in that state is the lie this whole file exists to stop.
		td.Pending = append(td.Pending, provider.PendingResource{
			Kind: "journal", ID: envID,
			Reason: fmt.Sprintf("the journal could not be replayed: %v", err),
		})
		return
	}

	result, err := s.journal.Replay(ctx, envID, registry)
	if err != nil && !errors.Is(err, context.Canceled) {
		td.Pending = append(td.Pending, provider.PendingResource{
			Kind: "journal", ID: envID, Reason: err.Error(),
		})
	}
	td.Removed += result.Compensated
	if result.Compensated > 0 {
		o.progress(fmt.Sprintf(
			"the journal compensated %d resources the sweep did not find", result.Compensated))
	}

	runtimeName := s.runtime.Name()

	// Failures and skips are reported one by one rather than as a count,
	// because "three resources are still recorded" tells an operator nothing
	// they can act on and "the network shop-main-a1b2 is still recorded"
	// tells them where to look.
	for _, e := range result.Errors {
		var held *HeldDatabaseError
		if errors.As(e, &held) {
			// Named once, also when destroyDatabase had another reason for it.
			if !slices.ContainsFunc(td.Pending, func(p provider.PendingResource) bool {
				return p.Sessions && strings.HasPrefix(p.Reason, held.Advice())
			}) {
				td.Pending = append(td.Pending, provider.PendingResource{
					Kind: "database", ID: held.Name, Reason: held.Error(), Sessions: true,
				})
			}
			continue
		}
		var not notProvenError
		if errors.As(e, &not) {
			// The app copy's own database was named by destroyDatabase just now.
			if !slices.ContainsFunc(td.Pending, func(p provider.PendingResource) bool { return p.Reason == not.Error() }) {
				td.Pending = append(td.Pending, provider.PendingResource{
					Kind: "database", ID: envID, Reason: not.Error(), Unproven: true,
				})
			}
			continue
		}
		var kept *leftDatabase
		if errors.As(e, &kept) {
			if !slices.ContainsFunc(td.Pending, func(p provider.PendingResource) bool { return p.Reason == kept.Error() }) {
				td.Pending = append(td.Pending, provider.PendingResource{Kind: "database", ID: kept.Name, Reason: kept.Error()})
			}
			continue
		}
		td.Pending = append(td.Pending, provider.PendingResource{
			Kind: "journal", ID: envID, Reason: e.Error(),
		})
	}
	for _, rec := range result.Skipped {
		// When dockerDown is true, drop the runtime's own container/network/volume
		// Skipped records because the single runtime pending sentence covers them.
		if dockerDown && rec.Provider == runtimeName &&
			(rec.Kind == journal.KindContainer || rec.Kind == journal.KindNetwork || rec.Kind == journal.KindVolume) {
			// Keep the record live (not compensated) so the next af down finishes it.
			continue
		}
		// Named already, with the reason, by datastoreTeardown.
		if slices.ContainsFunc(s.stores, func(h *datastoreHandle) bool { return h.kept && h.recordedBy(envID)(rec) }) {
			continue
		}
		td.Pending = append(td.Pending, provider.PendingResource{
			Kind: string(rec.Kind), ID: rec.IdemKey,
			Reason: fmt.Sprintf(
				"this build has no way to delete a %s at %s, so it was left rather than forgotten",
				rec.Kind, rec.Provider),
		})
	}
}

// deleters builds the compensating action for every kind this engine creates.
//
// The registry is built per teardown rather than kept as package state, because
// one of the deleters closes over the database provider this environment
// selected, and that is a per-run decision.
func (o *Orchestrator) deleters(s *session, cli *client.Client, cliErr error) (*journal.Registry, error) {
	reg := journal.NewRegistry()
	if cliErr != nil {
		// A daemon that is not there is not a reason to compensate nothing at
		// all: the database branch may be at a provider that has no daemon in
		// it. So the Docker deleters are left unregistered, which makes their
		// records Skipped and therefore reported, rather than silently treated
		// as compensated.
		return o.datastoreDeleters(o.databaseDeleters(reg, s), s), nil
	}

	// The local runtime records a resource by the NAME it is about to create
	// it under, before creating it, and Docker addresses containers, networks
	// and volumes by name as readily as by identifier. So the idempotency key
	// is the handle, and a record written in the instant before a crash, whose
	// resource may or may not exist, is compensated by the same call as one
	// that was fully created. That is what makes the intent state useful
	// rather than merely honest.
	//
	// A NAME IS NOT EVIDENCE OF OWNERSHIP, which is why all three deleters go
	// through dockerutil rather than through the Docker client. A record says
	// what this engine meant to create; what the name resolves to on the
	// daemon today is a separate question, and on a machine where somebody has
	// their own container called the same thing the two answers differ. Every
	// one of these checks the environment label and refuses with ErrNotOurs
	// when it names another environment or none, so the worst a replay can do to a resource it does not own is
	// report it. `af down`'s label sweep has always had this property because
	// a filter can only match what it labelled; the replay reaches resources by
	// name and so has to assert it, and for two of these three it did not.
	handle := func(rec journal.Record) string {
		if rec.ExternalID != "" {
			return rec.ExternalID
		}
		return rec.IdemKey
	}

	owner := o.Owner()
	// Bound each Docker deleter call to 30s so a daemon that dies mid-replay cannot hang it.
	makeDockerDeleter := func(fn func(context.Context, *client.Client, string, string, *dockerutil.Owner) error) journal.DeleterFunc {
		return journal.DeleterFunc(func(ctx context.Context, rec journal.Record) error {
			boundedCtx, cancel := dockerutil.CleanupContextWithin(ctx, 30*time.Second)
			defer cancel()
			return fn(boundedCtx, cli, handle(rec), rec.Env, owner)
		})
	}

	reg.Register("local", journal.KindContainer, makeDockerDeleter(dockerutil.RemoveContainerOf))
	reg.Register("local", journal.KindNetwork, makeDockerDeleter(dockerutil.RemoveNetworkOf))
	reg.Register("local", journal.KindVolume, makeDockerDeleter(dockerutil.RemoveVolumeOf))

	return o.datastoreDeleters(o.databaseDeleters(reg, s), s), nil
}

// databaseDeleters registers the branch compensation.
//
// Destroying a branch twice must succeed, which every provider is required to
// do and which the conformance suite checks, so this is safe to run after the
// ordinary teardown has already destroyed it.
func (o *Orchestrator) databaseDeleters(reg *journal.Registry, s *session) *journal.Registry {
	if s.dbProv == nil {
		return reg
	}
	destroy := journal.DeleterFunc(func(ctx context.Context, rec journal.Record) error {
		envID := rec.Env
		if rec.Kind == journal.KindDatabaseCopy {
			envID = rec.IdemKey
		}
		err := o.guardedDestroy(ctx, s, envID, rec.ExternalID, func(c context.Context) error {
			return s.dbProv.Destroy(c, provider.Branch{EnvID: envID, ProviderRef: rec.ExternalID, CreatedAt: rec.CreatedAt})
		})
		var left *provider.LeftAloneError
		switch {
		case !errors.As(err, &left):
		case rec.Found():
			err = nil // it was never this checkout's, and destroyDatabase named it just now
		default:
			err = mayBeOurs(left.Names) // the record stays open until the database is gone
		}
		return o.stillHeld(ctx, s, envID, err)
	})
	reg.Register(s.dbProv.Name(), journal.KindDatabaseCopy, destroy)
	reg.Register(s.dbProv.Name(), journal.KindDatabaseBranch, destroy)
	reg.Register(s.dbProv.Name(), journal.Kind("database"), destroy)
	// Records written before the provider name was recorded correctly all say
	// "docker", whichever provider actually made them. Registering the legacy
	// name against the selected provider is the only thing that can compensate
	// them, and being wrong costs one destroy call for a branch that is not
	// there, which succeeds.
	reg.Register("docker", journal.Kind("database"), destroy)
	reg.Register("docker", journal.KindDatabaseBranch, destroy)
	return reg
}

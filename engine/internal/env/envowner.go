package env

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/moby/moby/client"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/fault"
	"github.com/antifailure/antifailure/engine/internal/lock"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// ownerChecker is a runtime or database provider that writes the owner on what
// it makes, and can say whether an environment is this checkout's.
type ownerChecker interface {
	CheckOwner(ctx context.Context, envID string) error
}

// Owner is this checkout, as it is written on an environment's resources.
//
// The hash is the one the owner registry holds for a checkout. A CI job is the
// exception: there the owner is the repository. A database owner is one run of a
// job, because two runs must not reset each other's data. An environment is
// started by one run, used by the next and removed by a third, so with a run as
// its owner nobody could remove it.
//
// Where the configuration folder cannot be used, the machine is named by its id
// or its host name. The folder still tells two checkouts on it apart.
func (o *Orchestrator) Owner() *dockerutil.Owner {
	owner := &dockerutil.Owner{Here: o.isRoot}
	checkout, _ := filepath.Abs(o.opts.Root)
	registry, machine, err := registryAndMachine()
	if err != nil {
		host, _ := hostnameFunc()
		machine, _ = fallbackMachine(readMachineIDFile, host)
	} else {
		owner.Folder = func(hash string) string { return checkoutOf(registry, hash) }
	}
	owner.Hash = ownerHashFor(checkout, machine)
	if repository := ciRepository(o.getenv); repository != "" {
		owner.Hash = digest12("cirepo|" + repository)
	}
	return owner
}

// A pre-upgrade copy keeps its ID until it is removed. Local state is only
// a hint to look: even a copied journal must not grant access. Require a
// positive owner match on every resource, without take-over privileges.
func (opts Options) ownsLegacyCopy(id string) bool {
	if opts.Root == "" {
		return false
	}
	if _, err := os.Stat(filepath.Join(opts.Root, StateDir, state.FileName)); err != nil {
		return false
	}
	cli, err := dockerutil.Client()
	if err != nil {
		return false
	}
	defer func() { _ = cli.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	filter := dockerutil.EnvFilter(id)
	containers, err := cli.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: filter})
	if err != nil {
		return false
	}
	networks, err := cli.NetworkList(ctx, client.NetworkListOptions{Filters: filter})
	if err != nil {
		return false
	}
	volumes, err := cli.VolumeList(ctx, client.VolumeListOptions{Filters: filter})
	if err != nil || len(containers.Items)+len(networks.Items)+len(volumes.Items) == 0 {
		return false
	}
	owner := (&Orchestrator{opts: opts}).Owner()
	ours := func(labels map[string]string) bool {
		return labels[dockerutil.LabelEnv] == id && dockerutil.IsOurs(labels) && owner.Check(ctx, labels, id) == nil
	}
	for _, c := range containers.Items {
		if !ours(c.Labels) {
			return false
		}
	}
	for _, n := range networks.Items {
		if !ours(n.Labels) {
			return false
		}
	}
	for _, v := range volumes.Items {
		if !ours(v.Labels) {
			return false
		}
	}
	return true
}

// ciRepository names the repository of a hosted CI job, and is empty elsewhere.
func ciRepository(getenv func(string) string) string {
	if _, inCI := ciIdentity(getenv); !inCI {
		return ""
	}
	if getenv("GITHUB_ACTIONS") == "true" {
		return getenv("GITHUB_SERVER_URL") + "/" + getenv("GITHUB_REPOSITORY")
	}
	return getenv("CI_SERVER_URL") + "/" + getenv("CI_PROJECT_PATH")
}

// isRoot reports whether a folder is this checkout.
func (o *Orchestrator) isRoot(folder string) bool {
	there, err := os.Stat(folder)
	if err != nil {
		return false
	}
	here, err := os.Stat(o.opts.Root)
	return err == nil && os.SameFile(here, there)
}

// checkoutOf is the folder the registry has for an owner, while that folder
// still holds af's state. A checkout that was moved or deleted answers "".
func checkoutOf(registry, hash string) string {
	entries, err := readOwnerRegistry(registry)
	if err != nil {
		return ""
	}
	folder := entries[hash].CheckoutPath
	if folder == "" {
		return ""
	}
	if _, err := os.Stat(filepath.Join(folder, StateDir)); err != nil {
		return ""
	}
	return folder
}

// recordEnvOwner writes where this checkout is, so that another one that finds
// its resources can name it.
func (o *Orchestrator) recordEnvOwner(ctx context.Context) error {
	registry, _, err := registryAndMachine()
	if err != nil {
		return nil
	}
	checkout, err := filepath.Abs(o.opts.Root)
	if err != nil {
		return err
	}
	hash := o.Owner().Hash
	if checkoutOf(registry, hash) == checkout {
		return nil
	}
	return recordOwner(ctx, registry, hash, ownerRegistryEntry{
		CheckoutPath: checkout, LockPath: filepath.Join(checkout, StateDir, o.envID+".lock"),
	})
}

// whose asks whose environment this is. There are three answers: this checkout's
// or nobody's (both nil), another checkout's (refusal), and no answer (unsure).
// A runtime that says it holds nothing has answered. One that failed has not.
func (o *Orchestrator) whose(ctx context.Context, s *session, envID string) (refusal, unsure error) {
	for _, holder := range []any{s.runtime, s.dbProv} {
		checker, ok := holder.(ownerChecker)
		if !ok {
			continue
		}
		err := checker.CheckOwner(ctx, envID)
		if refusal := asRefusal(err); refusal != nil {
			return refusal, nil
		}
		if err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// asRefusal is an error that names another owner, and nil for any other error.
func asRefusal(err error) error {
	var coded *aferrors.Error
	if errors.As(err, &coded) && slices.Contains(
		[]aferrors.Code{aferrors.AFRUN045, aferrors.AFRUN057, aferrors.AFRUN058}, coded.Code()) {
		return coded
	}
	return nil
}

// auditNotStarted records an af up that made nothing, because the environment is
// another checkout's or because nobody could say whose it is. It has its own
// action: a receiver counts by it, and this is neither a creation nor a policy
// that refused one.
func (o *Orchestrator) auditNotStarted(ctx context.Context, err error) {
	detail := o.auditDetail()
	detail["outcome"] = "not started"
	detail["code"] = string(codeOf(err))
	o.audit(ctx, extension.AuditEntry{
		Action: "environment.not_started", TargetType: "environment", TargetID: o.envID, Detail: detail,
	})
}

// unsureReason says why something was left where nobody could say whose it is.
func unsureReason(unsure error, finish string) string {
	why, _, _ := strings.Cut(unsure.Error(), "\n")
	return "Antifailure could not find out whether this checkout made it (" + why +
		"), so it was left alone. Start it or make it reachable, then run: " + finish
}

// leftAlone is the teardown of an environment that another checkout made.
func leftAlone(envID string, refusal error) *Teardown {
	return &Teardown{EnvID: envID, Pending: []provider.PendingResource{{
		Kind: "environment", ID: envID, Reason: reasonOf(refusal),
	}}}
}

// reasonOf is an error as the reason that something was left.
func reasonOf(err error) string {
	var coded *aferrors.Error
	if errors.As(err, &coded) {
		return coded.Message() + " " + coded.NextStep()
	}
	return err.Error()
}

// heldElsewhere says who works on an environment of another checkout. That
// checkout has the lock in its own folder, where a sweep from here does not look.
func (o *Orchestrator) heldElsewhere(ctx context.Context, s *session, envID string) (Deferred, bool, error) {
	inventory, err := s.runtime.Inventory(ctx)
	if err != nil {
		return Deferred{}, false, fmt.Errorf("look for the owner of %s: %w", envID, err)
	}
	owner := o.Owner()
	for _, r := range inventory {
		hash := r.Labels["owner"]
		if r.EnvID != envID || hash == "" || hash == owner.Hash || owner.Folder == nil {
			continue
		}
		folder := owner.Folder(hash)
		if folder == "" || o.isRoot(folder) {
			continue
		}
		holder, held, err := lock.Holder(filepath.Join(folder, StateDir, envID+".lock"))
		if err != nil {
			return Deferred{}, false, err
		}
		if held && lock.Alive(holder) {
			return Deferred{EnvID: envID, Holder: holder.Command, PID: holder.PID}, true, nil
		}
	}
	return Deferred{}, false, nil
}

// injector is what makes faults in this environment.
func (o *Orchestrator) injector(cli fault.Docker) (*fault.Injector, error) {
	inj, err := fault.New(cli, o.envID)
	if err != nil {
		return nil, err
	}
	inj.Owner = o.Owner()
	return inj, nil
}

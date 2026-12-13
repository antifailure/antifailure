package env

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/lock"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// branchIdentity returns what this checkout records about itself: its owner
// record, its checkout path, the lock that marks its environment as in use, the
// owner registry path and the instant the decision is made at.
//
// A hosted CI job is identified by its own repository, ref and workflow, so a
// rerun on a new runner takes over what a cancelled run left behind. Anywhere else
// the identity is this checkout on this machine. When the per user config
// directory cannot be used, the machine is named by its hostname instead and the
// registry path is empty: the provider's own owner comparison still arbitrates,
// and a branch owned by another checkout on this machine has no registry entry
// and is refused.
func (o *Orchestrator) branchIdentity() (self provider.OwnerRecord, checkout, lockPath, regPath string, now time.Time, err error) {
	checkout, _ = filepath.Abs(o.opts.Root)
	now = o.opts.Clock.Now().UTC()
	expires := now.Add(o.ownerTTL())
	lockPath = filepath.Join(o.opts.Root, StateDir, o.envID+".lock")

	regPath, mid, idErr := registryAndMachine()
	if idErr != nil {
		regPath = ""
		host, herr := os.Hostname()
		if herr != nil || host == "" {
			host = "unknown"
		}
		mid = "nohome|" + host
		o.progress(fmt.Sprintf("The owner registry is not available here (%s), so database ownership is checked without it.", idErr))
	}

	self = provider.OwnerRecord{
		PID:     os.Getpid(),
		Created: now,
		Expires: expires,
	}
	if ownerHash, hostHash, ok := ciIdentity(o.getenv); ok {
		self.OwnerHash, self.HostHash = ownerHash, hostHash
	} else {
		self.OwnerHash = ownerHashFor(checkout, mid)
		self.HostHash = hostHashFor(mid)
	}
	return self, checkout, lockPath, regPath, now, nil
}

// registryAndMachine returns the owner registry path and this machine's id. Both
// live under the per user config directory, which can be unusable (HOME unset, or
// a read-only or non-directory config path).
func registryAndMachine() (regPath, mid string, err error) {
	regPath, err = ownerRegistryPath()
	if err != nil {
		return "", "", fmt.Errorf("owner registry: %w", err)
	}
	mid, err = machineID(regPath)
	if err != nil {
		return "", "", fmt.Errorf("owner identity: %w", err)
	}
	return regPath, mid, nil
}

// ownerTTL is how long this checkout's owner record stays valid: the manifest's
// runtime TTL, or defaultOwnerTTL when the manifest has none. A record with no
// expiry would make a foreign host refuse the branch forever.
func (o *Orchestrator) ownerTTL() time.Duration {
	if t := o.ttl(); t > 0 {
		return t
	}
	return defaultOwnerTTL
}

// decideForExisting applies the owner policy to a branch that already exists
// under branchEnvID. It reads the owner registry, derives each checkout's lock
// for THIS environment, and asks decideExistingBranch. Every doubt is a refusal.
func (o *Orchestrator) decideForExisting(
	ctx context.Context, s *session, ex provider.ExistingBranch, self provider.OwnerRecord,
	regPath, branchEnvID string, now time.Time,
) ownerDecision {
	// A registry that cannot be read leaves the map empty, and the policy then
	// refuses (fail closed).
	// With no registry path (the config directory is unusable) the map stays empty.
	reg := map[string]ownerRegistryEntry{}
	if regPath != "" {
		if loaded, rerr := readOwnerRegistry(regPath); rerr == nil {
			reg = loaded
		}
	}
	// One checkout can hold several environments (one per git branch), and the
	// registry keeps one entry per checkout, so the lock to look at is derived
	// for THIS environment from the checkout's path, never read from the entry.
	for k, e := range reg {
		e.LockPath = ""
		if e.CheckoutPath != "" {
			e.LockPath = filepath.Join(e.CheckoutPath, StateDir, o.envID+".lock")
		}
		reg[k] = e
	}

	return decideExistingBranch(ctx, ownerPolicyInput{
		Existing: ex,
		Self:     self,
		Now:      now,
		Registry: reg,
		LockAlive: func(p string) bool {
			if p == "" {
				return true
			}
			h, held, err := lock.Holder(p)
			if err != nil {
				return true
			}
			if !held {
				return false
			}
			return lock.Alive(h)
		},
		EnvironmentHasResources: func(c context.Context) bool {
			if s.runtime == nil {
				return true
			}
			inv, err := s.runtime.Inventory(c)
			if err != nil {
				return true
			}
			for _, r := range inv {
				if r.EnvID == branchEnvID {
					return true
				}
			}
			return false
		},
		JournalHasCommittedBranch: branchEnvID == o.envID && s.journal != nil &&
			s.journal.HasCommitted(ctx, o.envID, s.dbProv.Name(), journal.KindDatabaseBranch, o.envID),
		TTLExpiry: func(c time.Time) time.Time { return c.Add(o.ownerTTL()) },
	})
}

// guardedBranch creates the database branch for branchEnvID, or decides what to do
// with a branch that already exists under that identifier. Providers that cannot
// report an owner keep the old behavior: the branch is simply created.
//
// It returns kept=true when an existing branch was kept untouched and Branch was
// not called. before, when non-nil, runs immediately before any call that would
// create or reset a branch, so the caller can journal its intent there.
func (o *Orchestrator) guardedBranch(
	ctx context.Context, s *session, version, branchEnvID string, mayKeep bool, before func(context.Context) error,
) (provider.Branch, bool, error) {
	insp, ok := s.dbProv.(provider.BranchInspector)
	if !ok {
		if before != nil {
			if err := before(ctx); err != nil {
				return provider.Branch{}, false, err
			}
		}
		b, err := s.dbProv.Branch(ctx, version, branchEnvID)
		return b, false, err
	}

	self, checkout, lockPath, regPath, now, err := o.branchIdentity()
	if err != nil {
		return provider.Branch{}, false, err
	}

	// Without a registry there is nothing to serialize against or to record in, and
	// the provider's own owner comparison is the arbiter.
	if regPath != "" {
		release, err := lockBranchDecision(ctx, regPath, branchEnvID)
		if err != nil {
			return provider.Branch{}, false, err
		}
		defer release()

		// An owner that is not recorded could never be found by another checkout, so
		// refuse to create the branch when the record cannot be written.
		if err := recordOwner(ctx, regPath, self.OwnerHash, ownerRegistryEntry{CheckoutPath: checkout, LockPath: lockPath}); err != nil {
			return provider.Branch{}, false, err
		}
	}

	ex, found, err := insp.Existing(ctx, branchEnvID)
	if err != nil {
		return provider.Branch{}, false, err
	}

	if !found {
		if before != nil {
			if err := before(ctx); err != nil {
				return provider.Branch{}, false, err
			}
		}
		b, err := s.dbProv.Branch(provider.WithOwner(ctx, self), version, branchEnvID)
		return b, false, err
	}

	// A checkout that already owns a running environment keeps its database, so
	// af up on a running environment does not reset it under the running services.
	if mayKeep && !o.opts.FreshDatabase && ex.HasOwner && ex.Owner.OwnerHash == self.OwnerHash && o.environmentIsUp(ctx, s) {
		o.progress("Kept the existing database (the environment is already up). For a clean one run af up --fresh, or af down first.")
		o.renewOwner(ctx, s, branchEnvID, o.opts.Clock.Now().UTC().Add(o.ownerTTL()))
		return ex.Branch, true, nil
	}

	dec := o.decideForExisting(ctx, s, ex, self, regPath, branchEnvID, now)
	if dec.Err != nil {
		return provider.Branch{}, false, dec.Err
	}

	line := dec.Line
	if line == "" {
		line = "A leftover database for this environment was found and reset."
	}
	o.progress(line)

	if before != nil {
		if err := before(ctx); err != nil {
			return provider.Branch{}, false, err
		}
	}
	// The provider resets the branch only while it still belongs to the owner the
	// decision was made against: "" for an unowned legacy branch, which is what
	// ex.Owner.OwnerHash holds for one. A branch that changed owner after the
	// read is refused there, and nothing is reset.
	expecting := provider.WithExpectedOwner(provider.WithOwner(ctx, self), ex.Owner.OwnerHash)
	b, err := s.dbProv.Branch(expecting, version, branchEnvID)
	return b, false, err
}

// renewOwner refreshes the expiry the owner record of this checkout's branch
// carries, when the provider keeps such a record (provider.OwnerRenewer). The
// record is what another machine reads to decide when a branch may be reset, so
// it follows each keep and each lease extension. A failure is reported and does
// not stop the caller: a record left stale costs a later reset, never data.
func (o *Orchestrator) renewOwner(ctx context.Context, s *session, branchEnvID string, expires time.Time) {
	renewer, ok := s.dbProv.(provider.OwnerRenewer)
	if !ok {
		return
	}
	self, _, _, _, _, err := o.branchIdentity()
	if err != nil {
		o.progress("Could not refresh the database owner record: " + o.opts.Redactor.String(err.Error()))
		return
	}
	self.Expires = expires
	if err := renewer.Renew(ctx, branchEnvID, self); err != nil {
		o.progress("Could not refresh the database owner record: " + o.opts.Redactor.String(err.Error()))
	}
}

// guardedDestroy runs destroy, which removes the database branch branchEnvID,
// only when this checkout may remove it. The same owner policy that guards a
// create guards a teardown: a checkout never deletes another checkout's live
// branch by reference or by name. A refusal deletes nothing and is returned as
// is. A branch that is absent is handed to destroy, which treats it as gone.
//
// ref is the provider reference the caller means to delete. When it is set and
// the branch now named for the environment has a different reference, the
// caller is working from a stale record, and nothing is deleted. The reference
// is checked before the owner, so a record that names some other branch never
// reaches the owner comparison.
func (o *Orchestrator) guardedDestroy(
	ctx context.Context, s *session, branchEnvID, ref string, destroy func(context.Context) error,
) error {
	insp, ok := s.dbProv.(provider.BranchInspector)
	if !ok {
		return destroy(ctx)
	}

	self, _, _, regPath, now, err := o.branchIdentity()
	if err != nil {
		return err
	}

	if regPath != "" {
		release, err := lockBranchDecision(ctx, regPath, branchEnvID)
		if err != nil {
			return err
		}
		defer release()
	}

	ex, found, err := insp.Existing(ctx, branchEnvID)
	if err != nil {
		return err
	}
	if !found {
		return destroy(ctx)
	}
	if ref != "" && ex.Branch.ProviderRef != "" && ex.Branch.ProviderRef != ref {
		return fmt.Errorf("the database branch recorded for %s (%s) is not the one now named for it (%s); nothing was deleted",
			branchEnvID, ref, ex.Branch.ProviderRef)
	}
	if ex.HasOwner && ex.Owner.OwnerHash == self.OwnerHash {
		return destroy(ctx)
	}

	dec := o.decideForExisting(ctx, s, ex, self, regPath, branchEnvID, now)
	if dec.Err != nil {
		return dec.Err
	}
	if dec.Reset {
		return destroy(ctx)
	}
	// Fail closed: a decision that neither resets nor refuses deletes nothing.
	return aferrors.Coded(aferrors.AFDB051, "checkout", "unknown", "expiry", "unknown")
}

// environmentIsUp reports whether every service in the manifest is running and
// ready under this environment, and whether this environment's database was
// journalled as created. Any error reads as not up.
func (o *Orchestrator) environmentIsUp(ctx context.Context, s *session) bool {
	if s.runtime == nil || o.opts.Manifest == nil || len(o.opts.Manifest.Services) == 0 {
		return false
	}
	if s.journal == nil || !s.journal.HasCommitted(ctx, o.envID, s.dbProv.Name(), journal.KindDatabaseBranch, o.envID) {
		return false
	}
	env, err := s.runtime.Status(ctx, o.envID)
	if err != nil {
		return false
	}
	ready := make(map[string]bool, len(env.Services))
	for _, svc := range env.Services {
		if svc.Ready {
			ready[svc.Name] = true
		}
	}
	for _, svc := range o.opts.Manifest.Services {
		if !ready[svc.Name] {
			return false
		}
	}
	return true
}

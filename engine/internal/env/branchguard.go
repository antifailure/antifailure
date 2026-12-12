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
func (o *Orchestrator) branchIdentity() (self provider.OwnerRecord, checkout, lockPath, regPath string, now time.Time, err error) {
	checkout, _ = filepath.Abs(o.opts.Root)
	now = o.opts.Clock.Now().UTC()
	var expires time.Time
	if t := o.ttl(); t > 0 {
		expires = now.Add(t)
	}
	lockPath = filepath.Join(o.opts.Root, StateDir, o.envID+".lock")

	regPath, err = ownerRegistryPath()
	if err != nil {
		return provider.OwnerRecord{}, "", "", "", time.Time{}, fmt.Errorf("owner registry: %w", err)
	}

	mid, err := machineID(regPath)
	if err != nil {
		return provider.OwnerRecord{}, "", "", "", time.Time{}, fmt.Errorf("owner identity: %w", err)
	}
	self = provider.OwnerRecord{
		OwnerHash: ownerHashFor(checkout, mid),
		HostHash:  hostHashFor(mid),
		PID:       os.Getpid(),
		Created:   now,
		Expires:   expires,
	}
	return self, checkout, lockPath, regPath, now, nil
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
	reg, rerr := readOwnerRegistry(regPath)
	if rerr != nil {
		reg = map[string]ownerRegistryEntry{}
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
		TTLExpiry: func(c time.Time) time.Time { return c.Add(o.ttl()) },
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
	b, err := s.dbProv.Branch(provider.WithOwner(ctx, self), version, branchEnvID)
	return b, false, err
}

// guardedDestroy runs destroy, which removes the database branch branchEnvID,
// only when this checkout may remove it. The same owner policy that guards a
// create guards a teardown: a checkout never deletes another checkout's live
// branch by reference or by name. A refusal deletes nothing and is returned as
// is. A branch that is absent is handed to destroy, which treats it as gone.
func (o *Orchestrator) guardedDestroy(ctx context.Context, s *session, branchEnvID string, destroy func(context.Context) error) error {
	insp, ok := s.dbProv.(provider.BranchInspector)
	if !ok {
		return destroy(ctx)
	}

	self, _, _, regPath, now, err := o.branchIdentity()
	if err != nil {
		return err
	}

	release, err := lockBranchDecision(ctx, regPath, branchEnvID)
	if err != nil {
		return err
	}
	defer release()

	ex, found, err := insp.Existing(ctx, branchEnvID)
	if err != nil {
		return err
	}
	if !found {
		return destroy(ctx)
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

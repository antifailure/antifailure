package env

import (
	"context"
	"errors"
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
// A hosted CI job is identified by its repository, ref and workflow, with the run,
// attempt and job ordering its owner, so a rerun on a new runner takes over what a
// cancelled run left behind, while a job of a live run is never reset. Anywhere else
// the identity is this checkout on this machine. When the per user config
// directory cannot be used, the machine is named by its machine id (or, with none,
// by its hostname alone) and the registry path is empty: the provider's own owner
// comparison still arbitrates, and a branch owned by another checkout on this
// machine has no registry entry and is refused.
//
// unknown is true when that fallback name is not distinctive either: two machines
// may share it, so nothing can be proved about an existing branch. Such a checkout
// gets a new random identity on every call, which matches no branch, so it may
// create a branch that does not exist but never resets or keeps one that does.
func (o *Orchestrator) branchIdentity() (self provider.OwnerRecord, checkout, lockPath, regPath string, now time.Time, unknown bool, err error) {
	checkout, _ = filepath.Abs(o.opts.Root)
	now = o.opts.Clock.Now().UTC()
	expires := now.Add(o.ownerTTL())
	lockPath = filepath.Join(o.opts.Root, StateDir, o.envID+".lock")

	regPath, mid, idErr := registryAndMachine()
	distinctive := true
	if idErr != nil {
		regPath = ""
		host, herr := hostnameFunc()
		if herr != nil || host == "" {
			host = "unknown"
		}
		mid, distinctive = fallbackMachine(readMachineIDFile, host)
	}

	ci, inCI := ciIdentity(o.getenv)
	unknown = idErr != nil && !distinctive && !inCI
	if idErr != nil {
		if unknown {
			o.progress(fmt.Sprintf("The owner registry is not available here (%s) and this machine cannot be told apart from another one, so a database that already exists is not touched.", idErr))
		} else {
			o.progress(fmt.Sprintf("The owner registry is not available here (%s), so database ownership is checked without it.", idErr))
		}
	}

	self = provider.OwnerRecord{
		PID:     os.Getpid(),
		Created: now,
		Expires: expires,
	}
	switch {
	case inCI:
		self.OwnerHash, self.HostHash = ci.OwnerHash, ci.HostHash
		self.Family, self.RunID, self.Attempt, self.Job = ci.Family, ci.RunID, ci.Attempt, ci.Job
	case unknown:
		self.OwnerHash, err = unknownHash()
		if err != nil {
			return provider.OwnerRecord{}, "", "", "", now, false, err
		}
		self.HostHash, err = unknownHash()
		if err != nil {
			return provider.OwnerRecord{}, "", "", "", now, false, err
		}
	default:
		self.OwnerHash = ownerHashFor(checkout, mid)
		self.HostHash = hostHashFor(mid)
	}
	return self, checkout, lockPath, regPath, now, unknown, nil
}

// hostnameFunc reads this machine's hostname. A variable so tests can name a
// machine without changing the real one.
var hostnameFunc = os.Hostname

// noteNoRegistryHint tells the user why a refusal cannot be proved, when the owner
// registry is unavailable. It is printed once per refusal. wait is the instant the
// branch's owner expires, or "later" when that is not recorded.
func (o *Orchestrator) noteNoRegistryHint(regPath string, ex provider.ExistingBranch) {
	if regPath != "" {
		return
	}
	wait := "later"
	if ex.HasOwner && !ex.Owner.Expires.IsZero() {
		wait = ex.Owner.Expires.Format(time.RFC3339)
	}
	o.progress("This checkout cannot prove it made that database because its user config directory is not usable. Make HOME or XDG_CONFIG_HOME writable and run again, or wait until " + wait + ".")
}

// unknownExpiry is the expiry an AF-DB-051 refusal names for a branch whose owner
// is recorded, or "unknown" when it is not.
func unknownExpiry(ex provider.ExistingBranch) string {
	if ex.HasOwner && !ex.Owner.Expires.IsZero() {
		return ex.Owner.Expires.Format(time.RFC3339)
	}
	return "unknown"
}

// journalProvesBranch reports whether this checkout's journal records the branch
// with provider reference ref as created and committed by this checkout. Without
// such a record an unknown checkout cannot tell its own branch from another's.
func (o *Orchestrator) journalProvesBranch(ctx context.Context, s *session, ref string) bool {
	if s.journal == nil || ref == "" {
		return false
	}
	recs, err := s.journal.All(ctx, o.envID)
	if err != nil {
		return false
	}
	for _, r := range recs {
		if r.Provider == s.dbProv.Name() && r.Kind == journal.KindDatabaseBranch &&
			r.State == journal.StateCommitted && r.ExternalID == ref {
			return true
		}
	}
	return false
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
	if err := o.notToReplace(ctx, s, branchEnvID); err != nil {
		return provider.Branch{}, false, err
	}
	insp, ok := s.dbProv.(provider.BranchInspector)
	if !ok {
		gone := false
		if mayKeep && o.wantsFresh(s) {
			var err error
			if gone, err = o.removeForFresh(ctx, s); err != nil {
				return provider.Branch{}, false, err
			}
		}
		earlier, err := o.mayHaveMadeBranch(ctx, s, branchEnvID)
		if err != nil {
			return provider.Branch{}, false, oldOneIsGone(gone, &provider.NotAskedError{Err: err})
		}
		if before != nil {
			if err := before(ctx); err != nil {
				return provider.Branch{}, false, oldOneIsGone(gone, err)
			}
		}
		asked := o.opts.Clock.Now()
		b, err := s.dbProv.Branch(ctx, version, branchEnvID)
		_, registered := o.extensions().DatabaseProviderNamed(s.dbProv.Name())
		found := err == nil && wasFound(b, registered, asked)
		if found && mayKeep && o.wantsFresh(s) {
			if err := o.foundInstead(ctx, s); err != nil {
				return provider.Branch{}, false, oldOneIsGone(gone, &provider.NotAskedError{Err: err})
			}
		}
		if noted := o.noteMade(ctx, s, branchEnvID, b, found && !earlier); err == nil {
			err = noted
		}
		return b, false, oldOneIsGone(gone, err)
	}

	if mayKeep && o.wantsFresh(s) {
		if err := o.mayReplace(ctx, s); err != nil {
			return provider.Branch{}, false, err
		}
	}
	self, checkout, lockPath, regPath, now, unknown, err := o.branchIdentity()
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

	// A checkout whose identity cannot be established cannot prove it owns a branch
	// that already exists, so it leaves that branch alone and never calls the provider.
	if unknown {
		o.noteNoRegistryHint(regPath, ex)
		return provider.Branch{}, false, aferrors.Coded(aferrors.AFDB051, "checkout",
			"a checkout whose identity could not be established", "expiry", unknownExpiry(ex))
	}

	if s.keep && mayKeep {
		// Whatever state the services are in. One that the change broke does not start,
		// and the next edit is what mends it.
		if (!ex.HasOwner || ex.Owner.OwnerHash == self.OwnerHash) && s.journal != nil &&
			s.journal.HasCommitted(ctx, o.envID, s.dbProv.Name(), journal.KindDatabaseBranch, o.envID) {
			o.renewOwner(ctx, s, branchEnvID, o.opts.Clock.Now().UTC().Add(o.ownerTTL()))
			return ex.Branch, true, nil
		}
		return provider.Branch{}, false, aferrors.Coded(aferrors.AFDB051, "checkout",
			"another checkout, or an earlier one", "expiry", unknownExpiry(ex))
	}

	// A checkout that already owns a running environment keeps its database, so
	// af up on a running environment does not reset it under the running services.
	if mayKeep && !o.opts.FreshDatabase && ex.HasOwner && ex.Owner.OwnerHash == self.OwnerHash && o.environmentIsUp(ctx, s) {
		o.progress("Kept the existing database (the app copy is already up). For a clean one run af up --fresh, or af down first.")
		o.renewOwner(ctx, s, branchEnvID, o.opts.Clock.Now().UTC().Add(o.ownerTTL()))
		return ex.Branch, true, nil
	}

	dec := o.decideForExisting(ctx, s, ex, self, regPath, branchEnvID, now)
	if dec.Err != nil {
		o.noteNoRegistryHint(regPath, ex)
		if dec.Superseded {
			o.progress("Another job of this workflow run is using this app copy's database. These jobs have to run one at a time for now: set max-parallel: 1 on the matrix, or put them in a concurrency group.")
		}
		return provider.Branch{}, false, dec.Err
	}

	// From here on the branch is reset, and that is a removal of what is in it.
	if err := o.notProduction(ctx, s, ex.Branch); err != nil {
		return provider.Branch{}, false, err
	}
	line := dec.Line
	if line == "" {
		line = "A leftover database for this app copy was found and reset."
	}
	o.progress(line)

	if before != nil {
		if err := before(ctx); err != nil {
			return provider.Branch{}, false, err
		}
	}
	if mayKeep && o.wantsFresh(s) {
		if err := o.stopForFresh(ctx, s); err != nil {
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
	self, _, _, _, _, _, err := o.branchIdentity()
	if err != nil {
		o.progress("Could not refresh the database owner record: " + o.opts.Redactor.String(err.Error()))
		return
	}
	self.Expires = expires
	if err := renewer.Renew(ctx, branchEnvID, self); err != nil {
		o.progress("Could not refresh the database owner record: " + o.opts.Redactor.String(err.Error()))
	}
}

// The lines a teardown prints when it leaves another owner's database alone.
const (
	olderRunLeftAloneLine = "The database of this app copy belongs to an earlier run of this workflow, which may still be using it, so it was left alone."
	notOursLeftAloneLine  = "The database of this app copy was not made by this job, so it was left alone."
)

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
//
// One that may be production itself is not removed, whoever made it: see mayBeProduction.
// That is asked last, right before the removal, on every way that leads to one.
func (o *Orchestrator) guardedDestroy(
	ctx context.Context, s *session, branchEnvID, ref string, destroy func(context.Context) error,
) error {
	destroy = o.unlessProduction(s, branchEnvID, ref, destroy)
	insp, ok := s.dbProv.(provider.BranchInspector)
	if !ok {
		// This provider cannot say whose branch it is. One that checks the owner
		// on each removal needs no more, and for another the log has to say it.
		_, checks := s.dbProv.(ownerChecker)
		_, asks := s.dbProv.(branchOwner)
		if s.unsure != nil && !checks && !asks {
			if mine, err := inOwnLog(ctx, s, branchEnvID, func(rec journal.Record) bool {
				return rec.Kind == journal.KindDatabaseBranch || rec.Kind == journal.Kind("database")
			}); err != nil || !mine {
				return errors.New(unsureReason(s.unsure, removalCommand))
			}
		}
		if !checks && !asks {
			if err := o.madeHere(ctx, s, branchEnvID, ref); err != nil {
				return err
			}
		}
		return destroy(ctx)
	}

	self, _, _, regPath, now, unknown, err := o.branchIdentity()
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

	// An unknown checkout removes a branch only when its own journal records that
	// very branch as made by this checkout.
	if unknown {
		if o.journalProvesBranch(ctx, s, ex.Branch.ProviderRef) {
			return destroy(ctx)
		}
		o.noteNoRegistryHint(regPath, ex)
		return aferrors.Coded(aferrors.AFDB051, "checkout",
			"a checkout whose identity could not be established", "expiry", unknownExpiry(ex))
	}

	dec := o.decideForExisting(ctx, s, ex, self, regPath, branchEnvID, now)
	if dec.Err != nil {
		// A branch another job or run of this workflow now owns is that job's own
		// database. This teardown is a quiet success and deletes nothing.
		if dec.Superseded {
			o.progress("The database of this app copy now belongs to another run or job of this workflow, so it was left alone.")
			return nil
		}
		o.noteNoRegistryHint(regPath, ex)
		return dec.Err
	}
	if dec.Reset {
		// An earlier run's database may still be in use by that run, and this
		// teardown did not take it over, so it is left alone.
		if dec.OlderRun {
			o.progress(olderRunLeftAloneLine)
			return nil
		}
		// In CI, a teardown that names no branch reference deletes only a database
		// its own job owns, or a dead CI record past its expiry. Anything else is
		// another owner's and is left alone.
		if self.Family != "" && ref == "" && !dec.FamilyExpired {
			o.progress(notOursLeftAloneLine)
			return nil
		}
		return destroy(ctx)
	}
	// Fail closed: a decision that neither resets nor refuses deletes nothing.
	o.noteNoRegistryHint(regPath, ex)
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

// A scratch copy is private to one operation. After an interrupted run it
// can still hold an earlier golden. Replace it once under the owner guard
// and verify the replacement before any caller touches its data.
func (o *Orchestrator) scratchBranch(ctx context.Context, s *session, version, id string, before func(context.Context) error) (provider.Branch, error) {
	var rec journal.Record
	temporary := before == nil
	if _, inspects := s.dbProv.(provider.BranchInspector); !inspects {
		if before == nil {
			id = temporaryID(s, id)
		} else if there, err := o.ownDatabase(ctx, s, id); asRefusal(err) != nil {
			// Somebody else's, and it stays. This one gets the record of a temporary copy,
			// because the caller's own is for the name that is taken.
			id, temporary = temporaryID(s, id), true
		} else if err != nil {
			return provider.Branch{}, err
		} else if there {
			// This one keeps its name, because af down looks for it by that.
			if err := o.destroyDatabase(ctx, s, id); err != nil {
				return provider.Branch{}, err
			}
			o.closeBranchRecords(ctx, s, id)
		}
	}
	if temporary && s.journal != nil {
		// So that af down finds it when this process is killed.
		before = func(c context.Context) (err error) {
			rec, err = s.journal.Intent(c, o.envID, s.dbProv.Name(), journal.KindDatabaseCopy, id,
				map[string]string{journal.MadeBy: o.Owner().Hash})
			return err
		}
	}
	for attempt := 0; attempt < 2; attempt++ {
		b, _, err := o.guardedBranch(ctx, s, version, id, false, before)
		if rec.ID != 0 && b.ProviderRef != "" {
			if noted := s.journal.Commit(context.WithoutCancel(ctx), rec.ID, b.ProviderRef); err == nil {
				err = noted
			}
		} else if rec.ID != 0 && err != nil && refusedBeforeMaking(err) {
			_ = s.journal.Compensated(context.WithoutCancel(ctx), rec.ID)
		}
		if err != nil {
			// A reference beside an error is a copy that is unfinished.
			if b.ProviderRef != "" {
				c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
				defer cancel()
				if derr := o.dropCopy(c, s, b); derr != nil {
					// It is still there, so the caller can record what to remove.
					return b, errors.Join(err, derr)
				}
			}
			return provider.Branch{}, err
		}
		if b.From == version {
			return b, nil
		}
		if attempt != 0 || b.EnvID != id || b.ProviderRef == "" {
			break
		}
		if err := o.dropCopy(ctx, s, b); err != nil {
			return provider.Branch{}, err
		}
	}
	return provider.Branch{}, fmt.Errorf("the temporary copy for %s does not come from golden %s", id, version)
}

package env

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/lock"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// A provider answers a second request for the database of an app copy with the one that is
// there, so that a retry never makes two. A run that was asked for a new database, by
// af up --fresh, af ci or af test --ci, therefore has to delete the old one first.
//
// Everything that can refuse is asked before the first thing is removed, for the
// database and all datastores together, so a refused run leaves the app copy as it was.

// serviceStopper is a runtime that can stop the services of an app copy and keep the rest.
type serviceStopper interface {
	StopServices(ctx context.Context, envID string) error
}

// sessionCounter is a provider whose server is shared with other machines, and which can
// say how many connections a database has.
type sessionCounter interface {
	Sessions(ctx context.Context, envID string) (int, error)
}

// stopForFresh stops what still uses the old database. A worker that kept running would
// find the new one under the same address, and write to it before it is set up.
func (o *Orchestrator) stopForFresh(ctx context.Context, s *session) error {
	if stopper, ok := s.runtime.(serviceStopper); ok {
		return stopper.StopServices(ctx, o.envID)
	}
	return nil
}

// wantsFresh says that this run replaces the databases its app copy has.
func (o *Orchestrator) wantsFresh(s *session) bool { return o.opts.FreshDatabase && !s.keep }

// Using notes that a command works on this app copy until the returned function is
// called, so that nobody replaces the database under it. A command that ended without
// calling it is found by its process, which is gone.
func (o *Orchestrator) Using(command string) func() {
	l, err := lock.Acquire(filepath.Join(o.usesDir(), o.envID+"."+rand.Text()), o.opts.Clock, command)
	if err != nil {
		o.progress("could not note that this app copy is in use, so do not run 'af up --fresh' until this has ended: " + err.Error())
		return func() {}
	}
	return func() { _ = l.Release() }
}

// usesDir is beside the owner registry, because two folders of one CI machine have the
// same owner and the same databases.
func (o *Orchestrator) usesDir() string {
	if registry, err := ownerRegistryPath(); err == nil {
		return filepath.Join(filepath.Dir(registry), "uses")
	}
	return filepath.Join(o.opts.Root, StateDir, "uses")
}

// inUse refuses while a command works on this app copy, and names it.
func (o *Orchestrator) inUse() error {
	entries, err := os.ReadDir(o.usesDir())
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), o.envID+".") {
			continue
		}
		// Taking it is the test: one whose process is gone can be taken, and is then removed.
		l, err := lock.Acquire(filepath.Join(o.usesDir(), e.Name()), o.opts.Clock, "af up --fresh")
		if err == nil {
			_ = l.Release()
			continue
		}
		var held *aferrors.Error
		if !lock.IsHeld(err) || !errors.As(err, &held) {
			return err
		}
		said := *held
		said.Entry.Message = fmt.Sprintf("'%s' is using this app copy (process %s, since %s), so its database was not replaced.",
			held.Fields["command"], held.Fields["pid"], held.Fields["since"])
		said.Entry.NextStep = "Wait until it has finished, or stop it. Then try again."
		return &said
	}
	return nil
}

// mayReplace asks everything that can stand in the way of new databases. Nothing is
// removed here.
func (o *Orchestrator) mayReplace(ctx context.Context, s *session) error {
	if err := o.inUse(); err != nil {
		return err
	}
	if _, ok := s.runtime.(serviceStopper); !ok {
		up, err := s.runtime.Status(ctx, o.envID)
		if err != nil {
			return err
		}
		if len(up.Services) > 0 {
			return notReplaced("This app copy is up, and its services would write to the new database before it is ready.", "Run 'af down' first. Then try again.")
		}
	}
	if err := o.openDatastores(ctx, s, false); err != nil {
		return err
	}
	for _, h := range s.stores {
		if _, _, _, _, err := o.datastoreVersion(ctx, h); err != nil {
			return err
		}
		if _, err := o.ownStore(ctx, s, h); err != nil {
			return err
		}
	}
	return nil
}

// ownDatabase reports whether an environment has a database, and refuses one that this
// checkout cannot prove it made. The name is no proof: it is made from the project and
// the git branch, and another checkout can have the same.
func (o *Orchestrator) ownDatabase(ctx context.Context, s *session, envID string) (bool, error) {
	if store, ok := s.dbProv.(branchOwner); ok {
		return store.CheckBranch(ctx, envID)
	}
	held, err := s.dbProv.Inventory(ctx)
	if err != nil {
		return false, err
	}
	checker, _ := s.dbProv.(ownerChecker)
	return o.provenByLog(ctx, s, envID, held, checker, func(rec journal.Record) bool {
		return rec.Kind == journal.KindDatabaseBranch && rec.Provider == s.dbProv.Name()
	})
}

// ownStore is ownDatabase for a datastore of this app copy.
func (o *Orchestrator) ownStore(ctx context.Context, s *session, h *datastoreHandle) (bool, error) {
	if store, ok := h.prov.(branchOwner); ok {
		return store.CheckBranch(ctx, o.envID)
	}
	held, err := h.prov.Inventory(ctx)
	if err == nil {
		held, err = o.notOfAnother(ctx, s, h, o.envID, held)
	}
	if err != nil {
		return false, err
	}
	return o.provenByLog(ctx, s, o.envID, held, nil, h.recordedBy(o.envID))
}

// provenByLog asks the owner checker, or without one this checkout's log. A record alone
// is no proof, because af up writes one for a database that it only found. The log has to
// say that this checkout made this very one.
func (o *Orchestrator) provenByLog(ctx context.Context, s *session, envID string, held []provider.Resource, checker ownerChecker, match func(journal.Record) bool) (bool, error) {
	there := false
	var records []journal.Record
	for _, r := range held {
		if r.EnvID != envID {
			continue
		}
		if checker != nil {
			return true, checker.CheckOwner(ctx, envID)
		}
		if !there {
			var err error
			if records, err = s.journal.Pending(ctx, envID); err != nil {
				return true, err
			}
		}
		there = true
		proven := false
		for _, rec := range records {
			proven = proven || match(rec) && rec.Made(r.ID, r.CreatedAt, o.Owner().Hash)
		}
		if !proven {
			said := aferrors.Coded(aferrors.AFRUN058, "what", "the database "+nameOf(r), "why", notInLog)
			// Taking over does nothing at a provider that has no owners.
			said.Entry.Message = "Antifailure cannot find the checkout that made the database " + nameOf(r) + ": " + notInLog + ". It was left alone."
			said.Entry.NextStep = "If nobody uses it, delete " + nameOf(r) + " where your databases are hosted, then try again. Or work on another git branch."
			return true, said
		}
	}
	return there, nil
}

const notInLog = "the log of this checkout does not say that it was made here"

// openElsewhere refuses a database that something on another machine has open. Two runs of
// one pull request on two machines have the same owner and the same database. What runs
// here is stopped before an own database goes, so its connections do not count. For one
// that nobody can name the owner of they do: there is no telling them from another's.
func (o *Orchestrator) openElsewhere(ctx context.Context, s *session, ours bool) error {
	counter, ok := s.dbProv.(sessionCounter)
	if !ok {
		return nil
	}
	if ours {
		if up, err := s.runtime.Status(ctx, o.envID); err != nil || len(up.Services) > 0 {
			return err
		}
	}
	n, err := counter.Sessions(ctx, o.envID)
	if err != nil || n == 0 {
		return err
	}
	return inUseElsewhere(n, "If this app copy is up here, stop it with 'af down'.")
}

// closeWait is how long a server gets, ten times, to notice that a service has stopped.
var closeWait = 500 * time.Millisecond

// stillOpen refuses when somebody is connected although the services here are stopped.
func (o *Orchestrator) stillOpen(ctx context.Context, s *session) error {
	counter, ok := s.dbProv.(sessionCounter)
	if !ok {
		return nil
	}
	n, err := counter.Sessions(ctx, o.envID)
	for i := 0; i < 10 && err == nil && n > 0; i++ {
		time.Sleep(closeWait)
		n, err = counter.Sessions(ctx, o.envID)
	}
	if err != nil || n == 0 {
		return err
	}
	return inUseElsewhere(n, "The services of this app copy are stopped now, and 'af up' starts them.")
}

func inUseElsewhere(n int, next string) error {
	return notReplaced(fmt.Sprintf("The database of this app copy has open connections (%d), and af cannot tell whose they are.", n),
		"Wait until the other run has ended. "+next+" Then try again.")
}

func notReplaced(why, next string) error {
	said := aferrors.Coded(aferrors.AFDB051, "checkout", "another run", "expiry", "unknown")
	said.Entry.Message, said.Entry.NextStep = why+" The database was not replaced.", next
	said.Entry.Docs = "concepts/journal" // the code is also that of a hosted provider, whose page says nothing about this
	return said
}

// wasFound says that a provider answered a request for a database with one that was
// there. A registered provider need not say so, and there only its age can tell.
func wasFound(b provider.Branch, registered bool, asked time.Time) bool {
	return !b.New && (!registered || !b.CreatedAt.IsZero() && !provider.FromRecord(b.CreatedAt, asked))
}

// foundInstead is for a run that had made sure that there is no database, and then was
// given one. Somebody made it in between.
func (o *Orchestrator) foundInstead(ctx context.Context, s *session) error {
	if _, err := o.ownDatabase(ctx, s, o.envID); err != nil && !o.keepUnproven(err) {
		return err
	}
	if o.opts.goOn == nil {
		return notReplaced(madeMeanwhile, waitForIt)
	}
	if err := o.openElsewhere(ctx, s, false); err != nil {
		return err
	}
	o.wentOnWith("The database")
	return nil
}

const (
	madeMeanwhile = "Another run made a database for this app copy at the same moment."
	waitForIt     = "Wait until the other run has ended. Then try again."
)

// keepUnproven says that a run goes on with the database it found. af ci and af test --ci
// do when nothing says who made it: what a stopped run left behind would make every later
// run fail until somebody deleted it by hand. The report says so. One that names another
// checkout is refused, because a result from it would be about somebody else's data.
func (o *Orchestrator) keepUnproven(err error) bool {
	return o.opts.goOn != nil && (dockerutil.Unmarked(err) || unlogged(err))
}

func unlogged(err error) bool {
	var coded *aferrors.Error
	return aferrors.As(err, &coded) && coded.Fields["why"] == notInLog
}

// NotNew is what a report says when a run that was to have new databases went on with one
// it found, and empty otherwise.
func (o *Orchestrator) NotNew() string {
	if o.opts.goOn == nil {
		return ""
	}
	o.opts.goOn.mu.Lock()
	defer o.opts.goOn.mu.Unlock()
	return o.opts.goOn.said
}

// notNew is what one run went on with, over all the app copies it makes.
type notNew struct {
	mu   sync.Mutex
	said string
}

func (o *Orchestrator) wentOnWith(what string) {
	n := o.opts.goOn
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.said == "" {
		n.said = "This run did not start with a new database. " + what + " of " + o.envID + " was there already, and af could not make sure that nobody else uses it, " +
			"so it was not deleted. It can hold rows and changes from an earlier run."
		o.progress(n.said)
	}
}

// removeForFresh deletes the database this app copy has, and reports whether there was one.
func (o *Orchestrator) removeForFresh(ctx context.Context, s *session) (bool, error) {
	there, err := o.ownDatabase(ctx, s, o.envID)
	unproven := o.keepUnproven(err)
	if err != nil && !unproven {
		return false, err
	}
	if there {
		if !unproven {
			// Before anything is stopped for it.
			if err := o.notProduction(ctx, s, o.branchFor(ctx, s, o.envID)); err != nil {
				return false, err
			}
		}
		if err := o.openElsewhere(ctx, s, !unproven); err != nil {
			return false, err
		}
	}
	if err := o.mayReplace(ctx, s); err != nil || !there {
		return false, err
	}
	if unproven {
		o.wentOnWith("The database")
		return false, nil
	}
	if err := o.stopForFresh(ctx, s); err != nil {
		return false, err
	}
	if err := o.stillOpen(ctx, s); err != nil {
		return false, err
	}
	o.progress("deleting the database this app copy has, to make a new one")
	if err := o.destroyDatabase(ctx, s, o.envID); err != nil {
		return false, err
	}
	o.closeBranchRecords(ctx, s, o.envID)
	return true, nil
}

// removeStoreForFresh is removeForFresh for a datastore. mayReplace has asked already.
func (o *Orchestrator) removeStoreForFresh(ctx context.Context, s *session, h *datastoreHandle) (bool, error) {
	there, err := o.ownStore(ctx, s, h)
	if err != nil || !there {
		return false, err
	}
	if err := o.stopForFresh(ctx, s); err != nil {
		return false, err
	}
	o.progress("deleting the database that the datastore " + h.decl.Name + " has, to make a new one")
	if err := h.prov.Destroy(ctx, o.datastoreBranchFor(ctx, s, h, o.envID)); err != nil {
		return false, err
	}
	records, err := s.journal.Pending(ctx, o.envID)
	for _, rec := range records {
		if err == nil && h.recordedBy(o.envID)(rec) {
			err = s.journal.Compensated(ctx, rec.ID)
		}
	}
	return true, err
}

// noteMade writes into this checkout's log that it made b, for a provider that cannot
// keep the owner itself. For one that was there although nothing here had begun one
// before, it notes the opposite. Two runs that start together both have a record from
// before the database, and only one of them made it.
func (o *Orchestrator) noteMade(ctx context.Context, s *session, envID string, b provider.Branch, found bool) error {
	if !b.New && !found || b.ProviderRef == "" || s.journal == nil {
		return nil
	}
	if found {
		b.ProviderRef = ""
	}
	// The database is there by now, also when the run was cancelled meanwhile.
	ctx = context.WithoutCancel(ctx)
	rec, ok, err := o.openBranchRecord(ctx, s, envID)
	if err != nil || !ok {
		return err
	}
	return s.journal.NoteMade(ctx, rec.ID, b.ProviderRef, b.CreatedAt, o.Owner().Hash)
}

// begun reports whether a record of this checkout stands for r: it says so, or it is one
// of an older af and r appeared right after it. The time alone proves nothing for a record
// of this version, which would say who made it if it knew.
func (o *Orchestrator) begun(rec journal.Record, r provider.Resource) bool {
	return rec.Made(r.ID, r.CreatedAt, o.Owner().Hash) || !rec.Noted() && provider.FromRecord(r.CreatedAt, rec.CreatedAt)
}

// madeHere refuses the removal of a database that this checkout only found, for a
// provider that cannot say who made one. ref is the one the caller means.
func (o *Orchestrator) madeHere(ctx context.Context, s *session, envID, ref string) error {
	held, err := s.dbProv.Inventory(ctx)
	if err != nil {
		return fmt.Errorf("the databases could not be listed, so none was deleted: %w", err)
	}
	var meant, named []provider.Resource
	for _, r := range held {
		if ref != "" && r.ID == ref {
			meant = append(meant, r)
		} else if r.EnvID == envID {
			named = append(named, r)
		}
	}
	if len(meant) == 0 {
		meant = named
	}
	if len(meant) == 0 {
		return nil
	}
	var records []journal.Record
	if j := o.log(s); j != nil {
		if records, err = j.Pending(ctx, ""); err != nil {
			return err
		}
	}
	left := &provider.LeftAloneError{}
	for _, r := range meant {
		if !slices.ContainsFunc(records, func(rec journal.Record) bool {
			if rec.Kind == journal.KindDatabaseCopy {
				// Nobody else has its random name, and a copied log names another owner.
				return rec.IdemKey == envID && rec.Compensation[journal.MadeBy] == o.Owner().Hash
			}
			return (rec.Kind == journal.KindDatabaseBranch || rec.Kind == journal.Kind("database")) &&
				(rec.Env == envID || ref != "" && rec.ExternalID == ref) && o.begun(rec, r)
		}) {
			left.Names = append(left.Names, nameOf(r))
		}
	}
	if len(left.Names) > 0 {
		return left
	}
	return nil
}

// nameOf is what a person finds a database by where it is hosted.
func nameOf(r provider.Resource) string {
	if name := r.Labels["name"]; name != "" {
		return name
	}
	return r.ID
}

// log is this checkout's log, also in a session that only opened its file.
func (o *Orchestrator) log(s *session) *journal.Journal {
	if s.journal == nil && s.db != nil {
		return journal.New(s.db, o.opts.Clock, nil)
	}
	return s.journal
}

// dropCopy deletes a temporary copy, and closes its record when it is gone.
func (o *Orchestrator) dropCopy(ctx context.Context, s *session, b provider.Branch) error {
	err := o.stillHeld(ctx, s, b.EnvID, o.guardedDestroy(ctx, s, b.EnvID, b.ProviderRef,
		func(c context.Context) error { return s.dbProv.Destroy(c, b) }))
	if err != nil || s.journal == nil {
		return err
	}
	records, err := s.journal.Pending(ctx, o.envID)
	for _, rec := range records {
		if err == nil && rec.Kind == journal.KindDatabaseCopy && rec.IdemKey == b.EnvID {
			err = s.journal.Compensated(ctx, rec.ID)
		}
	}
	return err
}

// temporaryID is a name that no other copy has, so a temporary copy never has to delete
// one that was left behind. An own Postgres server removes stale ones under verify/.
func temporaryID(s *session, id string) string {
	if s.dbProv.Name() == "pgurl" {
		return "verify/" + rand.Text()
	}
	return id + "-" + strings.ToLower(rand.Text()[:12])
}

// oldOneIsGone adds to err that the old database is deleted already, when it is.
func oldOneIsGone(deleted bool, err error) error {
	if !deleted || err == nil {
		return err
	}
	const gone = " The old database of this app copy is already deleted, so it has none until 'af up' succeeds."
	var coded *aferrors.Error
	if aferrors.As(err, &coded) {
		said := *coded
		said.Entry.Message += gone
		said.Err = err
		return &said
	}
	return fmt.Errorf("%w.%s", err, gone)
}

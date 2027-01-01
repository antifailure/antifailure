// Package lock provides the exclusive advisory lock that keeps two engine
// processes from operating on one environment at the same time.
//
// The failure it prevents is concrete: two af up invocations on the same
// branch, each journalling its own intents, each creating containers with
// deterministic names that collide, and each tearing down the other's work.
// One lock per branch turns that into a clear message and an exit code.
//
// The lock is a file holding the owner's process identifier, host, command,
// and start time. That metadata is what makes a stale lock recoverable: a
// process that was killed leaves its file behind, and the next invocation has
// to tell "someone else is working" from "a corpse is holding the door". It
// does that by checking whether the recorded process is still alive, which is
// both cheaper and far more reliable than a timeout.
package lock

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/privatefs"
)

// Owner describes who holds a lock.
type Owner struct {
	PID        int       `json:"pid"`
	Host       string    `json:"host"`
	Command    string    `json:"command"`
	AcquiredAt time.Time `json:"acquired_at"`
}

// Lock is a held advisory lock.
type Lock struct {
	path      string
	owner     Owner
	reclaimed bool
}

// Acquire takes the lock at path, creating the parent directory if needed.
//
// If the lock is held by a live process it returns AF-RUN-003 naming that
// process and when it started. If it is held by a process that no longer
// exists, the stale file is reclaimed and Reclaimed reports it so that the
// caller can emit an event rather than reclaim silently.
func Acquire(path string, c clock.Clock, command string) (*Lock, error) {
	l, _, err := acquire(context.Background(), path, c, command, settleWithin)
	return l, err
}

// acquire is Acquire that looks for as long as within at a lock that is being let
// go, or until ctx ends. With the refusal for a lock that somebody has it returns who
// that was at this very look.
func acquire(ctx context.Context, path string, c clock.Clock, command string, within time.Duration) (*Lock, Owner, error) {
	if err := privatefs.MkdirAll(filepath.Dir(path)); err != nil {
		return nil, Owner{}, fmt.Errorf("lock: create %s: %w", filepath.Dir(path), err)
	}
	host, _ := os.Hostname()
	me := Owner{PID: os.Getpid(), Host: host, Command: command}

	reclaimed := false
	reclaims := 0
	var settling *settle
	for {
		// Publishing a complete file under the lock's name is the atomic part.
		// Two processes racing here, on the same machine or on a shared
		// filesystem that honours it, cannot both win.
		me.AcquiredAt = c.Now().UTC()
		err := publish(path, me)
		if err == nil {
			return &Lock{path: path, owner: me, reclaimed: reclaimed}, me, nil
		}
		if !os.IsExist(err) && !transient(err) {
			return nil, Owner{}, fmt.Errorf("lock: acquire %s: %w", path, err)
		}

		holder, readErr := read(path)
		if transient(err) || os.IsNotExist(readErr) || transient(readErr) {
			// The holder let go between this attempt and this look. That is
			// contention resolving rather than a crash, so nothing is reclaimed
			// and nothing has failed: try again. It used to fall into the
			// unreadable branch below, which counted it as a reclaim, and once
			// the attempts ran out the final look found no file and returned
			// "no such file or directory" to a caller that should have queued.
			// On Windows the same moment can also read as a refusal, while the
			// holder's remove is still in progress; see transient.
			if settling == nil {
				settling = settleFor(within)
			}
			if settling.waitOr(ctx) {
				continue
			}
			return nil, Owner{}, fmt.Errorf("lock: acquire %s: the lock was still being let go after %s and %d looks. "+
				"Another af command is using it, or a program such as a virus scanner has the file open. "+
				"Run the command again when that is done. The last look failed with: %w",
				path, settling.waited(), settling.looks, errors.Join(err, readErr))
		}
		if readErr == nil && Alive(holder) {
			return nil, holder, heldBy(holder)
		}
		if reclaims == 2 {
			// Two reclaim attempts both lost the race, which means another
			// process is actively taking the lock. Reporting contention is the
			// correct answer.
			if readErr != nil {
				return nil, Owner{}, fmt.Errorf("lock: acquire %s: %w", path, readErr)
			}
			return nil, holder, heldBy(holder)
		}
		if rmErr := reclaim(path); rmErr != nil {
			if readErr != nil {
				// A truncated or unreadable lock file can only come from a
				// crash, because publish never lets the name exist before its
				// contents do. Refusing forever because of one would need a
				// manual delete that no error message can make obvious, so it
				// is treated as stale.
				return nil, Owner{}, fmt.Errorf("lock: reclaim an unreadable lock at %s: %w", path, rmErr)
			}
			return nil, Owner{}, fmt.Errorf("lock: reclaim the stale lock at %s: %w", path, rmErr)
		}
		reclaimed = true
		reclaims++
	}
}

// reclaim removes the lock at path if nobody holds it, and leaves it where it
// is if somebody does.
//
// Judging a lock stale and removing it are two steps, and the lock could
// change hands between them. Two commands started together on a branch whose
// last run had been killed both read the dead owner. The first removed the
// file and published its own. The second then removed what it still took for
// the dead owner's file, which by then was the first one's, and published
// too: both held the branch, which is the one thing this package is for. An
// expiry sweep and an af up meeting on a killed run's lock is the same race,
// and it ends with the sweep removing a network the other is still placing
// containers on.
//
// So the two steps are taken together. A file beside the lock is locked
// through the operating system for as long as they take, and the lock is read
// again once that is held, so a reclaim that had to wait for another finds
// either no lock or the winner's and removes neither. Nothing else removes a
// lock its owner is not alive to release, which is why what is read under the
// guard is still what is there at the remove.
//
// The guard is not a second lock that can be left behind held: the operating
// system lets go of it when the process holding it dies. The file itself
// stays, empty, because removing it would bring back the same race one level
// down, on the guard.
func reclaim(path string) error {
	release := holdReclaim(path + ".reclaim")
	defer release()

	holder, err := read(path)
	if os.IsNotExist(err) || transient(err) || (err == nil && Alive(holder)) {
		return nil
	}
	atReclaim(reclaimRemoving)
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) && !transient(err) {
		return err
	}
	return nil
}

// holdReclaim takes the guard reclaim works under and returns what lets it go.
//
// It asks rather than waits, inside settleWithin, because Acquire has always
// answered at once and a guard that could be waited on for ever would be a
// way for it to hang: a holder stopped by a debugger, or a network filesystem
// whose lock service is not answering. A guard that cannot be had in that
// time, or at all on a filesystem with no locks, leaves the reclaim to go
// ahead without one, which is what every reclaim did before.
//
// Reclaims inside this process are kept apart by a mutex first, and the
// operating system's lock is taken after it. Not every filesystem gives that
// lock to the open file: Linux serves flock on NFS with a record lock, which
// belongs to the process, so a second reclaim from the same process would get
// it at once. The mutex keeps two goroutines apart wherever the state
// directory is.
func holdReclaim(guard string) func() {
	waiting := newSettle()
	mu := reclaimMutex(guard)
	for !mu.TryLock() {
		atReclaim(reclaimWaiting)
		if !waiting.wait() {
			return func() {}
		}
	}
	f, err := os.OpenFile(guard, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // the path is inside our own state directory
	if err != nil {
		mu.Unlock()
		return func() {}
	}
	for {
		held, err := osGuard(f)
		if held {
			return func() {
				releaseGuard(f)
				_ = f.Close()
				mu.Unlock()
			}
		}
		if err != nil {
			_ = f.Close()
			mu.Unlock()
			return func() {}
		}
		atReclaim(reclaimWaiting)
		if !waiting.wait() {
			_ = f.Close()
			mu.Unlock()
			return func() {}
		}
	}
}

// reclaimMutexes holds one mutex for each guard a reclaim in this process has
// used. There is one guard per branch, so the set stays as small as the number
// of branches this process has worked on.
var reclaimMutexes sync.Map

func reclaimMutex(guard string) *sync.Mutex {
	m, _ := reclaimMutexes.LoadOrStore(guard, new(sync.Mutex))
	return m.(*sync.Mutex)
}

// osGuard is tryGuard, and a test replaces it with a lock that, as a record
// lock does, gives way to every caller in this process.
var osGuard = tryGuard

// reclaimStage is a moment in a reclaim that its test has to be able to see.
type reclaimStage int

const (
	// reclaimWaiting: another reclaim has the guard and this one is waiting
	// for it.
	reclaimWaiting reclaimStage = iota
	// reclaimRemoving: the lock has been judged stale under the guard and is
	// about to be removed.
	reclaimRemoving
)

// atReclaim does nothing. The reclaim race is between one reclaim's last look
// and its remove, and a second reclaim arriving in between; the test replaces
// this to hold the first one there and to learn that the second is waiting,
// so that the overlap is arranged on every run instead of being hoped for.
var atReclaim = func(reclaimStage) {}

// settleWithin is how long Acquire and Release keep looking at a lock that is
// part way through being let go: released between an attempt and a look, or,
// on Windows, a name whose remove has not finished and refuses to be opened.
//
// It is a TIME and not a count, and that is the correction. It was a hundred
// retries a millisecond apart, which is a hundred milliseconds only where a
// millisecond sleep sleeps a millisecond, and a remove that is still pending is
// not another process making progress: it lasts as long as whatever holds the
// file open, an antivirus scan, an indexer, or a reader built before the lock
// was read sharing delete. On a hosted Windows runner the hundred retries were
// spent in 0.20 s against a remove held for 0.2 s, and a waiter that should
// have queued failed instead.
//
// Two seconds because the thing being waited for is a remove of a file of a
// hundred bytes. Even a scan holding it finishes in milliseconds, so two
// seconds is generous by two orders of magnitude, and it is still well inside
// the five seconds AcquireWithin's callers already accept for a live holder,
// so the wait is never the long part of anybody's refusal. A name still
// refusing after that is not a remove in progress, and is reported with what
// the last look saw.
//
// It is the least that AcquireWithin gives, not the most. Many waiters can take
// and release a lock in turn, and a slow machine then meets it between two holders
// at every look: four looks in two seconds on a hosted Windows runner. That is a
// lock somebody else has, so a caller with more time goes on looking.
const settleWithin = 2 * time.Second

// settleAtMost is the most that a caller with more time gives. Some wait for five
// minutes, and a file that something keeps blocked has to be reported before that.
const settleAtMost = 30 * time.Second

// letGoWithin is how long a caller who has this much time left looks at a lock that
// is being let go.
func letGoWithin(left time.Duration) time.Duration {
	return min(max(settleWithin, left), settleAtMost)
}

// settle paces the looks inside settleWithin: a millisecond first, because
// the ordinary case is a remove that finishes in microseconds, doubling to
// fifty, so a long hold costs a few dozen looks rather than thousands.
type settle struct {
	began  time.Time
	within time.Duration
	pause  time.Duration
	looks  int
}

func newSettle() *settle { return settleFor(settleWithin) }

func settleFor(within time.Duration) *settle {
	return &settle{began: time.Now(), within: within, pause: time.Millisecond}
}

// waited is how long it has looked, in a form for a person.
func (s *settle) waited() time.Duration {
	return min(time.Since(s.began), s.within).Round(100 * time.Millisecond)
}

// wait sleeps before the next look and reports whether there is time for one.
func (s *settle) wait() bool { return s.waitOr(context.Background()) }

// waitOr is wait that also ends with ctx.
func (s *settle) waitOr(ctx context.Context) bool {
	s.looks++
	left := s.within - time.Since(s.began)
	if left <= 0 {
		return false
	}
	select {
	case <-ctx.Done():
		return false
	case <-time.After(min(s.pause, left)):
	}
	s.pause = min(2*s.pause, 50*time.Millisecond)
	return true
}

// heldBy is the refusal for a lock a live process holds.
//
// The command is carried as a field even though the catalog sentence does not
// print it, so that a caller rendering the refusal somewhere other than a
// terminal, the MCP server in particular, can name what is holding the branch
// rather than only which process number is.
func heldBy(holder Owner) error {
	return aferrors.Coded(aferrors.AFRUN003,
		"pid", fmt.Sprint(holder.PID),
		"command", holder.Command,
		"host", holder.Host,
		"since", holder.AcquiredAt.Format(time.RFC3339))
}

// HeldHere reports whether err is the refusal for a lock that this very process holds.
// The host counts too: in two containers that share a folder both can be process 1.
func HeldHere(err error) bool {
	var coded *aferrors.Error
	if !IsHeld(err) || !errors.As(err, &coded) {
		return false
	}
	host, _ := os.Hostname()
	return coded.Fields["pid"] == fmt.Sprint(os.Getpid()) && coded.Fields["host"] == host
}

// AcquireWithin is Acquire with a bounded wait for a live holder to finish.
//
// A second MCP server asking a short question while the first is between
// steps of a short operation should queue behind it rather than refuse, so
// this retries a refusal caused by a live holder until wait has elapsed or
// ctx ends. A lock that is being let go counts as one somebody has, for the same
// time and settleAtMost at most. The last refusal is returned unchanged, so the caller still learns who
// holds the lock. A wait of zero or less is exactly Acquire, which is
// what every command line caller wants: a person at a terminal is told at
// once and decides for themselves.
func AcquireWithin(
	ctx context.Context, path string, c clock.Clock, command string, wait time.Duration,
) (*Lock, error) {
	// A wait of zero puts the deadline in the past, which is what makes it
	// exactly Acquire: the first refusal is returned without a pause.
	began := time.Now()
	deadline := began.Add(wait)
	for {
		l, _, err := acquire(ctx, path, c, command, letGoWithin(time.Until(deadline)))
		if err == nil || !IsHeld(err) {
			return l, err
		}
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil, err
		}
		pause := min(pollAfter(time.Since(began)), remaining)
		select {
		case <-ctx.Done():
			return nil, err
		case <-time.After(pause):
		}
	}
}

// ErrStillPassedOn is in the refusal of AcquireInTurn when the lock went from one
// holder to the next for the whole time.
var ErrStillPassedOn = errors.New("other processes kept taking the lock")

// AcquireInTurn is AcquireWithin for short work that many can ask for at once.
//
// The time each is for one holder and not for everybody who is ahead: it starts again
// whenever the lock has changed hands. A lock that the same holder has for that long is
// refused as AcquireWithin refuses it. A queue that goes on without end is refused after
// atMost, with ErrStillPassedOn beside the refusal.
//
// Only what a look sees counts, and every look either takes a lock that nobody has or
// names its holder, so a holder that is refused had the lock at the first look and at
// the last.
func AcquireInTurn(
	ctx context.Context, path string, c clock.Clock, command string, each, atMost time.Duration,
) (*Lock, error) {
	began := c.Now()
	var last Owner
	var since time.Time
	for {
		within := letGoWithin(min(each, atMost-c.Since(began)))
		l, holder, err := acquire(ctx, path, c, command, within)
		if err == nil || !IsHeld(err) {
			return l, err
		}
		now := c.Now()
		if since.IsZero() || !holder.same(last) {
			last, since = holder, now
		}
		waited := now.Sub(began)
		left := each - now.Sub(since)
		if left <= 0 {
			return nil, err
		}
		if waited >= atMost {
			return nil, fmt.Errorf("%w: %w", ErrStillPassedOn, err)
		}
		if c.Sleep(ctx, min(pollAfter(waited), left, atMost-waited)) != nil {
			return nil, err
		}
	}
}

// same reports whether both are one holding of the lock. A process that has let go and
// taken the lock again is not the same.
func (o Owner) same(other Owner) bool {
	return o.PID == other.PID && o.Host == other.Host && o.AcquiredAt.Equal(other.AcquiredAt)
}

// pollAfter is how long AcquireWithin and AcquireInTurn pause before they ask
// again, a tenth of the time they have waited. Short work passes the lock on within milliseconds, and twenty
// writers that each ask four times a second lose most of their time to the pauses.
// Somebody who has waited for long asks four times a second.
func pollAfter(waited time.Duration) time.Duration {
	return max(5*time.Millisecond, min(waited/10, 250*time.Millisecond))
}

// IsHeld reports whether err is the refusal for a lock a live process holds.
func IsHeld(err error) bool {
	return errors.Is(err, aferrors.Coded(aferrors.AFRUN003))
}

// publish makes path name a file that already holds me, or fails with an error
// os.IsExist recognises when path is taken.
//
// The owner is written to a private file of its own first and only then linked
// to the lock's name, because a lock that is visible before it is written is
// two defects. A reader that arrives between the create and the write finds an
// empty file, which Acquire reclaims as a crash: on Unix that removed the lock
// a live process was still writing and handed the same lock to a second one,
// and on Windows the remove was refused, because the writer's handle does not
// share delete, and the waiter failed with an error instead of waiting. The
// replay store's test that retires and imports at once reached the second form
// on the required Windows check. A hard link is created exclusively on every
// platform, so it is the same O_EXCL race as before with the contents already
// in place.
//
// A filesystem that cannot link is the one case that falls back to creating
// the name directly, which is the old behaviour and its old window.
func publish(path string, me Owner) error {
	staging := fmt.Sprintf("%s.%d.%d.new", path, me.PID, stagingSeq.Add(1))
	// The name is this process's own, so anything already there was left by
	// an earlier process that had the same identifier and crashed mid stage.
	_ = os.Remove(staging)
	f, err := privatefs.CreateExclusive(staging)
	if err != nil {
		// Held in a stageError, which does not unwrap: a staging file that
		// cannot be made says nothing about the lock, and unwrapped it would
		// read as "the lock exists" or as a remove in progress to the caller
		// deciding whether to wait.
		return fmt.Errorf("lock: stage %s: %w", staging, stageError{err})
	}
	if err := writeOwner(f, staging, me); err != nil {
		return stageError{err}
	}
	defer func() { _ = os.Remove(staging) }()
	linkErr := os.Link(staging, path)
	if linkErr == nil || os.IsExist(linkErr) {
		return linkErr
	}
	direct, err := privatefs.CreateExclusive(path)
	if err != nil {
		return err
	}
	return writeOwner(direct, path, me)
}

// stageError carries a failure to make the staging file without letting
// errors.Is or os.IsExist see through it.
type stageError struct{ err error }

func (e stageError) Error() string { return e.err.Error() }

// stagingSeq keeps two goroutines of one process from staging under one name.
var stagingSeq atomic.Uint64

func writeOwner(f *os.File, path string, me Owner) error {
	body, err := json.Marshal(me)
	if err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return fmt.Errorf("lock: encode the owner: %w", err)
	}
	if _, err := f.Write(body); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return fmt.Errorf("lock: write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(path)
		return fmt.Errorf("lock: close %s: %w", path, err)
	}
	return nil
}

// Owner returns the metadata written into the lock file.
func (l *Lock) Owner() Owner { return l.owner }

// Path returns the lock file path.
func (l *Lock) Path() string { return l.path }

// Reclaimed reports whether this lock replaced a stale one left by a process
// that is no longer running. The caller emits a warning event when it is true,
// because a reclaimed lock usually means a previous run was killed and its
// resources may need a journal replay.
func (l *Lock) Reclaimed() bool { return l.reclaimed }

// Release removes the lock.
//
// It only removes a file that still records this process as the owner, so a
// slow process whose lock was reclaimed as stale cannot delete the lock a
// newer process now holds.
func (l *Lock) Release() error {
	settling := newSettle()
	for {
		holder, err := read(l.path)
		if err != nil {
			if transient(err) && settling.wait() {
				// Another process is part way through removing or reclaiming
				// it; look again rather than leave a file that may be ours.
				continue
			}
			if transient(err) {
				// It is still there, it can be this one, and then everybody waits for
				// a process that has finished.
				return fmt.Errorf("lock: release %s: %w", l.path, err)
			}
			// Gone, or unreadable, and an unreadable file is not ours to
			// remove either: the next Acquire reclaims it.
			return nil
		}
		if holder.PID != l.owner.PID || !holder.AcquiredAt.Equal(l.owner.AcquiredAt) {
			// Someone else owns it now. Deleting would hand a third process a
			// lock the second one believes it holds.
			return nil
		}
		if err := os.Remove(l.path); err != nil && !os.IsNotExist(err) {
			if transient(err) && settling.wait() {
				continue
			}
			return fmt.Errorf("lock: release %s: %w", l.path, err)
		}
		return nil
	}
}

// Holder reports who holds the lock at path, if anyone.
func Holder(path string) (Owner, bool, error) {
	o, err := read(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Owner{}, false, nil
		}
		return Owner{}, false, err
	}
	return o, true, nil
}

func read(path string) (Owner, error) {
	b, err := readFile(path)
	if err != nil {
		return Owner{}, err
	}
	var o Owner
	if err := json.Unmarshal(b, &o); err != nil {
		return Owner{}, fmt.Errorf("lock: parse %s: %w", path, err)
	}
	if o.PID <= 0 {
		return Owner{}, fmt.Errorf("lock: %s records no process", path)
	}
	return o, nil
}

// Alive reports whether the recorded process is still running.
//
// A lock from another host cannot be checked this way, so it is treated as
// live. Preferring a false "someone is working" over a false "the coast is
// clear" is the right way round: the first costs a wait, the second costs two
// processes fighting over one environment.
//
// Exported because it is the one liveness rule this engine has, and the MCP
// run store needs the same answer to the same question: a run recorded as in
// flight is interrupted only if the process that owns it is gone. A second
// rule written there would be a second answer to whether a process exists.
func Alive(o Owner) bool {
	host, _ := os.Hostname()
	if o.Host != "" && host != "" && o.Host != host {
		return true
	}
	return processExists(o.PID)
}

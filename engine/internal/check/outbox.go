package check

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// ErrWorkerNotStarted distinguishes a refused launch from exit status 127.
var ErrWorkerNotStarted = errors.New("the delivery command did not start")

// Outbox is one synthetic source event in the application copy. The slot
// connects the queued work to its consumer and never enters shared output.
type Outbox struct {
	Slot       uint16
	Pending    int64
	Delivered  int64
	Definition [sha256.Size]byte
	// Local comparison only. Neither recipient key belongs in the timeline.
	Notification *Notification
}

type Notification struct {
	Intended string
	Actual   string
	Order    *int64
	Count    int64
}

const notificationFlag = "--af-follow-notification"

// An outbox follows earlier writes on this copy. It cannot run as an
// independent prefix or move ahead of the check which produced the work.
func FollowsOutbox(args []string) bool {
	return IsJourney(args) && len(args) > 1 && (args[len(args)-2] == "--af-follow-outbox" || args[len(args)-2] == notificationFlag)
}

func (state Outbox) evidence() string {
	slot := sha256.Sum256([]byte(strconv.Itoa(int(state.Slot))))
	return fmt.Sprintf("direct PostgreSQL outbox event=%x pending=%d delivered=%d view=%x", slot, state.Pending, state.Delivered, state.Definition)
}

func (r *Runner) followOutbox(parent context.Context, s Spec) Result {
	start := r.now()
	ctx, cancel := context.WithTimeout(parent, s.Timeout)
	defer cancel()
	res := r.finish(s, outcome{}, start)
	res.DirectOutbox = true
	// Keep the integer report contract. No process status exists until a
	// worker exits, including when the first inspection finds no pending work.
	res.ExitCode = -1
	finish := func(verdict, detail string) Result {
		res.Verdict = verdict
		res.Duration = r.now().Sub(start)
		res.Detail = detail
		if verdict == VerdictFail {
			res.Detail = "first failed path: inspect-worker. " + detail
		}
		res.Timeline = append(res.Timeline, Step{"inspect-worker", detail + " (" + verdict + ")"})
		return res
	}
	read := r.ReadOutbox
	required := len(s.Args) >= 2 && s.Args[len(s.Args)-2] == notificationFlag
	if required {
		read = r.ReadNotification
	}
	if s.Service == "" || read == nil || s.ExpectExit != 0 {
		return finish(VerdictBlocked, "outbox delivery requires a service and the local PostgreSQL copy")
	}
	if _, err := inputFiles(r.Root, s.Inputs); err != nil {
		return finish(VerdictBlocked, err.Error())
	}
	var first Outbox
	var previous int64
	for step := 0; ; step++ {
		state, err := read(ctx)
		if err != nil || state.Slot == 0 || state.Pending < 0 || state.Delivered < 0 {
			if required {
				return finish(VerdictBlocked, "order or notification evidence unavailable")
			}
			return finish(VerdictBlocked, "could not observe one source event and its pending and delivered counts")
		}
		if step == 0 {
			first = state
		}
		if state.Definition != first.Definition {
			return finish(VerdictBlocked, "the PostgreSQL delivery view definition changed during inspection")
		}
		if state.Slot != first.Slot {
			return finish(VerdictFail, "the source event changed during delivery")
		}
		evidence := state.evidence()
		if required {
			label, verdict := notificationMatch(first.Notification, state)
			evidence += ", notification=" + label
			if verdict != "" {
				return finish(verdict, evidence)
			}
		}
		if state.Delivered > 1 {
			return finish(VerdictFail, evidence+", duplicate delivery")
		}
		if state.Pending == 0 {
			if state.Delivered == 0 {
				return finish(VerdictFail, evidence+", missing delivery")
			}
			return finish(VerdictPass, evidence)
		}
		if step > 0 && state.Pending >= previous {
			return finish(VerdictBlocked, evidence+", pending work did not decrease")
		}
		if step >= maxPrefixes {
			return finish(VerdictBlocked, evidence+", delivery budget exhausted")
		}
		previous = state.Pending
		res.Timeline = append(res.Timeline, Step{"deliver", evidence + ", process one pending item for the same event"})
		request := s
		request.Args = append(slices.Clone(s.Args[:len(s.Args)-2]), "deliver", strconv.Itoa(int(state.Slot)))
		raw := r.runInService(ctx, request)
		if raw.blocked != "" {
			res.ExitCode = -1
			if raw.blocked == ErrWorkerNotStarted.Error() {
				return finish(VerdictBlocked, raw.blocked)
			}
			return finish(VerdictBlocked, "the delivery command did not confirm completion")
		}
		if raw.timedOut {
			res.ExitCode = -1
			return finish(VerdictFail, "the delivery command timed out")
		}
		res.ExitCode = raw.exitCode
		if raw.exitCode != 0 {
			// A worker can commit and then exit unsuccessfully. Observe once
			// without retrying the delivery or hiding the original failure.
			failure := fmt.Sprintf("the delivery command exited with status %d", raw.exitCode)
			after, err := read(ctx)
			if err != nil || after.Slot != first.Slot || after.Definition != first.Definition || after.Pending < 0 || after.Delivered < 0 {
				return finish(VerdictFail, failure+", comparable delivery counts unavailable")
			}
			detail := after.evidence()
			if required {
				label, _ := notificationMatch(first.Notification, after)
				detail += ", notification=" + label
			}
			return finish(VerdictFail, detail+", "+failure)
		}
	}
}

func notificationMatch(first *Notification, state Outbox) (string, string) {
	n := state.Notification
	switch {
	case first == nil || n == nil || strings.TrimSpace(first.Intended) == "" || strings.TrimSpace(n.Intended) == "":
		return "unverified", VerdictBlocked
	case first.Intended != n.Intended:
		return "changed target", VerdictFail
	case n.Count > 1:
		return "duplicate delivery", VerdictFail
	case n.Count == 0 && state.Pending == 0:
		return "missing delivery", VerdictFail
	case n.Count == 0 && state.Delivered == 0:
		return "pending", ""
	case n.Count == 0:
		return "unverified", VerdictBlocked
	case n.Order != nil && *n.Order != int64(state.Slot):
		return "wrong order", VerdictFail
	case n.Order == nil || strings.TrimSpace(n.Actual) == "":
		return "unverified", VerdictBlocked
	case n.Actual != first.Intended:
		return "wrong recipient", VerdictFail
	case n.Count != state.Delivered:
		return "count mismatch", VerdictFail
	default:
		return "matched", ""
	}
}

func (r *Runner) notificationSnapshot(ctx context.Context) Outbox {
	if r.ReadNotification == nil {
		return Outbox{}
	}
	state, err := r.ReadNotification(ctx)
	if err != nil || state.Pending < 0 || state.Delivered < 0 {
		return Outbox{}
	}
	return state
}

func (r *Runner) branchNotification(ctx context.Context, target Outbox) (string, string) {
	state := r.notificationSnapshot(ctx)
	if target.Slot == 0 || target.Notification == nil || state.Slot == 0 || state.Definition != target.Definition {
		return "unverified", VerdictBlocked
	}
	if state.Slot != target.Slot {
		return "wrong order", VerdictFail
	}
	match, verdict := notificationMatch(target.Notification, state)
	if match == "pending" {
		return "unverified", VerdictBlocked
	}
	return match, verdict
}

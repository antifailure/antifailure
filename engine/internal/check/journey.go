package check

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
)

// Each request rebuilds a synthetic copy from the root. The adapter returns
// one observation per prefix, including the empty prefix. Never trust a
// reconstructed state to be the one from which we selected an action.
type observation struct {
	ReadyActors []readyActor `json:"readyActors,omitempty"`
	Facts       []string     `json:"facts"`
	Offers      []string     `json:"offers"`
	Verdict     string       `json:"verdict"`
	// Synthetic slot numbers, never customer identifiers. The adapter owns
	// their meanings and must keep the mapping stable across fresh copies.
	State      map[string]uint16 `json:"state,omitempty"`
	RowEvents  []uint16          `json:"rowEvents"`
	PostEvents []uint16          `json:"postEvents"`
}

type branch struct {
	notificationTarget  *Outbox
	path                []string
	before              []observation
	turn                int
	notificationVerdict string
}

// This order is also the tie breaker. Only these literals or generated actor turns may enter argv
// or a report. A reply cannot supply a shell command or a customer value.
var actions = strings.Fields("inspect-write inspect-order inspect-worker inspect-payment inspect-views inspect-history retry deliver-duplicate advance-clock recover reload submit deliver save reserve-first reserve-second wait")
var facts = strings.Fields("ready synthetic local row-present no-row timeout accepted committed missing duplicate single pending ordered reordered delayed delivered saved unchanged unavailable reserved rejected consistent inconsistent late recovered paid notified patient impatient simulate-pending simulate-contention")

// Keep built-in evidence rules first. Projects can bind additional
// transitions to stable slots without exposing their labels or changing Go.
func actionOrder() []string {
	order := slices.Clone(actions)
	for i := 1; i <= 32; i++ {
		order = append(order, fmt.Sprintf("option-%d", i))
	}
	return order
}

var orderedActions = actionOrder()
var stateFields = strings.Fields("actor permission goal personality tick pending seed response rule service job revision posts retries rows owner")

func (o observation) summary() string {
	parts := slices.Clone(o.Facts)
	for _, a := range o.ReadyActors {
		parts = append(parts, fmt.Sprintf("actor=%d permitted=%t", a.Actor, a.Permitted))
	}
	for _, field := range stateFields {
		if value, ok := o.State[field]; ok {
			parts = append(parts, fmt.Sprintf("%s=%d", field, value))
		}
	}
	for _, effects := range []struct {
		name   string
		events []uint16
	}{{"rowEvents", o.RowEvents}, {"postEvents", o.PostEvents}} {
		if effects.events != nil {
			parts = append(parts, fmt.Sprintf("%s=%x", effects.name, sha256.Sum256([]byte(fmt.Sprint(effects.events)))))
		}
	}
	return strings.Join(parts, ", ")
}

// Event slots are assigned at the source and preserved through delivery.
// A blocked inspection can still establish a repeated effect.
func (o observation) once(expected int) (string, string) {
	if slices.Contains(o.Facts, "duplicate") {
		return VerdictFail, "Duplicate effect reported"
	}
	incomplete := false
	for _, effect := range []struct {
		name   string
		events []uint16
	}{{"rows", o.RowEvents}, {"posts", o.PostEvents}} {
		count, known := o.State[effect.name]
		if len(effect.events) > expected || known && (int(count) > expected || o.Verdict == VerdictPass && int(count) < expected) {
			return VerdictFail, fmt.Sprintf("Unexpected count for %s", effect.name)
		}
		seen := make(map[uint16]bool)
		for _, slot := range effect.events {
			if slot == 0 {
				incomplete = true
				continue
			}
			if int(slot) > expected {
				return VerdictFail, "Unexpected event in " + effect.name
			}
			if seen[slot] {
				return VerdictFail, "Repeated event in " + effect.name
			}
			seen[slot] = true
		}
		if !known || len(effect.events) != expected {
			incomplete = true
		}
	}
	if o.Verdict == VerdictPass && incomplete {
		return VerdictBlocked, "Missing event identities or counts"
	}
	return o.Verdict, "Inspection " + o.Verdict
}

func validTokens(values, allowed []string) bool {
	if len(values) > len(allowed) {
		return false
	}
	for i, v := range values {
		if !slices.Contains(allowed, v) || slices.Contains(values[:i], v) {
			return false
		}
	}
	return true
}

func (o observation) valid() bool {
	for key := range o.State {
		if !slices.Contains(stateFields, key) {
			return false
		}
	}
	if len(o.Facts) == 0 || !validTokens(o.Facts, facts) || !validTokens(o.Offers, orderedActions) {
		return false
	}
	if slices.Contains(o.Facts, contention) {
		return len(o.Offers) == 0 && o.Verdict == "" && len(o.ReadyActors) <= 3
	}
	if len(o.ReadyActors) > 0 {
		return false
	}
	if slices.Contains(o.Facts, "simulate-pending") {
		_, permission := o.State["permission"]
		return len(o.Facts) == 3 && slices.Contains(o.Facts, "pending") && slices.Contains(o.Facts, "unavailable") &&
			len(o.Offers) == 0 && o.Verdict == "" && o.State["pending"] > 0 &&
			o.State["actor"] > 0 && o.State["goal"] > 0 && permission && o.State["permission"] <= 1 &&
			(o.State["personality"] == 1 || o.State["personality"] == 2)
	}
	switch o.Verdict {
	case "":
		return len(o.Offers) > 0
	case VerdictPass, VerdictFail, VerdictBlocked:
		return len(o.Offers) == 0
	}
	return false
}

func observe(body string, b branch) ([]observation, string) {
	var history []observation
	// Two lists of 65535 decimal slots fit below one MiB, including separators.
	if len(body) > 1<<20 || json.Unmarshal([]byte(body), &history) != nil || len(history) != len(b.path)+1 {
		return nil, "missing or malformed journey evidence"
	}
	var lastTick uint16
	for i, o := range history {
		if !o.valid() {
			return nil, fmt.Sprintf("invalid observation at step %d", i)
		}
		if tick, observed := o.State["tick"]; observed {
			if tick < lastTick {
				return nil, fmt.Sprintf("clock moved backwards at step %d", i)
			}
			lastTick = tick
		}
		if i < len(b.before) {
			prev := b.before[i]
			if (prev.RowEvents == nil) != (o.RowEvents == nil) || (prev.PostEvents == nil) != (o.PostEvents == nil) ||
				!slices.Equal(prev.RowEvents, o.RowEvents) || !slices.Equal(prev.PostEvents, o.PostEvents) ||
				!slices.Equal(prev.ReadyActors, o.ReadyActors) || !maps.Equal(prev.State, o.State) || prev.Verdict != o.Verdict || !slices.Equal(prev.Facts, o.Facts) || !slices.Equal(prev.Offers, o.Offers) {
				return nil, fmt.Sprintf("copy changed at step %d", i)
			}
		}
	}
	return history, ""
}

// A simulated delay offers a fixed pair of local outcomes instead of a list.
// Never invent an action for an ordinary adapter.
func (o observation) availableActions() []string {
	if slices.Contains(o.Facts, "simulate-pending") {
		return []string{"retry", "wait"}
	}
	return o.Offers
}

// Rules restrict the available actions using evidence across the entire prefix.
func nextActions(history []observation) ([]string, string) {
	current := history[len(history)-1]
	if slices.Contains(current.Facts, contention) {
		turns := remainingTurns(history)
		if turns[0] == "inspect-views" {
			return turns, "all actors have replied, so compare their results with the saved owner"
		}
		return turns, "try each permitted actor who has not acted"
	}
	has := func(fact string) bool { return slices.Contains(current.Facts, fact) }
	if has("simulate-pending") {
		if !slices.Contains(history[0].Facts, "synthetic") || slices.Contains(history[0].Facts, "local") {
			return nil, "a simulated delay requires a synthetic copy"
		}
		for _, prior := range history[:len(history)-1] {
			if slices.Contains(prior.Facts, "simulate-pending") && prior.State["actor"] == current.State["actor"] && prior.State["goal"] == current.State["goal"] {
				return nil, "the same actor still has pending work after one simulated choice"
			}
		}
		if current.State["permission"] == 0 {
			return []string{"wait"}, "the service has pending work and this actor cannot retry"
		}
	}
	current.Offers = current.availableActions()
	var required, why string
	switch {
	case has("saved"):
		required, why = "inspect-write", "a success message needs a write"
	case (has("missing") || has("duplicate")) && current.State["rows"] > 0 && slices.Contains(current.Offers, "inspect-history"):
		required, why = "inspect-history", "the write exists, inspect the reported effect"
	case has("missing") && current.State["rows"] == 0:
		required, why = "reload", "the write was missing"
	case has("committed") && slices.ContainsFunc(history, func(o observation) bool { return slices.Contains(o.Facts, "timeout") }):
		required, why = "retry", "the client timed out before learning about the commit"
	case has("committed") && slices.Contains(current.Offers, "inspect-worker"):
		required, why = "inspect-worker", "the client saw the commit"
	case has("committed"):
		required, why = "inspect-history", "the write exists"
	}
	if required != "" {
		if !slices.Contains(current.Offers, required) {
			return nil, "missing required action " + required
		}
		return []string{required}, why
	}
	var next []string
	for _, action := range orderedActions {
		if slices.Contains(current.Offers, action) {
			next = append(next, action)
		}
	}
	reason := selectionReason(current, next)
	if has("unavailable") && has("pending") && slices.Contains(next, "retry") && slices.Contains(next, "wait") {
		var preferred string
		switch current.State["personality"] {
		case 1:
			preferred = "retry"
			reason += ". The impatient customer retries first"
		case 2:
			preferred = "wait"
			reason += ". The patient customer waits first"
		}
		if i := slices.Index(next, preferred); i > 0 {
			copy(next[1:i+1], next[:i])
			next[0] = preferred
		}
	}
	return next, reason
}

func selectionReason(o observation, next []string) string {
	switch {
	case slices.Contains(o.Facts, "simulate-pending"):
		return "the simulated service still has pending work, so compare a retry with waiting"
	case slices.Contains(o.Facts, "unavailable") && slices.Contains(o.Facts, "pending"):
		return "the bank has not confirmed payment, so compare a retry with waiting"
	case slices.Contains(o.Facts, "delayed"):
		return "the next event is due later, so advance the clock before checking order"
	case len(next) == 2 && next[0] == "reserve-first" && next[1] == "reserve-second":
		return "two people want the last slot, so try both arrival orders"
	}
	switch next[0] {
	case "reserve-first", "reserve-second":
		return "the other person has already tried to book the slot"
	case "inspect-views":
		return "both people got replies, so compare each reply with the reservation"
	case "inspect-payment":
		return "after recovery the order, payment and notification must agree"
	case "recover":
		return "a late bank reply can complete an earlier attempt"
	case "deliver-duplicate":
		return "redelivery must not repeat a downstream effect"
	case "deliver":
		return "a queued event is ready for the worker"
	case "inspect-order":
		return "all events are due, so compare saved and downstream order"
	case "inspect-write":
		return "the client response alone cannot prove a commit"
	case "inspect-worker":
		return "a retry may produce a second receipt"
	case "save":
		return "the profile change needs a visible result and a durable write"
	case "submit":
		return "the copy is ready to accept a request"
	}
	return "the copy offered this action"

}

const maxPrefixes = 64

const turnLimit = 8

// Reconstruct the schedule from validated observations, including restored
// ones. Neither batch boundaries nor the remaining time affect the order.
type journeySchedule struct {
	turns      map[string]int
	resumeNext bool
}

// During a turn the preferred child is already first. Between turns,
// alternate the oldest paused path with a new path under a first action
// that has had the fewest turns. Queue order breaks ties.
func (s *journeySchedule) take(queue []branch) (branch, []branch) {
	if len(queue) <= maxPrefixes {
		queue[0].turn = 0
		return queue[0], queue[1:]
	}
	if queue[0].turn > 0 && queue[0].turn < turnLimit {
		if queue[0].turn == 1 {
			// Count only turns that actually followed an action.
			s.turns[queue[0].path[0]]++
		}
		return queue[0], queue[1:]
	}
	fresh, paused := -1, -1
	for i, b := range queue {
		if b.turn == turnLimit {
			if paused < 0 {
				paused = i
			}
		} else if fresh < 0 || s.turns[b.path[0]] < s.turns[queue[fresh].path[0]] {
			fresh = i
		}
	}
	pick := fresh
	if fresh < 0 || paused >= 0 && s.resumeNext {
		pick = paused
	}
	s.resumeNext = pick == fresh && paused >= 0
	b := queue[pick]
	b.turn = 0
	return b, slices.Delete(queue, pick, pick+1)
}

func (b branch) expand(frontier []branch, history []observation, next []string) []branch {
	wide := len(frontier)+len(next) > maxPrefixes
	for i, action := range next {
		child := branch{path: append(slices.Clone(b.path), action), before: history,
			notificationTarget: b.notificationTarget, notificationVerdict: b.notificationVerdict}
		if i == 0 && wide {
			child.turn = b.turn + 1
			if child.turn < turnLimit {
				frontier = slices.Insert(frontier, 0, child)
				continue
			}
		}
		frontier = append(frontier, child)
	}
	return frontier
}

// A service journey can inspect the live effects of the tasks. Reorder
// only the two offered reads. Never drop an alternative or override a
// required action selected by nextActions.
func (p Plan) startService(s Spec, actions []string, reason string) string {
	written, observed := p.Writes[s.Name]
	write, worker := slices.Index(actions, "inspect-write"), slices.Index(actions, "inspect-worker")
	if s.Service == "" || !observed || write < 0 || worker < 0 {
		return reason
	}
	if !written {
		return "the task missed an expected write, so inspect storage before worker effects"
	}
	actions[write], actions[worker] = actions[worker], actions[write]
	return "the expected write appeared during the task, so inspect the downstream worker first"
}

func (r *Runner) journey(parent context.Context, s Spec, plan Plan) Result {
	start := r.now()
	ctx, cancel := context.WithTimeout(parent, s.Timeout)
	defer cancel()
	if s.ExpectExit != 0 {
		return r.finish(s, outcome{blocked: "journeys require zero exit status"}, start)
	}
	res := r.finish(s, outcome{}, start)
	res.Verdict = VerdictPass
	res.Detail = ""
	var files []inputFile
	if len(s.Inputs) > 0 {
		var err error
		files, err = inputFiles(r.Root, s.Inputs)
		if err != nil {
			return r.finish(s, outcome{blocked: err.Error()}, start)
		}
	}
	if s.Service != "" && plan.RebuildFrom != "" {
		if digest, ok := r.keyDigest(ctx, s); ok {
			plan.RebuildFrom += ":" + digest
		} else {
			plan.RebuildFrom = ""
		}
	}
	var checkpoint *checkpoint
	probe := slices.Contains(s.Args, requireOverlap)
	if probe && (s.Image != "" || s.Service != "" || len(s.Args) < 2 ||
		slices.Index(s.Args, requireOverlap) != len(s.Args)-2 ||
		slices.ContainsFunc(s.Args, func(arg string) bool { return strings.HasPrefix(arg, "--af-expect-once=") })) {
		return r.finish(s, outcome{blocked: "required overlap needs a host check with --af-require-overlap immediately before --af-journey-v1"}, start)
	}
	// Required overlap must be observed again, never restored from a checkpoint.
	if !probe && (plan.Path == nil || plan.Path.Expected == nil) {
		checkpoint = r.checkpoint(s, files, plan)
	}
	if plan.DecisionRun != "" && s.Service == "" && checkpoint != nil {
		if err := checkpoint.account(r.recordingLimit, checkpoint.dir == r.recordingDir(plan.DecisionRun)); err != nil {
			res.Verdict = VerdictBlocked
			res.Detail = "Cannot measure this recording. Check the local cache."
			res.Journey = &JourneyCounts{Generated: 1, Pending: 1, Next: res.Detail}
			return res
		}
	}
	storageStop := ""
	part := plan.Part
	outerCache := checkpoint
	if part != nil {
		if plan.DecisionRun == "" || plan.Path != nil || s.Service != "" || checkpoint == nil || len(checkpoint.saved) != maxJourneyPrefixes {
			return r.finish(s, outcome{blocked: "journey part requires the matching stopped local checkpoint and unchanged inputs"}, start)
		}
		child := part.Child
		if child != nil {
			if child.Child != nil {
				return r.finish(s, outcome{blocked: "only one nested selection is supported"}, start)
			}
			*child = JourneyPart{ID: child.ID, Number: child.Number}
		}
		*part = JourneyPart{ID: part.ID, Number: part.Number, Child: child}
	}
	if checkpoint != nil && plan.retain != nil {
		plan.retain(checkpoint)
	}
	args := s.Args
	var expected uint64
	if len(args) >= 2 {
		if count, ok := strings.CutPrefix(args[len(args)-2], "--af-expect-once="); ok {
			n, err := strconv.ParseUint(count, 10, 16)
			if err != nil || n == 0 {
				return r.finish(s, outcome{blocked: "expected event count must be between 1 and 65535"}, start)
			}
			expected = n
			args = slices.Delete(slices.Clone(args), len(args)-2, len(args)-1)
		}
	}
	direct := slices.Contains(args, "--af-require-delivery")
	res.DeliveryRequired = direct
	if direct {
		if expected == 0 || len(args) < 2 || args[len(args)-2] != "--af-require-delivery" || s.Image != "" || s.Service != "" {
			return r.finish(s, outcome{blocked: "required delivery needs a host journey with --af-require-delivery before --af-expect-once=N"}, start)
		}
		args = slices.Delete(slices.Clone(args), len(args)-2, len(args)-1)
	}
	if probe {
		args = slices.Delete(slices.Clone(args), len(args)-2, len(args)-1)
	}
	resumed, rebuilt, unverified := 0, 0, 0
	service := s.Service != "" && checkpoint != nil
	frontier := []branch{{}}
	schedule := journeySchedule{turns: make(map[string]int)}
	completed, started, generated, skipped, interrupted := 0, 0, 1, 0, 0
	distinct := map[string]bool{}
	gap := func(reason string) {
		if res.Verdict == VerdictPass {
			res.Verdict = VerdictBlocked
			res.Detail = reason
		}
		res.Timeline = append(res.Timeline, Step{"Stop branch", reason})
	}
	for len(frontier) > 0 {
		if service && checkpoint != nil && checkpoint.changed {
			checkpoint.clear()
			checkpoint = nil
			gap("the browser or an earlier check changed before service work")
			break
		}
		if started+resumed >= maxJourneyPrefixes {
			if part != nil && part.Parent == nil {
				child, seeds, err := part.selectQueue(checkpoint, frontier)
				if err != nil {
					return r.finish(s, outcome{blocked: err.Error()}, start)
				}
				if part != plan.Part {
					child.nested = true
					if child.uncertain() {
						return r.finish(s, outcome{blocked: "subpart stopped with an unverified call; refusing to repeat it"}, start)
					}
				}
				if part.Child != nil {
					if len(child.saved) != maxJourneyPrefixes {
						return r.finish(s, outcome{blocked: "the selected part has not reached the hard stop"}, start)
					}
					outerCache = child
				}
				part.Parent = &JourneyCounts{Completed: completed, Actions: len(distinct), Generated: generated, Restored: resumed, Interrupted: interrupted, Skipped: skipped, Pending: len(frontier)}
				part.ParentVerdict = res.Verdict
				if part.ParentVerdict == VerdictPass {
					part.ParentVerdict = VerdictBlocked
				}
				if part.Child != nil {
					part = part.Child
				}
				res.Timeline = nil
				res.Verdict, res.Detail, res.ExitCode = VerdictPass, "", 0
				checkpoint, frontier = child, seeds
				resumed, completed, generated, skipped, interrupted = 0, 0, len(seeds), 0, 0
				clear(distinct)
				for _, seed := range seeds {
					for _, action := range seed.path {
						distinct[action] = true
					}
				}
				schedule = journeySchedule{turns: make(map[string]int)}
				continue
			}
			gap(fmt.Sprintf("hard limit of %d prefixes left %d branches unexplored. Split this check into smaller journeys", maxJourneyPrefixes, len(frontier)))
			break
		}
		if started-rebuilt >= maxPrefixes || ctx.Err() != nil {
			gap(fmt.Sprintf("budget or cancellation left %d branches unexplored", len(frontier)))
			break
		}
		var b branch
		b, frontier = schedule.take(frontier)
		verifying := service && checkpoint != nil && started < len(checkpoint.saved)
		index := resumed + started
		if part != nil && len(b.path) >= maxJourneyPrefixes {
			frontier = append([]branch{b}, frontier...)
			part.Warning = "The selected path reached the depth limit."
			gap(part.Warning)
			break
		}
		mustRestore := part != nil && (part.Parent == nil || index < len(checkpoint.saved))
		history, deliveries, restored := checkpoint.restore(index, b)
		if mustRestore && !restored {
			return r.finish(s, outcome{blocked: "journey checkpoint no longer matches the selected path"}, start)
		}
		if verifying && !restored {
			checkpoint.clear()
			checkpoint = nil
			frontier = append([]branch{b}, frontier...)
			gap("service path changed before the next action")
			break
		}
		var raw outcome
		var sample overlap
		if restored && !service {
			raw.exitCode = checkpoint.saved[index].Exit
			resumed++
		} else {
			if !checkpoint.canStart() {
				storageStop = fmt.Sprintf("Recording storage stop: %d of %d bytes used before this call. Need space for a replacement checkpoint plus %d bytes. No further call started.", checkpoint.storage.used, checkpoint.storage.limit, callReserve)
				if checkpoint.writeFailed {
					storageStop = "Could not save the previous call. No further call started. Check local storage before retrying."
				}
				frontier = append([]branch{b}, frontier...)
				gap(storageStop)
				break
			}
			if part != plan.Part && !checkpoint.beginCall(index) {
				frontier = append([]branch{b}, frontier...)
				gap("cannot save subpart progress")
				break
			}
			request := s
			request.journeyPrefix = true
			request.Args = append(slices.Clone(args), b.path...)
			started++
			if probe && len(b.path) >= 2 {
				raw, sample = r.runWithOverlap(ctx, request, b.path)
			} else if direct {
				raw, deliveries = r.runWithSink(ctx, request)
			} else {
				raw = r.runOne(ctx, request)
			}
			if parent.Err() != nil {
				interrupted++
				frontier = append([]branch{b}, frontier...)
				gap("journey cancelled")
				break
			}
			if ctx.Err() != nil {
				raw = outcome{timedOut: true}
			}
		}
		// A nonzero process exit ends this branch without a JSON observation.
		// Preserve the exit alone so later siblings can occupy their slots.
		if raw.blocked != "" || raw.signal != "" || raw.timedOut || raw.exitCode != 0 {
			interrupted++
			// Preserve normal command semantics without reporting adapter output.
			raw.output, raw.seam, raw.setupNote = "", "", ""
			failure := r.finish(s, raw, start)
			if failure.Verdict == VerdictFail && res.Verdict != VerdictFail {
				res.Verdict, res.Detail, res.ExitCode = failure.Verdict, failure.Detail, failure.ExitCode
			}
			if failure.Verdict == VerdictBlocked && raw.blocked != dockerUnavailable {
				gap("the adapter could not run")
			} else {
				gap(failure.Detail)
			}
			if ctx.Err() != nil {
				frontier = append([]branch{b}, frontier...)
				break
			}
			if raw.exitCode > 0 && raw.blocked == "" && raw.signal == "" && !raw.timedOut {
				if !restored {
					if len(frontier) > 0 || part != nil {
						checkpoint.save(index, savedPrefix{Path: b.path, Exit: raw.exitCode})
					}
					continue
				}
				if !service || checkpoint.saved[index].Exit == raw.exitCode {
					if service {
						rebuilt++
					}
					continue
				}
			}
			if part != nil {
				frontier = append([]branch{b}, frontier...)
				break
			}
			if verifying {
				checkpoint.clear()
				checkpoint = nil
				frontier = append([]branch{b}, frontier...)
				break
			}
			continue
		}
		if !restored || service {
			var why string
			if verifying {
				// Verify the current step as well as its parents. Never skip a
				// service action: it may have changed this copy's database.
				b.before = history
			}
			history, why = observe(raw.output, b)
			if why != "" {
				if part != nil {
					if strings.HasPrefix(why, "copy changed at step ") {
						part.FirstDifference = strings.Join(b.path, " / ") + ": " + why
					}
					interrupted++
					frontier = append([]branch{b}, frontier...)
					gap(why)
					break
				}
				if plan.Path != nil && plan.Path.Expected != nil && strings.HasPrefix(why, "copy changed at step ") {
					plan.Path.Difference = why
				}
				// The copy could not confirm its ancestry. Never use that
				// frontier again, even if we exhaust the batch below.
				checkpoint.clear()
				checkpoint = nil
				interrupted++
				gap(why)
				if verifying {
					frontier = append([]branch{b}, frontier...)
					break
				}
				if service {
					unverified++
				}
				continue
			}
			if verifying {
				rebuilt++
			}
		}
		current := history[len(b.path)]
		var assessment string
		if slices.Contains(history[0].Facts, contention) || slices.Contains(current.Facts, contention) {
			current, assessment = assessContention(history, b.path)
		}
		label := "Start copy"
		if len(b.path) > 0 {
			label = strings.Join(b.path, " / ")
		}
		evidence := "adapter-reported effects, " + current.summary()
		if assessment != "" {
			evidence += ". " + assessment
		}
		if probe {
			var note string
			current.Verdict, note = sample.assess(history, current)
			if note != "" {
				evidence += ". " + note
			}
		}
		if expected > 0 && current.Verdict != "" {
			var why string
			current.Verdict, why = current.once(int(expected))
			evidence += fmt.Sprintf(", expected one row and one notification for each of %d events. %s", expected, why)
			if direct {
				current.Verdict, why = deliveryEvidence(current, deliveries, int(expected))
				evidence += ". " + why
			}
		}
		if current.Verdict != "" {
			evidence += " (" + current.Verdict + ")"
		}
		if slices.Contains(history[0].Facts, "local") {
			evidence = "local HTTP, " + evidence
		} else if slices.Contains(history[0].Facts, "synthetic") {
			evidence = "simulation, " + evidence
		}
		var next []string
		stepIndex := len(res.Timeline)
		res.Timeline = append(res.Timeline, Step{label, evidence})
		switch current.Verdict {
		case VerdictBlocked:
			interrupted++
			if direct && deliveries == nil {
				gap("required delivery sink unavailable")
			} else {
				gap("required evidence unavailable")
			}
		case VerdictFail:
			if res.Verdict != VerdictFail {
				res.Detail = "first failed path: " + label + ". Evidence from " + evidence
			}
			res.Verdict = VerdictFail
			completed++
		case VerdictPass:
			if len(b.path) == 0 {
				interrupted++
				gap("no action ran")
			} else {
				completed++
			}
		default:
			var reason string
			next, reason = nextActions(history)
			if len(b.path) == 0 {
				reason = plan.startService(s, next, reason)
			}
			if len(next) == 0 {
				interrupted++
				gap(reason)
				break // A validated stop must occupy its checkpoint slot.
			}
			res.Timeline[len(res.Timeline)-1].Why += ". Next " + strings.Join(next, ", ") + " because " + reason
			if !slices.Contains(current.Facts, contention) {
				skipped += len(current.availableActions()) - len(next)
			}
			generated += len(next)
			for _, action := range next {
				distinct[action] = true
			}
		}
		// Anchor the order before either simulated choice can change it.
		if plan.verifyNotifications && b.notificationTarget == nil && slices.Contains(current.Facts, "simulate-pending") {
			state := r.notificationSnapshot(ctx)
			b.notificationTarget = &state
		}
		// A service rebuilds the rows for each prefix, including inspection.
		if b.notificationTarget != nil && slices.Contains(b.path, "recover") {
			res.DirectOutbox = true
			match, verdict := r.branchNotification(ctx, *b.notificationTarget)
			if verdict == VerdictFail || b.notificationVerdict == "" {
				b.notificationVerdict = verdict
			}
			step := &res.Timeline[stepIndex]
			step.Why += ". Direct PostgreSQL notification=" + match
			// Keep exploring the adapter's offers, even after a mismatch.
			switch {
			case verdict == VerdictFail && res.Verdict != VerdictFail:
				res.Verdict = VerdictFail
				res.Detail = "first failed path: " + label + ". Direct PostgreSQL notification=" + match
			case verdict == VerdictBlocked && res.Verdict == VerdictPass:
				res.Verdict = VerdictBlocked
				res.Detail = label + ": stored order or recipient unverified"
			}
		}
		if len(next) > 0 {
			frontier = b.expand(frontier, history, next)
		}
		if plan.Path != nil {
			frontier = plan.Path.visit(b, history[len(b.path)], deliveries, res.Timeline[stepIndex], current.Verdict, frontier)
			// A repeated failure is not a verified replay if both copies lacked proof.
			if probe && plan.Path.Matched && sample != waiting && sample != concurrent {
				plan.Path.Matched = false
				plan.Path.Difference = "required PostgreSQL overlap not verified"
			}
		}
		if !restored && (len(frontier) > 0 || service || part != nil) {
			checkpoint.save(index, savedPrefix{Path: b.path, Result: history[len(b.path)], Deliveries: deliveries})
		}
	}
	if resumed > 0 {
		res.CacheNote = fmt.Sprintf("Resumed %d recorded prefixes including completed paths. Each new copy rechecks its own prefix.", resumed)
		res.Timeline = append([]Step{{"Resume journey", res.CacheNote}}, res.Timeline...)
	}
	if part == nil && plan.retain == nil && ctx.Err() == nil && len(frontier) == 0 {
		checkpoint.clear()
	}
	res.Duration = r.now().Sub(start)
	res.Journey = &JourneyCounts{
		Completed: completed, Actions: len(distinct), Generated: generated,
		Started: started - rebuilt, Rebuilt: rebuilt, Restored: resumed, Interrupted: interrupted,
		Skipped: skipped, Pending: len(frontier) + unverified,
	}
	if res.Journey.Pending > 0 {
		res.Journey.Stopped = parent.Err() != nil && started+resumed > 0
		if res.Journey.Stopped && plan.DecisionRun != "" && part == nil && storageStop == "" && unverified == 0 && started+resumed < maxJourneyPrefixes {
			res.Journey.SavedPrefixes = checkpoint.savedPrefixes()
		}
		switch {
		case service && checkpoint == nil:
			res.Journey.Next = "Could not verify the fresh copy. Repeat to start over."
		case started+resumed >= maxJourneyPrefixes:
			res.Journey.Next = "Split this journey into smaller checks. It reached the total call limit."
		case checkpoint == nil || !checkpoint.persisted:
			res.Journey.Next = "No usable checkpoint. Check the declared inputs and local cache before starting again."
		default:
			res.Journey.Next = "Repeat the same command to continue on fresh copies."
		}
	}
	if part != nil && part.Parent != nil {
		if len(checkpoint.saved) != resumed+started || !checkpoint.persisted && started > 0 || checkpoint.writeFailed {
			part.Warning = "Part progress was not fully saved. Retrying may repeat calls."
			if checkpoint.nested {
				part.Warning = "Subpart evidence is incomplete. An unverified call cannot be repeated."
				res.Journey.Next = "Check the copy and local storage before starting a separate recording."
			}
		}
		persist := started > 0 || storageStop == ""
		part.report(checkpoint, res, persist)
		if part != plan.Part {
			verdict := part.ParentVerdict
			if len(part.FailedParts) > 0 || res.Verdict == VerdictFail {
				verdict = VerdictFail
			}
			plan.Part.report(outerCache, Result{Journey: part.Parent, Verdict: verdict}, persist)
		}
	}
	if storageStop != "" {
		res.Journey.Next = storageStop
	}
	canSplit := part == nil && plan.OfferParts || part != nil && part == plan.Part && part.Parent != nil
	if canSplit && res.Journey.Pending > 0 && started+resumed == maxJourneyPrefixes {
		res.Journey.Split = checkpoint.split(len(frontier))
		if split := res.Journey.Split; split != nil {
			if part == nil {
				res.Journey.Next = fmt.Sprintf("Split into %d parts. Add --journey-part %s:1 to run part 1 only.", split.Parts, split.ID)
			} else {
				res.Journey.Next = fmt.Sprintf("Split into %d subparts. Use --journey-part %s:%d/%s:1 to run subpart 1 only.", split.Parts, part.ID, part.Number, split.ID)
			}
		}
	}
	total := *res.Journey
	total.Started += rebuilt
	res.Timeline = append(res.Timeline, Step{"Finish journey", total.Summary()})
	return res
}

// JourneyCounts distinguishes terminal paths from the calls needed to reach them.
type JourneyCounts struct {
	Stopped       bool `json:"-"`
	SavedPrefixes int  `json:"-"`

	Completed   int           `json:"completed"`
	Actions     int           `json:"actions"`
	Generated   int           `json:"generated"`
	Started     int           `json:"started"`
	Restored    int           `json:"restored"`
	Rebuilt     int           `json:"rebuilt"`
	Interrupted int           `json:"interrupted"`
	Skipped     int           `json:"skipped"`
	Pending     int           `json:"pending"`
	Split       *JourneySplit `json:"split,omitempty"`
	Next        string        `json:"next,omitempty"`
}

// RestoredLimit reports a full checkpoint with no new adapter work.
func (c *JourneyCounts) RestoredLimit() bool {
	return c != nil && c.Restored == maxJourneyPrefixes && c.Pending > 0 && c.Started == 0 && c.Rebuilt == 0
}

func (c JourneyCounts) Summary() string {
	return fmt.Sprintf("%d completed paths, %d distinct actions, %d prefixes generated, %d started, %d interrupted, %d alternatives skipped by rules, %d pending", c.Completed, c.Actions, c.Generated, c.Started, c.Interrupted, c.Skipped, c.Pending)
}

type Step struct{ Action, Why string }

// IsJourney reports whether a command accepts the fresh prefix protocol.
func IsJourney(args []string) bool {
	return len(args) > 0 && args[len(args)-1] == "--af-journey-v1"
}

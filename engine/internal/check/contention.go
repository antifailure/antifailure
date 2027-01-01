package check

import (
	"fmt"
	"slices"
)

const contention = "simulate-contention"

type readyActor struct {
	Actor     uint16 `json:"actor"`
	Permitted bool   `json:"permitted"`
}

func actorTurn(actor uint16) string { return fmt.Sprintf("actor-%d", actor) }

func remainingTurns(history []observation) []string {
	var ready []uint16
	for _, a := range history[0].ReadyActors {
		if a.Permitted && !slices.ContainsFunc(history[1:], func(o observation) bool { return o.State["actor"] == a.Actor }) {
			ready = append(ready, a.Actor)
		}
	}
	if len(ready) == 0 {
		return []string{"inspect-views"}
	}
	slices.Sort(ready)
	var turns []string
	for _, actor := range ready {
		turns = append(turns, actorTurn(actor))
	}
	return turns
}

// Derive verdicts on a copy. Keep raw observations for prefix comparison and
// checkpoints. Three contenders produce at most 22 prefixes including reads.
func assessContention(history []observation, path []string) (observation, string) {
	root, current := history[0], history[len(history)-1]
	block := func(reason string) (observation, string) {
		current.Verdict = VerdictBlocked
		return current, reason
	}
	if !slices.Equal(root.Facts, []string{"synthetic", "ready", contention}) || !slices.Contains(current.Facts, contention) {
		return block("contention needs a synthetic root and evidence for every turn")
	}
	if len(path) == 0 {
		seen := map[uint16]bool{}
		permitted := 0
		for _, a := range root.ReadyActors {
			if a.Actor == 0 || seen[a.Actor] {
				return block("invalid or repeated actor")
			}
			seen[a.Actor] = true
			if a.Permitted {
				permitted++
			}
		}
		if permitted < 2 {
			return block("need at least two permitted actors")
		}
		return current, ""
	}
	// Earlier turns were validated before this prefix entered the queue.
	if len(current.ReadyActors) > 0 {
		return block("unexpected change to ready actors")
	}
	action := path[len(path)-1]
	if action != "inspect-views" {
		replied := slices.Contains(current.Facts, "accepted") || slices.Contains(current.Facts, "rejected")
		if action != actorTurn(current.State["actor"]) || len(current.Facts) != 2 || !replied {
			return block("missing or unexpected actor reply")
		}
		return current, ""
	}
	rows, known := current.State["rows"]
	owner := current.State["owner"]
	if !known || !slices.Equal(current.Facts, []string{contention, "committed"}) {
		return block("saved ownership unavailable")
	}
	if rows != 1 {
		current.Verdict = VerdictFail
		return current, "expected exactly one saved owner"
	}
	if owner == 0 {
		return block("saved owner unavailable")
	}
	for _, reply := range history[1 : len(history)-1] {
		actor := reply.State["actor"]
		if slices.Contains(reply.Facts, "accepted") != (actor == owner) {
			current.Verdict = VerdictFail
			return current, fmt.Sprintf("reply to actor %d disagrees with saved ownership", actor)
		}
	}
	if history[1].State["actor"] != owner {
		current.Verdict = VerdictFail
		return current, "the first actor did not acquire the free resource"
	}
	current.Verdict = VerdictPass
	return current, "each reply agrees with the single saved owner"
}

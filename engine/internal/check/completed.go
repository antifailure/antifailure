package check

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// CompletedPath describes one ending, never the unexplored queue.
type CompletedPath struct {
	Actions      []string `json:"actions"`
	Observations []string `json:"observations"`
	Verdict      string   `json:"pathVerdict"`
}

func (p CompletedPath) Valid() bool {
	validEnding := p.Verdict == VerdictFail || p.Verdict == VerdictPass && len(p.Actions) > 0
	if len(p.Observations) != len(p.Actions)+1 || len(p.Observations) > maxPrefixes ||
		!validEnding {
		return false
	}
	for _, a := range p.Actions {
		if slices.Contains(orderedActions, a) {
			continue
		}
		// Contention generates turns from the permitted actors at runtime.
		id, err := strconv.ParseUint(strings.TrimPrefix(a, "actor-"), 10, 16)
		if err != nil || id == 0 || a != actorTurn(uint16(id)) {
			return false
		}
	}
	for _, d := range p.Observations {
		if len(d) != 64 || strings.Trim(d, "0123456789abcdef") != "" {
			return false
		}
	}
	return true
}

// PathSelection is scoped to one local adapter. Without an explicit number
// retain the first failure, falling back to the first completed path.
type PathSelection struct {
	Collect      bool
	Endings      []CompletedPath
	progress     *checkpoint
	Number       int
	Expected     *CompletedPath
	Saved        *CompletedPath
	Difference   string
	Matched      bool
	completed    int
	fingerprints map[string]string
}

func (p *PathSelection) visit(b branch, o observation, deliveries []uint16, step Step, verdict string, frontier []branch) []branch {
	// Include the raw validated offers (even those filtered by the rules),
	// delivery slots and the engine's reason, not just the terminal verdict.
	data, _ := json.Marshal([]any{o, deliveries, step})
	digest := fmt.Sprintf("%x", sha256.Sum256(data))
	depth := len(b.path)
	// A later successful inspection cannot repair an earlier write on this
	// path. Only apply the verdict at an ending, never at an offered action.
	if verdict == VerdictPass && b.notificationVerdict != "" {
		verdict = b.notificationVerdict
	}
	if want := p.Expected; want != nil {
		if depth >= len(want.Observations) || digest != want.Observations[depth] {
			p.Difference = fmt.Sprintf("observation at step %d changed", depth)
			return nil
		}
		if depth == len(want.Actions) {
			p.Matched = verdict == want.Verdict
			if !p.Matched {
				p.Difference = "path ending changed"
			}
			return nil
		}
		// Only dispatch a child the engine just generated, never file contents.
		for _, child := range frontier {
			if child.path[depth] == want.Actions[depth] {
				return []branch{child}
			}
		}
		p.Difference = fmt.Sprintf("action at step %d unavailable", depth+1)
		return nil
	}
	if p.fingerprints == nil {
		p.fingerprints = map[string]string{}
	}
	p.fingerprints[strings.Join(b.path, " ")] = digest
	if verdict != VerdictFail && (verdict != VerdictPass || depth == 0) {
		return frontier
	}
	p.completed++
	path := &CompletedPath{Actions: b.path, Verdict: verdict}
	for i := range depth + 1 {
		path.Observations = append(path.Observations, p.fingerprints[strings.Join(b.path[:i], " ")])
	}
	if p.Collect {
		p.Endings = append(p.Endings, *path)
	}
	if p.Number > 0 {
		if p.completed == p.Number {
			p.Saved = path
		}
	} else if p.Saved == nil || p.Saved.Verdict != VerdictFail && verdict == VerdictFail {
		p.Saved = path
	}
	return frontier
}

// Bind isolated results to the same authenticated local recording as the
// rebuilt service prefixes, but never treat them as service observations.
func (p *PathSelection) ResumeCopies(key string) []byte {
	c := p.progress
	if c == nil {
		return nil
	}
	entry, status := readEntry(c.dir, "copies:"+c.entry.Name, c.entry.Repo, c.key)
	if status == entryHit && entry.Key == c.entry.Key+":"+key {
		return []byte(entry.Prefixes)
	}
	return nil
}

func (p *PathSelection) SaveCopies(key string, data []byte) bool {
	c := p.progress
	if c == nil || c.writeFailed || !c.persisted {
		return false
	}
	entry := c.entry
	entry.Name = "copies:" + entry.Name
	entry.Key += ":" + key
	entry.Prefixes = string(data)
	return writeEntry(c.dir, entry, c.key) == nil
}

func (p *PathSelection) FinishCopies() {
	if c := p.progress; c != nil {
		forgetEntry(c.dir, "copies:"+c.entry.Name)
		c.clear()
	}
}

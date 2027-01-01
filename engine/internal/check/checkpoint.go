package check

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
)

// At most four full batches can contribute to one report. Rebuild the
// breadth-first frontier in order, including completed siblings. Only
// unfinished runs can leave a checkpoint and every new call checks its
// entire ancestry before contributing fresh evidence.
const maxJourneyPrefixes = 4 * maxPrefixes

type savedPrefix struct {
	Path       []string
	Result     observation
	Deliveries []uint16
}

type checkpoint struct {
	dir       string
	entry     cacheEntry
	key       []byte
	saved     []savedPrefix
	persisted bool
	changed   bool
}

func (r *Runner) checkpoint(s Spec, files []inputFile, plan Plan) *checkpoint {
	// A service always executes again, even when saved passes are disabled.
	// The checkpoint can only require matching evidence before new work.
	rebuild := s.Service != "" && plan.DecisionRun != "" && plan.RebuildFrom != ""
	if !r.ReadCache || !r.cacheOn() || s.Image != "" || r.envRefusal(s) != "" || !rebuild && (r.NoCache || len(s.Inputs) == 0 || s.Service != "") {
		return nil
	}
	key := cacheKey(s, files, "journey-bfs-v3", r.envPrints(s))
	name := s.Name
	if plan.DecisionRun != "" {
		name = "decision:" + plan.DecisionRun + ":" + name
	}
	if rebuild {
		name = "service:" + name
		key += ":" + plan.RebuildFrom
	}
	c := &checkpoint{
		dir:   filepath.Join(r.CacheDir, "journey-v1"),
		entry: cacheEntry{V: cacheVersion, Name: name, Repo: r.RepoID, Key: key, At: r.now()},
		key:   r.CacheKey,
	}
	if ensurePrivateDir(c.dir) != nil {
		return nil
	}
	old, status := readEntry(c.dir, name, r.RepoID, r.CacheKey)
	if rebuild && status == entryHit && old.Key != key {
		c.changed = true
	}
	if status == entryHit && old.Key == key && json.Unmarshal([]byte(old.Prefixes), &c.saved) == nil && len(c.saved) <= maxJourneyPrefixes {
		for _, prefix := range c.saved {
			if !prefix.Result.valid() {
				c.saved = nil
				break
			}
		}
	} else {
		c.saved = nil
	}
	c.persisted = len(c.saved) > 0
	return c
}

func (c *checkpoint) restore(index int, b branch) ([]observation, []uint16, bool) {
	if c == nil || index >= len(c.saved) {
		return nil, nil, false
	}
	prefix := c.saved[index]
	if !slices.Equal(prefix.Path, b.path) {
		c.saved = c.saved[:index]
		return nil, nil, false
	}
	return append(slices.Clone(b.before), prefix.Result), prefix.Deliveries, true
}

// Write after each validated prefix so even a killed process leaves an atomic
// checkpoint. A reported block is evidence. Missing output leaves a hole.
func (c *checkpoint) save(index int, path []string, o observation, deliveries []uint16) {
	if c == nil || index != len(c.saved) || index >= maxJourneyPrefixes {
		return
	}
	c.saved = append(c.saved, savedPrefix{Path: path, Result: o, Deliveries: deliveries})
	data, err := json.Marshal(c.saved)
	if err != nil {
		return
	}
	c.entry.Prefixes = string(data)
	if writeEntry(c.dir, c.entry, c.key) == nil {
		c.persisted = true
	}
}

func (c *checkpoint) clear() {
	if c != nil {
		forgetEntry(c.dir, c.entry.Name)
	}
}

func afterService(anchor string, r Result) string {
	// A terminal failure with complete observations can be reproduced.
	// An adapter exit, interrupted call or missing evidence cannot.
	completeFailure := r.Verdict == VerdictFail && r.Journey != nil && r.Journey.Completed > 0 && r.Journey.Interrupted == 0 && r.Journey.Pending == 0
	if r.Verdict != VerdictPass && !completeFailure {
		return ""
	}
	data, err := json.Marshal([]any{anchor, r.Name, r.Verdict, r.Command, r.Service, r.ImageDigest, r.Timeline})
	if err != nil {
		return ""
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

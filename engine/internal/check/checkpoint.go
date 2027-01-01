package check

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
)

// At most four full batches can contribute to one report. Rebuild the
// pending queue in order, including completed siblings. Only
// unfinished runs can leave a checkpoint and every new call checks its
// entire ancestry before contributing fresh evidence.
const maxJourneyPrefixes = 4 * maxPrefixes

type savedPrefix struct {
	Path       []string
	Exit       int `json:",omitempty"`
	Result     observation
	Deliveries []uint16
}

type checkpoint struct {
	dir         string
	entry       cacheEntry
	key         []byte
	saved       []savedPrefix
	persisted   bool
	writeFailed bool
	storage     *runStorage
	nested      bool
	changed     bool
}

func (r *Runner) checkpoint(s Spec, files []inputFile, plan Plan) *checkpoint {
	// A service always executes again, even when saved passes are disabled.
	// The checkpoint can only require matching evidence before new work.
	rebuild := s.Service != "" && plan.DecisionRun != "" && plan.RebuildFrom != ""
	if !r.ReadCache || !r.cacheOn() || s.Image != "" || r.envRefusal(s) != "" || !rebuild && (r.NoCache || len(s.Inputs) == 0 || s.Service != "") {
		return nil
	}
	key := cacheKey(s, files, "journey-turns-v5", r.envPrints(s))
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
	if plan.DecisionRun != "" && s.Service == "" {
		c.dir = r.localRecordingDir(plan.DecisionRun, name)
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
			if prefix.Exit < 0 || prefix.Exit == 0 && !prefix.Result.valid() {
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
func (c *checkpoint) save(index int, prefix savedPrefix) {
	if c == nil || index != len(c.saved) || index >= maxJourneyPrefixes {
		return
	}
	c.saved = append(c.saved, prefix)
	data, err := json.Marshal(c.saved)
	if err != nil || c.nested && len(data) > maxSubpartBytes {
		c.writeFailed = true
		return
	}
	c.entry.Prefixes = string(data)
	c.writeFailed = c.write(c.entry) != nil
	if !c.writeFailed {
		c.persisted = true
	}
}

// Cancellation can race a replacement or removal. Check what the next
// invocation can actually read, not just what this process tried to save.
func (c *checkpoint) savedPrefixes() int {
	if c == nil || !c.persisted || c.changed || c.writeFailed || len(c.saved) == 0 || len(c.saved) >= maxJourneyPrefixes {
		return 0
	}
	old, status := readEntry(c.dir, c.entry.Name, c.entry.Repo, c.key)
	if status != entryHit || old.Key != c.entry.Key {
		return 0
	}
	data, err := json.Marshal(c.saved)
	if err != nil || old.Prefixes != string(data) {
		return 0
	}
	return len(c.saved)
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

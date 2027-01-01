package check

import (
	"encoding/json"
	"path/filepath"
	"slices"
)

// A checkpoint records the initial stretch of branching decisions, never
// terminal evidence. A child must reproduce its entire ancestry before
// its own result counts. Keep a separate namespace from passing checks.
type checkpoint struct {
	dir   string
	entry cacheEntry
	key   []byte
	saved []observation
}

func (r *Runner) checkpoint(s Spec, files []inputFile) *checkpoint {
	if !r.ReadCache || r.NoCache || !r.cacheOn() || len(s.Inputs) == 0 || s.Service != "" || s.Image != "" || r.envRefusal(s) != "" {
		return nil
	}
	key := cacheKey(s, files, "", r.envPrints(s))
	c := &checkpoint{
		dir:   filepath.Join(r.CacheDir, "journey-v1"),
		entry: cacheEntry{V: cacheVersion, Name: s.Name, Repo: r.RepoID, Key: key, At: r.now()},
		key:   r.CacheKey,
	}
	if ensurePrivateDir(c.dir) != nil {
		return nil
	}
	old, status := readEntry(c.dir, s.Name, r.RepoID, r.CacheKey)
	if status == entryHit && old.Key == key && json.Unmarshal([]byte(old.Prefixes), &c.saved) == nil && len(c.saved) < maxPrefixes {
		for _, o := range c.saved {
			if !o.valid() || o.Verdict != "" {
				c.saved = nil
				break
			}
		}
	} else {
		c.saved = nil
	}
	return c
}

func (c *checkpoint) restore(index int, b branch) ([]observation, bool) {
	if c == nil || index >= len(c.saved) {
		return nil, false
	}
	return append(slices.Clone(b.before), c.saved[index]), true
}

// Write after each expansion so even a killed process leaves an atomic
// checkpoint. Once a branch ends, further calls must run normally.
func (c *checkpoint) expand(o observation) {
	if c == nil || len(c.saved) >= maxPrefixes-1 {
		return
	}
	c.saved = append(c.saved, o)
	data, err := json.Marshal(c.saved)
	if err != nil {
		return
	}
	c.entry.Prefixes = string(data)
	_ = writeEntry(c.dir, c.entry, c.key)
}

func (c *checkpoint) clear() {
	if c != nil {
		forgetEntry(c.dir, c.entry.Name)
	}
}

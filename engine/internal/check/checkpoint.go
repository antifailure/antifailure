package check

import (
	"encoding/json"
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
}

func (r *Runner) checkpoint(s Spec, files []inputFile, decision string) *checkpoint {
	if !r.ReadCache || r.NoCache || !r.cacheOn() || len(s.Inputs) == 0 || s.Service != "" || s.Image != "" || r.envRefusal(s) != "" {
		return nil
	}
	key := cacheKey(s, files, "journey-bfs-v3", r.envPrints(s))
	name := s.Name
	if decision != "" {
		name = "decision:" + decision + ":" + name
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

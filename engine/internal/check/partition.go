package check

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// JourneySplit identifies an authenticated, local stop, not a file of commands.
// Each waiting prefix owns its entire subtree. Group adjacent prefixes without
// running any of them or enumerating descendants.
type JourneySplit struct {
	ID    string `json:"id"`
	Parts int    `json:"parts"`
}

// JourneyPart is one explicit selection. Parent counts, local counts and
// sibling receipts are separate; a part never certifies a full recording.
type JourneyPart struct {
	Child           *JourneyPart   `json:"child,omitempty"`
	ID              string         `json:"id"`
	Number          int            `json:"number"`
	Parts           int            `json:"parts"`
	Seeds           int            `json:"seeds"`
	Parent          *JourneyCounts `json:"parent"`
	ParentVerdict   string         `json:"parentVerdict"`
	FirstDifference string         `json:"firstDifference,omitempty"`
	FailedParts     []int          `json:"failedParts,omitempty"`
	FinishedParts   int            `json:"finishedParts"`
	Warning         string         `json:"warning,omitempty"`
}

func (c *checkpoint) split(waiting int) *JourneySplit {
	if c == nil || !c.persisted || len(c.saved) != maxJourneyPrefixes || waiting == 0 {
		return nil
	}
	// A failed write must not advertise an in-memory frontier as resumable.
	old, status := readEntry(c.dir, c.entry.Name, c.entry.Repo, c.key)
	data, err := json.Marshal(c.saved)
	if status != entryHit || old.Key != c.entry.Key || err != nil || string(data) != old.Prefixes {
		return nil
	}
	return &JourneySplit{ID: fmt.Sprintf("%x", sha256.Sum256([]byte(old.MAC))), Parts: (waiting + maxPrefixes - 1) / maxPrefixes}
}

func (p *JourneyPart) name(n int) string { return fmt.Sprintf("part:%s:%d", p.ID, n) }

func (p *JourneyPart) selectQueue(c *checkpoint, queue []branch) (*checkpoint, []branch, error) {
	split := c.split(len(queue))
	if split == nil || p.ID != split.ID || p.Number < 1 || p.Number > split.Parts {
		return nil, nil, fmt.Errorf("invalid journey part or changed checkpoint")
	}
	p.Parts = split.Parts
	start := (p.Number - 1) * maxPrefixes
	seeds := slices.Clone(queue[start:min(start+maxPrefixes, len(queue))])
	p.Seeds = len(seeds)
	for i := range seeds {
		seeds[i].turn = 0
	}
	child := &checkpoint{storage: c.storage, dir: c.dir, key: c.key, entry: c.entry}
	child.entry.Name = p.name(p.Number)
	child.entry.Prefixes = ""
	old, status := readEntry(child.dir, child.entry.Name, child.entry.Repo, child.key)
	if status != entryMiss {
		if status != entryHit || old.Key != child.entry.Key || json.Unmarshal([]byte(old.Prefixes), &child.saved) != nil || len(child.saved) > maxJourneyPrefixes {
			return nil, nil, fmt.Errorf("invalid journey part checkpoint")
		}
		child.persisted = true
	}
	receipt, status := readEntry(child.dir, child.entry.Name+":status", child.entry.Repo, child.key)
	if status != entryMiss {
		_, count, _ := strings.Cut(receipt.Prefixes, ":")
		n, err := strconv.Atoi(count)
		if status != entryHit || receipt.Key != child.entry.Key || err != nil || n > len(child.saved) {
			return nil, nil, fmt.Errorf("journey part progress is missing or stale")
		}
	}
	return child, seeds, nil
}

// Signed, small receipts are only evidence of earlier outcomes, never a
// reason to skip a call or clear a failure. Missing receipts give no credit.
func (p *JourneyPart) report(c *checkpoint, result Result, persist bool) {
	if persist {
		receipt := c.entry
		receipt.Name = p.name(p.Number) + ":status"
		receipt.Prefixes = result.Verdict
		if old, status := readEntry(c.dir, receipt.Name, c.entry.Repo, c.key); status == entryHit && strings.HasPrefix(old.Prefixes, VerdictFail) {
			receipt.Prefixes = VerdictFail
		}
		if result.Journey.Pending == 0 && result.Journey.Interrupted == 0 && p.Warning == "" {
			receipt.Prefixes += "-finished"
		}
		receipt.Prefixes += ":" + strconv.Itoa(len(c.saved))
		if c.write(receipt) != nil {
			p.Warning = "Could not retain this part's result."
		}
	}
	for i := 1; i <= p.Parts; i++ {
		e, status := readEntry(c.dir, p.name(i)+":status", c.entry.Repo, c.key)
		if status != entryHit || e.Key != c.entry.Key {
			continue
		}
		state, _, _ := strings.Cut(e.Prefixes, ":")
		verdict, finished, _ := strings.Cut(state, "-")
		if verdict == VerdictFail {
			p.FailedParts = append(p.FailedParts, i)
		}
		if finished == "finished" {
			p.FinishedParts++
		}
	}
}

// Only the selected subpart writes files. Reuse a single signed call marker,
// checkpoint and receipt. Never replay a call whose outcome is uncertain.
const maxSubpartBytes = 4 << 20

func (c *checkpoint) uncertain() bool {
	marker, status := readEntry(c.dir, c.entry.Name+":call", c.entry.Repo, c.key)
	if status == entryMiss {
		return len(c.saved) != 0
	}
	index, err := strconv.Atoi(marker.Prefixes)
	return status != entryHit || marker.Key != c.entry.Key || err != nil || index != len(c.saved)-1
}

func (c *checkpoint) beginCall(index int) bool {
	if c.writeFailed || index != len(c.saved) {
		return false
	}
	marker := c.entry
	marker.Name += ":call"
	marker.Prefixes = strconv.Itoa(index)
	return c.write(marker) == nil
}

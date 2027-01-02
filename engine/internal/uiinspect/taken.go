package uiinspect

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A wrong answer the application used to refuse.
//
// The runner types wrong answers into the forms of a change and sends back those that
// were taken. Many forms rightly take anything, so none of them is a finding. One
// becomes a finding here, when the version before the change was seen to refuse it. In
// every other case nothing is said, in any report: no answer is no problem and no gap.

// NoLongerRefused is the kind of that finding.
const NoLongerRefused = "no_longer_refused"

// decoded reads one finding, and is false for one this engine cannot read.
func decoded(raw json.RawMessage) (Finding, bool) {
	var f Finding
	if err := json.Unmarshal(raw, &f); err != nil || f.Kind == "" {
		return Finding{}, false
	}
	var q struct {
		Ask  json.RawMessage `json:"ask"`
		Same string          `json:"same"`
	}
	_ = json.Unmarshal(raw, &q)
	f = scrubbed(f)
	f.Ask, f.Same = q.Ask, q.Same
	return f, true
}

// takenOf reads them. One that cannot be read is left out without a word, because it
// would have been a question and not a finding.
func takenOf(raw json.RawMessage) []Finding {
	var doc struct {
		Taken []json.RawMessage `json:"taken"`
	}
	if json.Unmarshal(raw, &doc) != nil {
		return nil
	}
	var out []Finding
	for _, r := range doc.Taken {
		if f, ok := decoded(r); ok && f.Kind == NoLongerRefused && len(f.Ask) > 0 {
			out = append(out, f)
		}
	}
	return out
}

// Takable is the place in r.Taken of each one that would stop the change if the
// version before it refused it.
func Takable(r *Report, cfg *schema.UI, policy report.Policy) []int {
	if r == nil || r.Verdict != "pass" && r.Verdict != "fail" || r.NoChange || policy.UI != report.LevelFail {
		return nil
	}
	var out []int
	for i, f := range r.Taken {
		if kept, _ := Ignored([]Finding{f}, ignoreRules(cfg)); len(kept) > 0 {
			out = append(out, i)
		}
	}
	return out
}

var counted = regexp.MustCompile(`^(\d+) defects? and `)

// WasRefused makes a finding of one the version before the change was seen to refuse, and
// does nothing with any other answer.
func (r *Report) WasRefused(i int, a Answer) {
	if a.Before != BeforeNotSeen || i < 0 || i >= len(r.Taken) {
		return
	}
	f := r.Taken[i]
	f.Before = &a
	r.Findings = append(r.Findings, f)
	r.Verdict = "fail"
	// The runner counted before it could know of this one.
	r.Detail = counted.ReplaceAllStringFunc(r.Detail, func(s string) string {
		n, _ := strconv.Atoi(counted.FindStringSubmatch(s)[1])
		if n == 0 {
			return "1 defect and "
		}
		return fmt.Sprintf("%d defects and ", n+1)
	})
}

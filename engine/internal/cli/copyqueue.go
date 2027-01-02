package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/replay"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Bound new copies per invocation, not the number of distinct branches.
const copyBatch = 2

type copyProgress struct {
	Started    int                  `json:"started"`
	Resumed    int                  `json:"resumed"`
	Completed  int                  `json:"completed"`
	Pending    int                  `json:"pending"`
	Next       string               `json:"next,omitempty"`
	Results    []journeyFile        `json:"results,omitempty"`
	Unverified *check.CompletedPath `json:"unverified,omitempty"`
}

type copyStore interface {
	ResumeCopies(string) []byte
	SaveCopies(string, []byte) bool
}

func (p *copyProgress) run(paths []check.CompletedPath, store copyStore, key, adapter string, opts CheckOptions, m *schema.Manifest, confirm func(*journeyFile) error) {
	var saved []journeyFile
	if key != "" && json.Unmarshal(store.ResumeCopies(key), &saved) == nil && len(saved) < len(paths) {
		for i, record := range saved {
			if !record.validCopy(m, opts, adapter) || !sameEnding(record.Path, paths[i]) {
				break
			}
			p.Results = append(p.Results, record)
		}
	}
	p.Resumed = len(p.Results)
	p.Next = "Repeat the same command to check the next routes on fresh copies."
	for _, path := range paths[p.Resumed:] {
		if key != "" && p.Started == copyBatch {
			break
		}
		record := journeyFile{Scope: pathID(opts.Scope), Check: pathID(adapter), Path: path}
		if !path.Valid() {
			p.Next = "Cannot replay this service ending. Split the journey into smaller paths."
			break
		}
		p.Started++
		if confirm(&record) != nil || !record.validCopy(m, opts, adapter) {
			p.Unverified = &path
			p.Next = "Could not verify the next route on a fresh copy. Repeat to retry it."
			break
		}
		p.Results = append(p.Results, record)
		if key != "" && len(p.Results) < len(paths) {
			body, err := json.Marshal(p.Results)
			if err != nil || len(body) > replay.MaxBytes || !store.SaveCopies(key, body) {
				p.Next = "No usable copy checkpoint. Enable the local cache on a stable checkout or split the journey."
			}
		}
	}
	p.Completed = len(p.Results)
	p.Pending = len(paths) - p.Completed
	if p.Pending == 0 {
		p.Next = ""
	}
}

func sameEnding(a, b check.CompletedPath) bool {
	return slices.Equal(a.Actions, b.Actions) && slices.Equal(a.Observations, b.Observations) && a.Verdict == b.Verdict
}

func copyDifference(before, after []journeyFile) string {
	for i := range min(len(before), len(after)) {
		a, b := before[i], after[i]
		if !sameEnding(a.Path, b.Path) || a.Copy == nil || b.Copy == nil || a.Check != b.Check {
			return fmt.Sprintf("isolated route %d changed", i+1)
		}
		if !slices.Equal(a.Copy.Browser, b.Copy.Browser) || a.Copy.Anchor != b.Copy.Anchor {
			return fmt.Sprintf("isolated route %d: browser or expected write changed", i+1)
		}
		if a.Copy.Change != b.Copy.Change || a.Copy.Setup != b.Copy.Setup {
			return fmt.Sprintf("isolated route %d: setup or change moved", i+1)
		}
		if a.Copy.Decisions != b.Copy.Decisions || a.Copy.Verdict != b.Copy.Verdict || !slices.Equal(a.Copy.Notifications, b.Copy.Notifications) {
			return fmt.Sprintf("isolated route %d: %s", i+1, copiedDifference(a.Copy.Notifications, b.Copy.Notifications))
		}
	}
	if len(before) != len(after) {
		return fmt.Sprintf("isolated route count changed: expected %d, got %d", len(before), len(after))
	}
	return ""
}

func (p *copyProgress) apply(got *decisionFile) {
	got.Routes = p.Results
	if slices.ContainsFunc(p.Results, func(f journeyFile) bool { return f.Copy.Verdict == report.VerdictFail }) {
		got.Verdict = report.VerdictFail
	} else if p.Pending > 0 && got.Verdict != report.VerdictFail {
		got.Verdict = report.VerdictBlocked
	}
}

func routeFingerprint(ctx context.Context, root string) string {
	tree, err := change.Fingerprint(ctx, root)
	if err != nil {
		return ""
	}
	return tree
}

// A missing worker is a recorded observation, not more service exploration.
func blockedDelivery(results []check.Result) bool {
	for i, result := range results {
		if i > 0 && result.Verdict == check.VerdictBlocked {
			return true
		}
	}
	return false
}

// The ordinary run keeps its full plan (including policy and migration
// checks). Only the isolated confirmations use the narrower replay plan.
func deliveryPlan(m *schema.Manifest, plan checkPlan, opts checkOptions) (checkPlan, string) {
	if opts.decisions != nil || !plan.App || len(m.Checks) < 2 || opts.command == "af test" && opts.branch != "" {
		return checkPlan{}, ""
	}
	scope := "app"
	if plan.Feature != "" {
		scope = plan.Scope
	}
	isolated, err := decisionPlan(m, CheckOptions{Scope: scope})
	if err != nil || len(isolated.Only) < 3 || len(plan.Only) > 0 && !slices.Equal(plan.Only, isolated.Only) {
		return checkPlan{}, ""
	}
	for _, name := range isolated.Only[1:] {
		if plan.Checks != nil && !slices.Contains(plan.Checks, name) {
			return checkPlan{}, ""
		}
	}
	adapter, err := selectedAdapter(m, isolated)
	if err != nil {
		return checkPlan{}, ""
	}
	return isolated, adapter
}

func (p copyProgress) checks() []check.Result {
	var results []check.Result
	for i, route := range p.Results {
		result := check.Result{Name: fmt.Sprintf("isolated route %d", i+1), Verdict: check.VerdictPass, Detail: "Verified on a fresh copy"}
		if route.Copy.Verdict == report.VerdictFail {
			result.Verdict = check.VerdictFail
			result.Detail = "Failed on a fresh copy"
			for _, label := range route.Copy.Notifications {
				if label == "wrong recipient" {
					result.Detail = "Notification delivered to the wrong recipient on a fresh copy"
					break
				}
			}
		}
		results = append(results, result)
	}
	if p.Pending > 0 {
		results = append(results, check.Result{Name: "isolated routes", Verdict: check.VerdictBlocked,
			Detail: fmt.Sprintf("%d routes could not be verified on fresh copies", p.Pending)})
	}
	return results
}

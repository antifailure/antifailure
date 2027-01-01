package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/replay"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const copiedFormat = "copied-journey-v1"

type copyResult struct {
	Decisions     string   `json:"decisions"`
	Verdict       string   `json:"verdict"`
	Notifications []string `json:"notifications,omitempty"`
	source        string
}

type copyEvidence struct {
	copyResult
	Attempts int      `json:"attempts"`
	Browser  []string `json:"browser"`
	Anchor   string   `json:"anchor"`
	Change   string   `json:"change,omitempty"`
	Setup    string   `json:"setup"`
}

func setupID(m *schema.Manifest) string {
	body, err := json.Marshal(m)
	if err != nil {
		return ""
	}
	return pathID(string(body))
}

var evidenceDigest = regexp.MustCompile("^" + digest + "$")
var copiedNotification = regexp.MustCompile("^" + notificationLabels + "$")

func (f journeyFile) validCopy(m *schema.Manifest, opts CheckOptions, adapter string) bool {
	return f.validRoute(opts, adapter) && f.Copy.Setup == setupID(m)
}

// Full replay compares historical evidence without executing it. Resuming
// or replaying an individual path additionally requires the original setup.
func (f journeyFile) validRoute(opts CheckOptions, adapter string) bool {
	c := f.Copy
	return f.Format == copiedFormat && f.Check == pathID(adapter) && f.Scope == pathID(opts.Scope) &&
		f.Path.Valid() && c != nil && c.Attempts == opts.Attempts && evidenceDigest.MatchString(c.Setup) && (c.Change == "" || evidenceDigest.MatchString(c.Change)) &&
		validBrowser(c.Browser) && strings.HasPrefix(c.Browser[0], "task ") &&
		evidenceDigest.MatchString(c.Anchor) && evidenceDigest.MatchString(c.Decisions) &&
		!slices.ContainsFunc(c.Notifications, func(s string) bool { return !copiedNotification.MatchString(s) }) &&
		(c.Verdict == report.VerdictFail || c.Verdict == report.VerdictPass && f.Path.Verdict == check.VerdictPass)
}

// The full run's final delivery checks may have inspected a sibling. Record
// their evidence on a separate copy of just the chosen path instead.
func (f *journeyFile) confirmCopy(ctx context.Context, e *Env, root string, m *schema.Manifest, plan checkPlan, opts CheckOptions, full *checked) error {
	anchor := browserAnchor(full.Test)
	setup := setupID(m)
	if anchor == "" || !copyDataPresent(full, m) || setup == "" {
		return replayError(fmt.Errorf("path unverified: missing browser or database evidence"))
	}
	target, err := decisionTarget(root, m, e)
	if err != nil {
		return err
	}
	f.Format = copiedFormat
	f.Copy = &copyEvidence{Attempts: opts.Attempts, Browser: full.Test.PathEvents, Anchor: anchor, Setup: setup, Change: plan.pathChange}
	selection, result, err := f.runCopy(ctx, e, target, m, plan, opts)
	if err != nil {
		return err
	}
	if !selection.Matched || selection.Difference != "" {
		return replayError(fmt.Errorf("path unverified: could not repeat the selected ending on a fresh copy"))
	}
	f.Copy.copyResult = result
	return nil
}

func replayCopiedJourney(ctx context.Context, e *Env, target checkTarget, m *schema.Manifest, plan checkPlan, opts CheckOptions, adapter, file string) error {
	body, err := readReplayFile(file)
	if err != nil {
		return replayError(err)
	}
	var saved journeyFile
	if replay.Decode(body, &saved) != nil || !saved.validCopy(m, opts, adapter) || saved.Copy.Change != plan.pathChange {
		return replayError(fmt.Errorf("path unverified: expected a completed copied journey for this manifest, scope, change and attempt count"))
	}
	selection, result, err := saved.runCopy(ctx, e, target, m, plan, opts)
	if err != nil {
		return err
	}
	if selection.Matched && selection.Difference == "" && (result.Decisions != saved.Copy.Decisions || result.Verdict != saved.Copy.Verdict || !slices.Equal(result.Notifications, saved.Copy.Notifications)) {
		selection.Difference = copiedDifference(saved.Copy.Notifications, result.Notifications)
		if result.Verdict == report.VerdictPass {
			result.Verdict = report.VerdictUnverified
		}
	}
	return journeyResult(e, saved, selection, result)
}

// The combined digest cannot establish which change came first. Report
// an observed notification difference alongside the overall comparison.
func copiedDifference(before, after []string) string {
	const changed = "copied task, data or delivery evidence changed"
	if len(before) != len(after) {
		return changed + ". The number of notification observations changed"
	}
	for i, label := range before {
		if label != after[i] {
			return fmt.Sprintf("%s. Observed notification %d: expected %s, got %s", changed, i+1, label, after[i])
		}
	}
	return changed
}

func (f journeyFile) runCopy(ctx context.Context, e *Env, target checkTarget, m *schema.Manifest, plan checkPlan, opts CheckOptions) (*check.PathSelection, copyResult, error) {
	selection := &check.PathSelection{Expected: &f.Path}
	plan.decisionRun = ""
	plan.pathSelection, plan.pathAnchor = selection, f.Copy.Anchor
	out := driveDecisions(ctx, e, target, m, plan, opts, &env.DecisionPath{Expected: f.Copy.Browser})
	if err := couldNotCheck(out); err != nil {
		return nil, copyResult{}, err
	}
	if plan.pathChange != "" {
		current, _, err := copiedChange(ctx, plan.pathRoot, m)
		if err != nil || current != plan.pathChange {
			return nil, copyResult{}, replayError(fmt.Errorf("path unverified: change or baseline moved during the run"))
		}
	}
	got, err := decisionRecord(out, opts.Attempts)
	if err != nil {
		return nil, copyResult{}, replayError(err)
	}
	got.Migration = out.recordedMigration(m)
	result := copyResult{Verdict: report.VerdictUnverified, source: out.Run.EvidenceSource()}
	for _, step := range got.Follow {
		if label := notificationObservation(step.Why); label != "" && label != "counts only" {
			result.Notifications = append(result.Notifications, label)
		}
	}
	if slices.ContainsFunc(out.Checks, func(r check.Result) bool { return r.Verdict == check.VerdictFail }) {
		got.Verdict = report.VerdictFail
	}
	if !selection.Matched {
		if got.Verdict == report.VerdictFail {
			result.Verdict = got.Verdict
		}
		return selection, result, nil
	}
	if !copyDataPresent(out, m) || !verifiedCopy(out, got) {
		return nil, copyResult{}, replayError(fmt.Errorf("path unverified: incomplete task, data or service check evidence"))
	}
	body, err := json.Marshal(got)
	if err != nil || len(body) > replay.MaxBytes {
		return nil, copyResult{}, replayError(fmt.Errorf("decision file exceeds the size limit"))
	}
	result.Decisions, result.Verdict = pathID(string(body)), got.Verdict
	return selection, result, nil
}

func copyDataPresent(out *checked, m *schema.Manifest) bool {
	r := out.Test
	if r == nil || len(out.Plan.Only) == 0 || len(r.Results) != 1 || r.Results[0].Workflow != out.Plan.Only[0] {
		return false
	}
	for _, rule := range m.Invariants {
		if rule.MustHappen {
			if (out.Plan.Feature == "" || env.InFeature(rule.Name, out.Plan.Feature)) && !slices.ContainsFunc(r.MustHappen, func(w env.MustHappenResult) bool {
				return w.Name == rule.Name && evidenceDigest.MatchString(w.Evidence.Definition) &&
					evidenceDigest.MatchString(w.Evidence.Before) && evidenceDigest.MatchString(w.Evidence.Observed)
			}) {
				return false
			}
		} else if !slices.ContainsFunc(r.Invariants, func(i env.InvariantResult) bool {
			return i.Name == rule.Name && i.Error == "" && i.WatchError == ""
		}) {
			return false
		}
	}
	return true
}

func verifiedCopy(out *checked, got decisionFile) bool {
	if got.Migration == "incomplete" || len(out.Checks) == 0 || len(out.Checks) != len(out.Plan.Only)-1 {
		return false
	}
	for i, c := range out.Checks {
		if c.Name != out.Plan.Only[i+1] || c.Verdict != check.VerdictPass && c.Verdict != check.VerdictFail {
			return false
		}
		if i > 0 && (!c.DirectOutbox || len(c.Timeline) == 0) {
			return false
		}
	}
	return (got.Verdict == report.VerdictPass || got.Verdict == report.VerdictFail) &&
		!got.hasSampledWrites() && got.incompleteWrites(got) == ""
}

package cli

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/replay"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

type journeyOptions struct {
	save, read, part string
	number           int
}

// A single path is neither a continuation nor a full decision file.
type journeyFile struct {
	Format string              `json:"format"`
	Scope  string              `json:"scope"`
	Check  string              `json:"check"`
	Copy   *copyEvidence       `json:"copy,omitempty"`
	Path   check.CompletedPath `json:"path"`
}

func selectedAdapter(m *schema.Manifest, plan checkPlan) (string, error) {
	var selected []schema.Check
	for _, c := range m.Checks {
		if plan.Checks == nil || slices.Contains(plan.Checks, c.Name) {
			selected = append(selected, c)
		}
	}
	if len(selected) == 0 || !check.IsJourney(selected[0].Args) || check.FollowsOutbox(selected[0].Args) {
		return "", fmt.Errorf("select a journey before any delivery checks")
	}
	if m.ChecksOnly() {
		if len(selected) != 1 {
			return "", fmt.Errorf("select exactly one local journey check with --scope app or --scope feature:NAME")
		}
		return selected[0].Name, nil
	}
	supported := plan.Scope == "app" || plan.Feature != "" || plan.Scope == "change" && evidenceDigest.MatchString(plan.pathChange)
	if !supported || len(plan.Only) != len(selected)+1 ||
		!slices.ContainsFunc(m.Workflows, func(w schema.Workflow) bool {
			return w.Name == plan.Only[0] && w.Surface == schema.SurfaceWeb
		}) {
		return "", fmt.Errorf("select exactly one web task in this scope")
	}
	service := selected[0].Service
	for _, c := range selected[1:] {
		if c.Service != service || !check.FollowsOutbox(c.Args) || m.Database == nil || m.Database.Provider != schema.DBDocker {
			return "", fmt.Errorf("select one service journey followed only by its local PostgreSQL delivery checks")
		}
	}
	for _, c := range m.Checks {
		if c.Service == service && check.FollowsOutbox(c.Args) && !slices.Contains(plan.Checks, c.Name) {
			return "", fmt.Errorf("include all delivery checks for the selected service")
		}
	}
	return selected[0].Name, nil
}

func replayJourney(ctx context.Context, e *Env, o *env.Orchestrator, name, scope, file string) error {
	data, err := readReplayFile(file)
	if err != nil {
		return replayError(err)
	}
	var saved journeyFile
	if replay.Decode(data, &saved) != nil || saved.Copy != nil || saved.Format != "single-journey-v1" || saved.Check != pathID(name) || saved.Scope != pathID(scope) || !saved.Path.Valid() {
		return replayError(fmt.Errorf("expected a completed journey for this scope and check"))
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	selection := &check.PathSelection{Expected: &saved.Path}
	results, err := o.RunPlannedChecks(ctx, []string{name}, check.Plan{Path: selection})
	if err != nil {
		return err
	}
	if len(results) != 1 {
		return replayError(fmt.Errorf("no journey ran"))
	}
	return journeyResult(e, saved, selection, copyResult{})
}

func journeyResult(e *Env, saved journeyFile, selection *check.PathSelection, result copyResult) error {
	summary := map[string]any{"coverage": "one path only", "comparison": "Path matches", "pathVerdict": saved.Path.Verdict}
	message := "Path matches. Path result: " + saved.Path.Verdict
	var exit error
	switch {
	case selection.Difference != "":
		summary["comparison"] = "different"
		summary["firstDifference"] = selection.Difference
		delete(summary, "pathVerdict")
		message = "First difference: " + selection.Difference
		exit = replayExit(&replay.Report{Verdict: "FAIL"})
	case !selection.Matched:
		summary["comparison"] = "unfinished"
		delete(summary, "pathVerdict")
		message = "Path interrupted before completion"
		exit = silent(aferrors.Coded(aferrors.AFAGT007, "detail", message))
	case saved.Path.Verdict == check.VerdictFail || result.Verdict == check.VerdictFail:
		exit = replayExit(&replay.Report{Verdict: "FAIL"})
	}
	if result.Verdict != "" {
		summary["verdict"] = result.Verdict
		message += ". Isolated copy result: " + result.Verdict
		if len(result.Notifications) > 0 {
			summary["notifications"] = result.Notifications
			message += ". Stored notification checks: " + strings.Join(result.Notifications, ", ")
		}
		if result.source != "" {
			summary["evidenceSource"] = result.source
			message += ". " + strings.TrimSuffix(result.source, ".")
		}
	}
	if e.Out.Format == FormatJSON {
		if err := e.Out.JSON(summary); err != nil {
			return err
		}
	} else {
		e.Out.Printf("%s. One path only, not a full run.\n", message)
	}
	return exit
}

package cli

import (
	"context"
	"fmt"
	"slices"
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
	Path   check.CompletedPath `json:"path"`
}

func selectedAdapter(m *schema.Manifest, plan checkPlan) (string, error) {
	var selected []schema.Check
	for _, c := range m.Checks {
		if plan.Checks == nil || slices.Contains(plan.Checks, c.Name) {
			selected = append(selected, c)
		}
	}
	if !m.ChecksOnly() || len(selected) != 1 || check.FollowsOutbox(selected[0].Args) {
		return "", fmt.Errorf("select exactly one local journey check with --scope app or --scope feature:NAME")
	}
	return selected[0].Name, nil
}

func replayJourney(ctx context.Context, e *Env, o *env.Orchestrator, name, scope, file string) error {
	data, err := readReplayFile(file)
	if err != nil {
		return replayError(err)
	}
	var saved journeyFile
	if replay.Decode(data, &saved) != nil || saved.Format != "single-journey-v1" || saved.Check != pathID(name) || saved.Scope != pathID(scope) || !saved.Path.Valid() {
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
	case saved.Path.Verdict == check.VerdictFail:
		exit = replayExit(&replay.Report{Verdict: "FAIL"})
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

package cli

import (
	"errors"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestRunLoopObservations(t *testing.T) {
	for _, scope := range []string{"change", "app", "feature:order"} {
		t.Run(scope, func(t *testing.T) {
			m := &schema.Manifest{
				Workflows: []schema.Workflow{{Name: "order"}},
				Checks:    []schema.Check{{Name: "order-write", Inputs: []string{"app"}}},
			}
			p := checkPlan{App: true, Scope: scope, Masking: true, Migration: true, AutomaticLoad: true, Faults: true}
			if scope == "feature:order" {
				p = checkPlan{App: true, Scope: scope, Feature: "order", Only: []string{"order"}}
			}
			tree := runTree{p, &report.Run{Declared: 1}, m}
			var out checked
			var loop phaseLoop
			var phases []runPhase
			for phase := range tree.phases(&out, &loop, true) {
				phases = append(phases, phase)
				switch phase {
				case driveWorkflows:
					out.Test = &env.TestReport{Failed: 1}
				case runCommands:
					out.Checks = []check.Result{{Verdict: check.VerdictFail}}
				}
			}
			if p.Feature != "" {
				require.Equal(t, []runPhase{prepareCopy, prepareObservations, readInitialPages, driveWorkflows, discardCachedChecks, runCommands, collectQueries, joinMeasurements, collectEvidence, finishRun}, phases)
			} else {
				require.Equal(t, []runPhase{inspectFiles, prepareCopy, prepareObservations, verifyInitialData, readInitialPages, driveWorkflows, discardCachedChecks, runCommands, joinMeasurements, inspectDatabase, compareCopies, injectFaults, compareTraffic, collectEvidence, finishRun}, phases)
				require.Contains(t, loop.skipTraffic, "task failed")
			}
		})
	}
}

func TestRunLoopSetupBranches(t *testing.T) {
	tree := runTree{checkPlan{}, &report.Run{}, &schema.Manifest{Checks: []schema.Check{{Name: "one"}}}}
	require.Equal(t, []runPhase{inspectFiles, hostChecks, finishRun}, slices.Collect(tree.phases(&checked{}, &phaseLoop{}, true)))
	tree.plan.App = true
	tree.manifest.Workflows = []schema.Workflow{{Name: "pay"}}
	var out checked
	var phases []runPhase
	for phase := range tree.phases(&out, &phaseLoop{}, true) {
		phases = append(phases, phase)
		if phase == prepareCopy {
			out.UpErr = errors.New("start failed")
		}
	}
	require.Equal(t, []runPhase{inspectFiles, prepareCopy, finishRun}, phases)
}

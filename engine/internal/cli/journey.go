package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A filename or directory can prioritize a journey but never exclude a consumer.
func affectedJourneys(profile *change.Profile, manifest *schema.Manifest, prefix string) []string {
	if profile == nil || profile.Truncated {
		return nil
	}
	parts := map[string]bool{}
	paths := map[string]bool{}
	dependencies := map[string][]string{}
	var queue []string
	consumers := map[string][]string{}
	for _, svc := range manifest.Services {
		dependencies[svc.Name] = svc.DependsOn
		for _, dep := range svc.DependsOn {
			consumers[dep] = append(consumers[dep], svc.Name)
		}
	}
	add := func(file string) {
		// Git reports paths from the repository root. Check inputs and
		// feature directories start at the manifest.
		file, inside := strings.CutPrefix(file, prefix)
		if !inside {
			return
		}
		paths[file] = true
		for _, part := range strings.Split(file, "/") {
			stem, _, _ := strings.Cut(path.Base(part), ".")
			parts[stem] = true
		}
	}
	for _, fact := range profile.Facts {
		add(fact.Path)
		if fact.Surface == change.SurfaceService && fact.Subject != "" {
			queue = append(queue, fact.Subject)
		}
	}
	for _, file := range profile.Unclassified {
		add(file)
	}
	// A consumer also needs its other dependencies. Do this in two
	// passes so a shared dependency does not pull in every unrelated
	// sibling that happens to use it.
	downstream := reachableServices(queue, consumers)
	affected := reachableServices(downstream, dependencies)
	var names []string
	for _, c := range manifest.Checks {
		feature, _, _ := strings.Cut(c.Name, "-")
		if parts[feature] || slices.Contains(affected, c.Service) || changedInput(c.Inputs, paths) {
			names = append(names, c.Name)
		}
	}
	return names
}

func reachableServices(start []string, edges map[string][]string) []string {
	seen := map[string]bool{}
	var services []string
	queue := slices.Clone(start)
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		if seen[name] {
			continue
		}
		seen[name] = true
		services = append(services, name)
		queue = append(queue, edges[name]...)
	}
	return services
}

func changedInput(patterns []string, paths map[string]bool) bool {
	for _, pattern := range patterns {
		for file := range paths {
			if matches, _ := check.InputMatches(pattern, file); matches {
				return true
			}
		}
	}
	return false
}

func (t runTree) serviceWrites(tasks *env.TestReport) map[string]bool {
	// Without workflow results the invariant evaluator accepts any
	// existing row. That cannot establish a new write.
	if tasks == nil || len(tasks.Results) == 0 || len(tasks.MustHappen) == 0 {
		return nil
	}
	writes := map[string]bool{}
	for _, c := range t.manifest.Checks {
		if c.Service == "" || !check.IsJourney(c.Args) {
			continue
		}
		feature, _, _ := strings.Cut(c.Name, "-")
		if t.plan.Feature != "" {
			feature = t.plan.Feature
		}
		for _, rule := range tasks.MustHappen {
			if !env.InFeature(rule.Name, feature) {
				continue
			}
			if rule.Error != "" || rule.NotJudged != "" {
				delete(writes, c.Name)
				break
			}
			if previous, ok := writes[c.Name]; !ok || previous {
				writes[c.Name] = rule.Happened
			}
		}
	}
	return writes
}

func (t runTree) executeChecks(ctx context.Context, o copyTarget, root string, opts env.ChangeOptions, byChange bool, tasks *env.TestReport) ([]check.Result, error) {
	// Mixed manifests can depend on command order. Only move independent
	// journeys, each of which promises to rebuild its own copy.
	checks := t.manifest.Checks
	plan := check.Plan{DecisionRun: t.plan.decisionRun, Writes: t.serviceWrites(tasks)}
	if plan.DecisionRun != "" && !t.manifest.ChecksOnly() {
		plan.RebuildFrom = browserAnchor(tasks)
	}
	independent := len(checks) > 0 && !slices.ContainsFunc(checks, func(c schema.Check) bool { return !check.IsJourney(c.Args) || check.FollowsOutbox(c.Args) })
	if independent && byChange && t.plan.Checks == nil {
		profile, err := o.Change(ctx, opts)
		if err == nil {
			prefix, _ := projectgit.Output(ctx, root, "rev-parse", "--show-prefix")
			plan.Priority = affectedJourneys(profile, t.manifest, strings.TrimRight(string(prefix), "\r\n"))
		}
		if len(plan.Priority) == 0 {
			t.choose("Run all journeys", "no declared input, feature or service identified a narrower starting point, so run every declared journey in order")
		} else {
			t.choose("Start with "+strings.Join(plan.Priority, ", "), "the change reaches these features, inputs or dependent services and other journeys may consume their results")
		}
	}
	remaining := map[string]bool{}
	for _, c := range checks {
		if len(c.Inputs) > 0 && (t.plan.Checks == nil || slices.Contains(t.plan.Checks, c.Name)) {
			remaining[c.Name] = true
		}
	}
	fresh := false
	plan.Observe = func(result check.Result) bool {
		for _, step := range result.Timeline {
			t.choose(result.Name+": "+step.Action, step.Why)
		}
		delete(remaining, result.Name)
		if !fresh && len(remaining) > 0 && result.Verdict != check.VerdictPass && ctx.Err() == nil {
			fresh = true
			t.choose("Run remaining checks without saved passes", "an earlier check failed or could not supply evidence")
		}
		return fresh
	}
	results, err := o.RunPlannedChecks(ctx, t.plan.Checks, plan)
	if err == nil && independent && len(results) == 0 {
		return nil, fmt.Errorf("no selected journey returned a result")
	}
	return results, err
}

// Resume service work only from a verified web task on this new copy.
// Keep the observations out of the cache key itself.
func browserAnchor(tasks *env.TestReport) string {
	if tasks == nil || len(tasks.Results) == 0 || !validBrowser(tasks.PathEvents) || !validBrowser(tasks.ObservedBrowser) || !strings.HasPrefix(tasks.PathEvents[0], "task ") {
		return ""
	}
	for _, event := range tasks.PathEvents {
		if strings.HasPrefix(event, "platform ") || event == "ownership-unrecorded" {
			return ""
		}
	}
	evidence := []any{tasks.PathEvents, tasks.ObservedBrowser, tasks.Journeys}
	for _, task := range tasks.Results {
		if task.Outcome.Verdict != "pass" || len(task.ServerErrors) > 0 {
			return ""
		}
		evidence = append(evidence, task.Workflow)
	}
	for _, w := range tasks.MustHappen {
		if w.Error != "" || w.NotJudged != "" || !w.Happened || !w.Evidence.Settled {
			return ""
		}
		for _, value := range []string{w.Evidence.Before, w.Evidence.Observed} {
			if value == "" || value == "unavailable" || strings.HasPrefix(value, "count-only:") {
				return ""
			}
		}
		evidence = append(evidence, w.Evidence)
	}
	body, err := json.Marshal(evidence)
	if err != nil {
		return ""
	}
	return pathID(string(body))
}

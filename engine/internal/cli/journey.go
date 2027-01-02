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
func checkImpact(profile *change.Profile, manifest *schema.Manifest, prefix string) (priority []string, fresh map[string]bool) {
	fresh = map[string]bool{}

	if profile == nil || profile.Truncated {
		for _, c := range manifest.Checks {
			if cacheableCommand(c) {
				fresh[c.Name] = true
			}
		}
		return nil, fresh
	}
	manifestChanged := false
	unbound := map[string]bool{}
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
		if !inside || file == "" || paths[file] {
			return
		}
		paths[file] = true
		surface := change.SurfaceOf(file, manifest)
		manifestChanged = manifestChanged || surface == change.SurfaceManifest
		owners := change.DeploymentOwners(file, surface, manifest)
		queue = append(queue, owners...)
		if len(owners) == 0 {
			switch surface {
			case change.SurfaceInfrastructure, change.SurfaceSchema, change.SurfaceConfig:
				unbound[file] = true
			}
		}
		for _, part := range strings.Split(file, "/") {
			stem, _, _ := strings.Cut(path.Base(part), ".")
			parts[stem] = true
		}
	}
	for _, fact := range profile.Facts {
		add(fact.Path)
		if prefix == "" && fact.Surface == change.SurfaceService && fact.Subject != "" {
			queue = append(queue, fact.Subject)
		}
	}
	for _, file := range profile.Unclassified {
		add(file)
	}
	// A check can bind a file outside a service directory to that service.
	direct := map[string]bool{}
	for _, c := range manifest.Checks {
		for file := range paths {
			if !changedInput(c.Inputs, file) {
				continue
			}
			direct[c.Name] = true
			if c.Service != "" {
				delete(unbound, file)
			}
		}
		if direct[c.Name] && c.Service != "" {
			queue = append(queue, c.Service)
		}
	}
	// A consumer also needs its other dependencies. Do this in two
	// passes so a shared dependency does not pull in every unrelated
	// sibling that happens to use it.
	downstream := reachableServices(queue, consumers)
	affected := reachableServices(downstream, dependencies)

	for _, c := range manifest.Checks {
		feature, _, _ := strings.Cut(c.Name, "-")
		reached := slices.Contains(affected, c.Service) || direct[c.Name]
		if parts[feature] || reached {
			priority = append(priority, c.Name)
		}
		if cacheableCommand(c) && (reached || manifestChanged || len(unbound) > 0 || len(profile.Unclassified) > 0) {
			fresh[c.Name] = true
		}
	}
	return priority, fresh
}

func cacheableCommand(c schema.Check) bool {
	return len(c.Inputs) > 0 && !check.IsJourney(c.Args)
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

func changedInput(patterns []string, file string) bool {
	for _, pattern := range patterns {
		if matches, _ := check.InputMatches(pattern, file); matches {
			return true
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

const remainingChecksAction = "Run remaining checks without saved passes"
const remainingChecksReason = "an earlier check failed or could not supply evidence"

func (t runTree) executeChecks(ctx context.Context, o copyTarget, root string, opts env.ChangeOptions, byChange bool, tasks *env.TestReport) ([]check.Result, error) {
	// Mixed manifests can depend on command order. Only move independent
	// journeys, each of which promises to rebuild its own copy.
	if t.plan.pathAnchor != "" && browserAnchor(tasks) != t.plan.pathAnchor {
		t.plan.pathSelection.Difference = "browser or expected write changed before the service journey"
		return nil, nil
	}
	checks := t.manifest.Checks
	plan := check.Plan{Part: t.plan.part, OfferParts: t.plan.offerParts, Path: t.plan.pathSelection, DecisionRun: t.plan.decisionRun, Writes: t.serviceWrites(tasks)}
	if plan.DecisionRun != "" && !t.manifest.ChecksOnly() {
		plan.RebuildFrom = browserAnchor(tasks)
	}
	independent := len(checks) > 0 && !slices.ContainsFunc(checks, func(c schema.Check) bool { return !check.IsJourney(c.Args) || check.FollowsOutbox(c.Args) })
	if byChange && t.plan.Checks == nil && (independent || slices.ContainsFunc(checks, cacheableCommand)) {
		profile, err := o.Change(ctx, opts)
		if err != nil {
			profile = nil
		}
		prefix, _ := projectgit.Output(ctx, root, "rev-parse", "--show-prefix")
		priority, fresh := checkImpact(profile, t.manifest, strings.TrimRight(string(prefix), "\r\n"))
		plan.Fresh = fresh
		if independent {
			plan.Priority = priority
			if len(plan.Priority) == 0 {
				t.choose("Run all journeys", "no declared input, feature or service identified a narrower starting point, so run every declared journey in order")
			} else {
				t.choose("Start with "+strings.Join(plan.Priority, ", "), "the change reaches these features, inputs or dependent services and other journeys may consume their results")
			}
		} else if len(fresh) > 0 {
			var names []string
			for _, c := range checks {
				if fresh[c.Name] {
					names = append(names, c.Name)
				}
			}
			t.choose("Run without saved passes: "+strings.Join(names, ", "), "the change reaches these checks or its effects could not be narrowed to a service")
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
			t.choose(remainingChecksAction, remainingChecksReason)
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

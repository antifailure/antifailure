package cli

import (
	"context"
	"path"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A filename or directory can prioritize a journey but never exclude a consumer.
func affectedJourneys(profile *change.Profile, checks []schema.Check) []string {
	if profile == nil || profile.Truncated {
		return nil
	}
	parts := map[string]bool{}
	add := func(file string) {
		for _, part := range strings.Split(file, "/") {
			stem, _, _ := strings.Cut(path.Base(part), ".")
			parts[stem] = true
		}
	}
	for _, fact := range profile.Facts {
		add(fact.Path)
	}
	for _, file := range profile.Unclassified {
		add(file)
	}
	var names []string
	for _, c := range checks {
		feature, _, _ := strings.Cut(c.Name, "-")
		if parts[feature] {
			names = append(names, c.Name)
		}
	}
	return names
}

func (t runTree) executeChecks(ctx context.Context, o copyTarget, opts env.ChangeOptions, byChange bool) ([]check.Result, error) {
	// Mixed manifests can depend on command order. Only move independent
	// journeys, each of which promises to rebuild its own copy.
	checks := t.manifest.Checks
	if len(checks) == 0 || slices.ContainsFunc(checks, func(c schema.Check) bool { return !check.IsJourney(c.Args) }) {
		return o.RunChecks(ctx, t.plan.Checks)
	}
	var priority []string
	if byChange && t.plan.Checks == nil {
		profile, err := o.Change(ctx, opts)
		if err == nil {
			priority = affectedJourneys(profile, checks)
		}
		if len(priority) == 0 {
			t.choose("Run all journeys", "the diff cannot isolate the affected consumers")
		} else {
			t.choose("Start with "+strings.Join(priority, ", "), "the change matches these features and other journeys may consume their results")
		}
	}
	var results []check.Result
	for _, first := range []bool{true, false} {
		for _, c := range checks {
			if (t.plan.Checks != nil && !slices.Contains(t.plan.Checks, c.Name)) || slices.Contains(priority, c.Name) != first {
				continue
			}
			got, err := o.RunChecks(ctx, []string{c.Name})
			if err != nil {
				return results, err
			}
			if len(got) == 0 {
				got = []check.Result{{Name: c.Name, Verdict: check.VerdictBlocked, Detail: "journey returned no result"}}
			}
			results = append(results, got...)
		}
	}
	return results, nil
}

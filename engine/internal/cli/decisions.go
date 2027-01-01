package cli

import (
	"fmt"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A feature is a group, not a single --only task. A word boundary keeps
// "pay" from selecting "payroll". The manifest still supplies every command.
func scopePlan(m *schema.Manifest, opts CheckOptions) (checkPlan, error) {
	scope := opts.Scope
	if scope == "" {
		scope = "change"
	}
	if scope == "change" {
		if len(opts.Only) > 0 {
			return planOnly(m, opts.Only)
		}
		return checkPlan{}, nil
	}
	if len(opts.Only) > 0 {
		return checkPlan{}, &usageError{err: fmt.Errorf("choose either --only or --scope")}
	}
	if scope == "app" {
		if m.ChecksOnly() {
			return checkPlan{Scope: scope}, nil
		}
		p := everything(m, false)
		p.Scope = scope
		return p, nil
	}
	feature, ok := strings.CutPrefix(scope, "feature:")
	if !ok || feature == "" || strings.HasSuffix(feature, "-") {
		return checkPlan{}, &usageError{err: fmt.Errorf("use --scope change, app or feature:NAME")}
	}
	var names []string
	add := func(name string) {
		if env.InFeature(name, feature) {
			names = append(names, name)
		}
	}
	for _, w := range m.Workflows {
		add(w.Name)
	}
	for _, w := range m.TerminalWorkflows {
		add(w.Name)
	}
	for _, c := range m.Checks {
		add(c.Name)
	}
	if len(names) == 0 {
		return checkPlan{}, &usageError{err: fmt.Errorf("no task or check named %q or starting with %q", feature, feature+"-")}
	}
	p, err := planOnly(m, names)
	p.Scope = scope
	p.Feature = feature
	return p, err
}

// Grow only the branch reached by this copy. No request paths, page text,
// SQL or row values are needed to explain or repeat the choice.
type runTree struct {
	plan     checkPlan
	run      *report.Run
	manifest *schema.Manifest
}

func (t runTree) choose(action, why string) {
	t.run.Decisions = append(t.run.Decisions, report.Decision{Action: action, Why: why})
}

func (t runTree) start() {
	scope := t.plan.Scope
	if scope == "" {
		scope = "change"
		if len(t.plan.Only) > 0 {
			scope = "named tasks"
		}
	}
	t.run.Scope = scope
	if t.plan.workerOnly {
		t.choose("Check PostgreSQL delivery", "the selected worker checks read the local outbox directly")
	}
	if scope == "change" && t.plan.App && len(t.manifest.Workflows) > 1 {
		t.choose("Keep all app tasks", "changed files alone cannot rule out effects on other features")
	}
	if t.plan.App && !t.manifest.ChecksOnly() {
		if len(t.manifest.Invariants) > 0 {
			t.choose("Watch the database while tasks run and check it afterwards", "a screen can show success even when the saved data is wrong")
		} else {
			t.choose("Run tasks without data rules", "the project lists no data rules")
		}
	}
}

type followUp struct {
	skipTraffic string
	queries     bool
	fresh       bool
}

// Only selected tasks can report an unmet setup requirement. Discovery and
// optional views have no required expectation of their own.
func (t runTree) blockedExpectations(results []env.WorkflowResult) int {
	if report.Configure(t.manifest.Policy).WorkflowsUnverified != report.LevelFail {
		return 0
	}
	required := map[string]bool{}
	for _, w := range t.manifest.Workflows {
		required[w.Name] = len(w.Expect) > 0
	}
	for _, w := range t.manifest.TerminalWorkflows {
		required[w.Name] = len(w.Expect) > 0
	}
	count := 0
	for _, r := range results {
		setup := r.Outcome.Verdict == report.VerdictBlocked && (r.Outcome.Cause == "environment-incomplete" || r.Outcome.Cause == "runner-failure")
		invented := r.Outcome.Verdict == report.VerdictUnverified && r.Outcome.Cause == "synthesized-response"
		if required[r.Workflow] && (setup || invented) {
			count++
		}
	}
	return count
}

func (t runTree) afterTasks(r *env.TestReport, stopped bool) followUp {
	var next followUp
	if r == nil && !stopped && !t.run.Exploration.Incomplete() {
		return next
	}
	if r != nil {
		t.explainOrder(r.Results)
		for i, result := range r.Results {
			if len(result.ControlLeaves) > 0 {
				for j, leaf := range result.ControlLeaves {
					if j < 8 && (report.Known(leaf.Status) || leaf.Status == "changed" || leaf.Status == "not-run") {
						t.choose(fmt.Sprintf("Task %d approved path %d: %s", i+1, j+1, leaf.Status), "each approved menu path needs a separate check")
					}
				}
			} else {
				for j, verdict := range result.ControlVerdicts {
					if j < 8 && report.Known(verdict) {
						t.choose(fmt.Sprintf("Task %d opening choice %d: %s", i+1, j+1, verdict), "the task requires separate checks for its approved opening choices")
					}
				}
			}
			if slices.Contains(result.Steps, "A named recovery action followed a new application error.") {
				t.choose(fmt.Sprintf("Task %d attempted recovery", i+1), "a new application error appeared before the named recovery action")
			}
		}
		for i, j := range r.Journeys {
			reason := "the task offered another named view"
			if j.Parent > 0 {
				reason = fmt.Sprintf("alternative %d offered another named view", j.Parent)
			}
			if j.Destination != "" {
				reason += ", destination " + j.Destination
			}
			outcome := "no response"
			if j.Status > 0 {
				outcome = fmt.Sprintf("HTTP %d", j.Status)
			}
			t.choose(fmt.Sprintf("Task %d alternative %d: %s", j.Task, i+1, outcome), reason)
		}
		t.run.RequiredBlocked = t.blockedExpectations(r.Results)
		if t.run.RequiredBlocked > 0 {
			t.choose("Report incomplete coverage", "a required task lacks setup or a verified response")
		}
	}
	why := ""
	uncertain := true
	switch {
	case stopped:
		why = "the task runner stopped"
	case t.run.RequiredBlocked > 0:
		why = "a required task lacks setup or a verified response"
	case t.run.Exploration.Incomplete():
		why = "the browser could not confirm every exploration goal"
	case r.InvariantsViolated() > 0 || r.InvariantsFailed() != nil || slices.ContainsFunc(r.MustHappen, env.MustHappenResult.Never):
		why = "the saved data did not match a rule"
	case r.InvariantsBlocked() > 0:
		why = "a data rule could not be checked"
	case slices.ContainsFunc(r.Results, func(w env.WorkflowResult) bool { return len(w.ServerErrors) > 0 }):
		why = "the app returned a server error"
	case slices.ContainsFunc(r.Journeys, func(j env.Journey) bool { return j.Status == 0 || j.Status >= 400 }):
		why = "an alternative view failed or gave no answer"
	case r.Failed > 0 || r.Flaky > 0:
		why = "a task failed at least once"
	case slices.ContainsFunc(r.Results, func(w env.WorkflowResult) bool {
		return slices.ContainsFunc(w.Requests, func(req env.ObservedRequest) bool {
			switch req.Method {
			case "POST", "PUT", "PATCH", "DELETE":
				return true
			}
			return false
		})
	}):
		uncertain = false
		why = "a task sent a request that can change data"
	}
	if why == "" {
		return next
	}
	if len(t.plan.Only) > 0 && t.plan.Scope == "" {
		return next
	}
	if uncertain && t.plan.AutomaticLoad {
		next.skipTraffic = why
		t.choose("Skip the optional traffic comparison", why)
	}
	if !t.plan.Migration && t.manifest.HasPostgres() && insights.Configure(t.manifest.Insights).Enabled {
		next.queries = true
		t.choose("Read query statistics without applying migrations", why)
	}
	if slices.ContainsFunc(t.manifest.Checks, func(c schema.Check) bool {
		return len(c.Inputs) > 0 && (t.plan.Checks == nil || slices.Contains(t.plan.Checks, c.Name))
	}) {
		next.fresh = true
		t.choose("Run checks without using saved passes", why)
	}
	return next
}

// The runner reports dispatch order, not finish times. Translate only known
// ranks. Never copy task labels, addresses or free text into shared reasons.
func (t runTree) explainOrder(results []env.WorkflowResult) {
	reasons := [...]string{
		"the task before this group saw a server error on its starting page",
		"the task before this group sent a request that can change data to its starting page",
		"the task before this group visited its starting page",
		"its starting page matches a changed file",
		"it was next in project order among the remaining available tasks",
	}
	order := make([]int, len(results))
	for i, r := range results {
		if s := r.Scheduling; s != nil && s.Start > 0 && s.Start <= len(results) && s.Rank >= 0 && s.Rank < len(reasons) {
			order[s.Start-1] = i + 1
		}
	}
	for start, n := range order {
		if n != 0 {
			t.choose(fmt.Sprintf("Start task %d in position %d", n, start+1), reasons[results[n-1].Scheduling.Rank])
		}
	}
}

// An observed goal without a declared assertion is advisory. A missing
// driver, interrupted observation or unrelated task still needs a verdict.
func observedGoals(m *schema.Manifest, r *env.TestReport) bool {
	if r == nil || len(r.Results) == 0 {
		return false
	}
	goals := map[string]bool{}
	for _, w := range m.Workflows {
		goals[w.Name] = w.Control != "" && len(w.Expect) == 0
	}
	for _, w := range m.TerminalWorkflows {
		goals[w.Name] = w.Control != "" && len(w.Expect) == 0
	}
	for _, result := range r.Results {
		if !goals[result.Workflow] || result.Outcome.Verdict != report.VerdictUnverified || result.Outcome.Cause != "page-unreadable" {
			return false
		}
	}
	return true
}

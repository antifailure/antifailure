package cli

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/invariant"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/replay"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/urlshape"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The file supplies no commands, addresses, answers or policy. Recompute the
// choices on this checkout. Only the browser prefix may veto an action.
type decisionFile struct {
	Writes          []invariant.WriteEvidence `json:"writes,omitempty"`
	Version         int                       `json:"version"`
	Scope           string                    `json:"scope"`
	Attempts        int                       `json:"attempts"`
	Start           []report.Decision         `json:"start"`
	ObservedBrowser []string                  `json:"observedBrowser,omitempty"`
	Browser         []string                  `json:"browser"`
	PageErrors      []string                  `json:"pageErrors,omitempty"`
	Services        []string                  `json:"services"`
	State           []string                  `json:"state"`
	Outcomes        []string                  `json:"outcomes"`
	Follow          []report.Decision         `json:"follow"`
	Checks          []string                  `json:"checks"`
	Verdict         string                    `json:"verdict"`
}

func pathID(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

const digest = "[a-f0-9]{64}"

var browserEvent = regexp.MustCompile("^(task " + digest + " attempt [12]|open " + digest +
	"|reply (GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS|OTHER) [1-5][0-9]{2} " + digest +
	"|reply POST [1-5][0-9]{2} " + digest + " presence (unavailable|" + digest + ")" +
	"|ownership-unrecorded|option " + digest +
	"|(goal|screen|discover (click|goto|fill)) " + digest +
	"|fill (workflow-answer|known-field|required-field) " + digest +
	"|check (required-radio|required-option|required-box) " + digest +
	"|click (submit-form|named-control|progress-control|retry) " + digest +
	"|done expectation-met|stuck (no-control|server-error|unchanged-form))$")

func validBrowser(events []string) bool {
	return len(events) > 0 && len(events) <= 2048 && (strings.HasPrefix(events[0], "task ") || strings.HasPrefix(events[0], "goal ")) &&
		!slices.ContainsFunc(events, func(s string) bool { return !browserEvent.MatchString(s) })
}

// Version one sorted every contiguous reply group, including redirects.
func (f decisionFile) needsBaseline() bool {
	if f.Version != 1 {
		return false
	}
	previous := false
	for _, event := range f.Browser {
		reply := strings.HasPrefix(event, "reply ")
		if reply && previous {
			return true
		}
		previous = reply
	}
	return false
}

func (f decisionFile) hasSampledWrites() bool {
	return slices.ContainsFunc(f.Writes, func(w invariant.WriteEvidence) bool { return !w.Settled })
}

func runDecisions(ctx context.Context, e *Env, opts CheckOptions, save, read string) error {
	if fork := forkGate(e); fork.Refused {
		return refuseFork(fork)
	}
	if opts.Branch != "" || len(opts.Only) > 0 || opts.Concurrency < 0 || opts.Concurrency > 1 || opts.Attempts < 1 || opts.Attempts > 2 {
		return replayError(fmt.Errorf("use the current checkout, --scope, one task at a time and one or two attempts"))
	}
	path, err := manifest.Find(e.WorkDir)
	if err != nil {
		return err
	}
	m, err := manifest.Load(path)
	if err != nil {
		return err
	}
	plan, err := decisionPlan(m, opts)
	if err != nil {
		return replayError(err)
	}
	var expected decisionFile
	guard := &env.DecisionPath{}
	if read != "" {
		body, err := readReplayFile(read)
		if err != nil {
			return replayError(err)
		}
		if replay.Decode(body, &expected) != nil || (expected.Version != 1 && expected.Version != 2) || !validBrowser(expected.Browser) || len(expected.Start) == 0 || len(expected.Outcomes) == 0 || (expected.Verdict != report.VerdictWarn && !report.Known(expected.Verdict)) {
			return replayError(fmt.Errorf("invalid or incomplete decision file"))
		}
		if expected.hasSampledWrites() {
			return replayError(fmt.Errorf("the old recording sampled writes before the final observation. Save new decisions on the original checkout before comparing"))
		}
		if expected.needsBaseline() {
			return replayError(fmt.Errorf("the old recording sorted several replies together and lost their order. Save new decisions on the original checkout before comparing"))
		}
		if expected.Scope != pathID(opts.Scope) || expected.Attempts != opts.Attempts {
			return replayError(fmt.Errorf("scope or attempt count differs from the saved run"))
		}
		guard.Expected = expected.Browser
	}
	root := repoRoot(path)
	offline := func(string) string { return "" }
	o, err := env.New(env.Options{Root: root, Manifest: m, Branch: "path-" + rand.Text(), Clock: e.Clock, Redactor: e.Redactor, Secrets: secrets.NewChain(), Getenv: offline})
	if err != nil {
		return err
	}
	target := liveTarget{Orchestrator: o, getenv: offline, workingTree: true}
	if opts.Scope == "change" {
		profile, _ := target.Change(ctx, env.ChangeOptions{Getenv: offline})
		plan.Priority = planForChange(m, os.DirFS(root), profile).Priority
	}
	out := driveDecisions(ctx, e, target, m, plan, opts, guard)
	if err := couldNotCheck(out); err != nil {
		return err
	}
	if out.Test != nil && out.Run.Exploration != nil {
		// A goal observes a copy without declaring a required task.
		out.Run.Findings = slices.DeleteFunc(out.Run.Findings, func(f report.Finding) bool {
			return f.Rule == ruleWorkflowsUnverified
		})
		out.Test.PathEvents = guard.Discovered
		out.Test.ObservedBrowser = guard.Observed
	}
	got, err := decisionRecord(out, opts.Attempts)
	if err != nil {
		return replayError(err)
	}
	result := "Saved decisions"
	difference, incomplete := "", ""
	if read != "" {
		difference = expected.difference(got)
		result = "Decisions match"
		if difference != "" {
			result = "different"
		} else if incomplete = expected.incompleteWrites(got); incomplete != "" {
			result = "unverified"
		}
	} else if err := got.write(save); err != nil {
		return replayError(err)
	}
	events := len(got.Browser)
	if e.Out.Format == FormatJSON {
		summary := map[string]any{"comparison": result, "verdict": got.Verdict, "events": events}
		if difference != "" {
			summary["firstDifference"] = difference
		} else if incomplete != "" {
			summary["incompleteReason"] = incomplete
		}

		if err := e.Out.JSON(summary); err != nil {
			return err
		}
	} else {
		if difference != "" {
			result = "First difference: " + difference
		} else if incomplete != "" {
			result = "Comparison unverified: " + incomplete
		}
		e.Out.Printf("%s. App result: %s.\n", result, got.Verdict)
	}
	if difference != "" {
		return replayExit(&replay.Report{Verdict: "FAIL"})
	}
	if incomplete != "" && got.Verdict != report.VerdictFail {
		return silent(aferrors.Coded(aferrors.AFAGT007, "detail", incomplete))
	}
	if out.Run.Exploration != nil && got.Verdict == report.VerdictUnverified {
		return ciExit(out.Run)
	}
	_, checkFailure := checksVerdict(m, out.Checks, e.Clock.Now())
	if err := testVerdict(out.Test, checkFailure, false); err != nil {
		return err
	}
	return ciExit(out.Run)
}

func decisionPlan(m *schema.Manifest, opts CheckOptions) (checkPlan, error) {
	p, err := scopePlan(m, opts)
	if err != nil {
		return p, err
	}
	if m.Runtime == nil || m.Runtime.Provider != schema.RuntimeLocal || len(m.Runtime.Targets) > 0 || m.Infrastructure != nil ||
		m.Database != nil && (m.Database.Provider != schema.DBDocker && m.Database.Provider != schema.DBNone || m.Database.Seed != "" || m.Database.SourceURLEnv != "") {
		return p, fmt.Errorf("decision runs require a local copy without a source database or external infrastructure")
	}
	if m.Auth != nil || slices.ContainsFunc(m.Personas, func(p schema.Persona) bool { return p.Login != schema.LoginNone }) {
		return p, fmt.Errorf("use local test users with login set to none")
	}
	for _, d := range m.Datastores {
		if d.Name != schema.PrimaryDatastore || d.SourceURLEnv != "" || d.Provider != string(schema.DBDocker) {
			return p, fmt.Errorf("only local Postgres without a source is supported")
		}
	}
	if m.Egress == nil || m.Egress.Default != schema.ModeBlock || m.Egress.AllowIPv6 || slices.ContainsFunc(m.Egress.Rules, func(r schema.EgressRule) bool {
		return r.Mode != schema.ModeBlock && r.Mode != schema.ModeMock
	}) {
		return p, fmt.Errorf("set egress to block by default and use only blocked or mocked services")
	}
	if len(m.TerminalWorkflows) > 0 || len(m.Workflows) > 32 || m.Diversity != nil {
		return p, fmt.Errorf("use at most 32 browser tasks without terminal tasks or agent diversity")
	}
	var names []string
	for _, w := range m.Workflows {
		if p.Feature != "" && !env.InFeature(w.Name, p.Feature) {
			continue
		}
		if w.Surface != schema.SurfaceWeb || w.Budget != nil && w.Budget.Steps > 64 {
			return p, fmt.Errorf("use browser tasks of at most 64 steps")
		}
		names = append(names, w.Name)
	}
	if len(names) == 0 {
		if len(m.Workflows) != 0 || p.Feature != "" || m.Explore == nil || !m.Explore.Enabled || len(m.Explore.Goals) == 0 || len(m.Explore.Goals) > 32 {
			return p, fmt.Errorf("no browser tasks in this scope or unsupported number of exploration goals")
		}
		for _, goal := range m.Explore.Goals {
			if goal.Budget != nil && goal.Budget.Steps > 64 {
				return p, fmt.Errorf("use exploration goals of at most 64 steps")
			}
			names = append(names, goal.Name)
		}
	}
	for _, c := range m.Checks {
		if p.Feature != "" && !env.InFeature(c.Name, p.Feature) {
			continue
		}
		if c.Service == "" {
			return p, fmt.Errorf("decision runs cannot run commands on the host; use service checks")
		}
		names = append(names, c.Name)
	}
	// Named runs do not start traffic, exploration or unrelated probes, or
	// replace the last merge answer. Still judge all writes in the scope.
	return checkPlan{Scope: opts.Scope, Feature: p.Feature, App: true, Only: names, Checks: names}, nil
}

func driveDecisions(ctx context.Context, e *Env, o checkTarget, m *schema.Manifest, p checkPlan, opts CheckOptions, guard *env.DecisionPath) *checked {
	const budget = 5 * time.Minute
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	return runChangeCheck(ctx, e, o, m, checkOptions{command: "af test", plan: p, runner: opts.Runner, timeout: budget, decisions: guard,
		throwaway: true, fresh: true, noCache: true, oneAtATime: true, quietRows: true, attempts: opts.Attempts, concurrency: 1})
}

// Keep the policy exit separate from the application result. Missing
// evidence can block a merge even when no application failure was seen.
func decisionVerdict(run report.Run) string {
	if run.Verdict() != report.VerdictFail {
		return run.Verdict()
	}
	for _, finding := range run.Findings {
		if finding.Level == report.LevelFail && finding.Rule != ruleUnevaluated && finding.Rule != ruleWorkflowsUnverified {
			return report.VerdictFail
		}
	}
	run.Findings = nil
	if run.Verdict() == report.VerdictFail {
		return report.VerdictFail
	}
	return report.VerdictBlocked
}

func decisionRecord(out *checked, attempts int) (decisionFile, error) {
	r := out.Test
	run := out.Run
	var f decisionFile
	if run.Cleanup == nil || run.Cleanup.Error != "" || len(run.Cleanup.Pending) > 0 {
		return f, fmt.Errorf("could not confirm removal of the app copy")
	}
	if r == nil || !validBrowser(r.PathEvents) || out.pathStart < 1 || out.pathStart > len(run.Decisions) || (len(r.Results) == 0 && run.Exploration == nil) {
		return f, fmt.Errorf("missing or unsupported decisions; use the matching runner and at most 2048 events")
	}
	if len(r.ObservedBrowser) == 0 {
		return f, fmt.Errorf("missing observed browser order; use the matching runner")
	}
	if !validBrowser(r.ObservedBrowser) {
		return f, fmt.Errorf("invalid observed browser events")
	}
	f = decisionFile{Version: 2, ObservedBrowser: r.ObservedBrowser, Scope: pathID(run.Scope), Attempts: attempts, Start: run.Decisions[:out.pathStart], Browser: r.PathEvents, Follow: run.Decisions[out.pathStart:], Verdict: decisionVerdict(run)}
	if x := run.Exploration; x != nil {
		complete := len(x.Results) > 0 && len(x.Results) == len(x.Declared) && x.Unavailable == ""
		for _, goal := range x.Results {
			complete = complete && goal.Outcome.Verdict == report.VerdictPass
			f.Outcomes = append(f.Outcomes, fmt.Sprintf("goal %s %s reached=%t", pathID(goal.Name), pathID(goal.Outcome.Verdict), goal.Reached))
		}
		if !complete && len(f.Outcomes) == 0 {
			f.Outcomes = append(f.Outcomes, "no goal finished")
		}
		if f.Verdict != report.VerdictFail {
			f.Verdict = report.VerdictBlocked
			if rules, checks := run.Unevaluated(); complete && rules+checks == 0 && len(r.Results) == 0 {
				f.Verdict = report.VerdictUnverified
			}
		}
	}
	// A replay guard can stop the runner after a passing prefix.
	if f.Verdict == report.VerdictPass && run.Exploration == nil {
		completed := make(map[string]bool)
		for _, task := range r.Results {
			completed[task.Workflow] = true
		}
		for _, c := range out.Checks {
			completed[c.Name] = true
		}
		for _, name := range out.Plan.Only {
			if !completed[name] {
				f.Verdict = report.VerdictBlocked
				break
			}
		}
	}
	for _, s := range out.pathServices {
		f.Services = append(f.Services, fmt.Sprintf("%s %d blocked=%t error=%t", pathID(fmt.Sprintf("%s %s:%d %s %s", s.Method, s.Host, s.Port, s.Path, s.Mode)), s.Status, !s.Allowed, s.Error != ""))
	}
	for i, w := range r.Results {
		// A passing workflow can still have a failed page outside the browser.
		for _, page := range w.ServerErrors {
			f.PageErrors = append(f.PageErrors, fmt.Sprintf("task %d HTTP %d %s", i+1, page.Status, pathID(urlshape.Page(page.Page))))
		}
		slices.Sort(f.PageErrors[len(f.PageErrors)-len(w.ServerErrors):])
		if !report.Known(w.Outcome.Verdict) {
			return f, fmt.Errorf("unknown task result")
		}
		f.Outcomes = append(f.Outcomes, pathID(w.Workflow)+" "+w.Outcome.Verdict+" "+pathID(w.Outcome.Cause))
	}
	for _, v := range r.MustHappen {
		f.Writes = append(f.Writes, v.Evidence)
		f.State = append(f.State, fmt.Sprintf("write %s before=%d happened=%t error=%t skipped=%t", pathID(v.Name), v.WasThere, v.Happened, v.Error != "", v.NotJudged != ""))
	}
	for _, v := range r.Invariants {
		f.State = append(f.State, fmt.Sprintf("rule %s held=%t recovered=%t error=%t", pathID(v.Name), v.Held, v.Healed != nil, v.Error != "" || v.WatchError != ""))
	}
	for _, c := range out.Checks {
		if !report.Known(c.Verdict) {
			return f, fmt.Errorf("unknown service check result")
		}
		f.Checks = append(f.Checks, fmt.Sprintf("%s %s %d", pathID(c.Name), c.Verdict, c.ExitCode))
	}
	return f, nil
}

func (f decisionFile) write(path string) error {
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil || len(b) > replay.MaxBytes {
		return fmt.Errorf("decision file exceeds the size limit")
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return fmt.Errorf("choose a new, writable decision file")
	}
	_, err = file.Write(b)
	if closeErr := file.Close(); err != nil || closeErr != nil {
		_ = os.Remove(path)
		return fmt.Errorf("could not save decisions")
	}
	return nil
}

var alternativeReply = regexp.MustCompile(`^(Task [1-9][0-9]? alternative [1-9][0-9]?): (HTTP [1-5][0-9]{2}|no response)$`)

var workerFact = regexp.MustCompile(`^(single|duplicate|missing)(, job=[0-9]{1,5})?(, posts=[0-9]{1,5}, retries=[0-9]{1,5}, rows=[0-9]{1,5})? [(](pass|fail|blocked)[)]$`)

// Check limitations only after all comparable evidence has matched.
func (f decisionFile) incompleteWrites(g decisionFile) string {
	for i := range min(len(f.Writes), len(g.Writes)) {
		a, b := f.Writes[i], g.Writes[i]
		if a.Before == "unavailable" || b.Before == "unavailable" {
			return fmt.Sprintf("expected write %d: starting row evidence unavailable", i+1)
		}
		if a.Observed == "unavailable" || b.Observed == "unavailable" {
			return fmt.Sprintf("expected write %d: final row evidence unavailable", i+1)
		}
		if strings.HasPrefix(b.Before, "count-only:") || strings.HasPrefix(b.Observed, "count-only:") {
			return fmt.Sprintf("expected write %d: only counts available above 20000 rows, row comparison incomplete", i+1)
		}
	}
	return ""
}

func (f decisionFile) difference(g decisionFile) string {
	if !slices.Equal(f.Start, g.Start) {
		return "starting action or reason changed"
	}
	if f.Writes == nil && len(g.Writes) > 0 {
		return "no saved expected-write evidence. Save new decisions on the original checkout before comparing"
	}
	for i := range min(len(f.Writes), len(g.Writes)) {
		a, b := f.Writes[i], g.Writes[i]
		if a.Definition != b.Definition {
			return fmt.Sprintf("expected write %d: rule definition changed", i+1)
		}
		if a.Before != b.Before && a.Before != "unavailable" && b.Before != "unavailable" {
			return fmt.Sprintf("expected write %d: starting row evidence changed", i+1)
		}
	}
	for _, part := range []struct {
		name string
		a, b []string
	}{
		{"browser", f.Browser, g.Browser}, {"service reply", f.Services, g.Services}, {"task outcome", f.Outcomes, g.Outcomes}, {"saved data", f.State, g.State},
	} {
		if diff := firstEvent(part.name, part.a, part.b); diff != "" {
			return diff
		}
	}
	for i := range min(len(f.Writes), len(g.Writes)) {
		a, b := f.Writes[i].Observed, g.Writes[i].Observed
		if a != b && a != "unavailable" && b != "unavailable" {
			return fmt.Sprintf("expected write %d: observed row evidence changed", i+1)
		}
	}
	if len(f.Writes) != len(g.Writes) {
		return "expected write evidence missing or extra"
	}
	for i := range min(len(f.Follow), len(g.Follow)) {
		before, after := f.Follow[i], g.Follow[i]
		if before == after {
			continue
		}
		// The saved file is untrusted. Only repeat fixed labels and HTTP codes.
		a, b := alternativeReply.FindStringSubmatch(before.Action), alternativeReply.FindStringSubmatch(after.Action)
		if a != nil && b != nil && a[1] == b[1] && a[2] != b[2] {
			return fmt.Sprintf("%s: expected %s, got %s", b[1], a[2], b[2])
		}
		if before.Action == after.Action && strings.HasSuffix(after.Action, ": inspect-worker") {
			oldFact, newFact := workerFact.FindStringSubmatch(before.Why), workerFact.FindStringSubmatch(after.Why)
			if oldFact != nil && newFact != nil && oldFact[1] != newFact[1] {
				return fmt.Sprintf("worker observation at follow-up %d: expected %s, got %s", i+1, oldFact[1], newFact[1])
			}
		}
		if a != nil && b != nil && a[1] == b[1] {
			_, oldDestination, saved := strings.Cut(before.Why, ", destination ")
			_, newDestination, current := strings.Cut(after.Why, ", destination ")
			if !saved && current {
				return b[1] + ": saved alternative has no destination evidence. Save new decisions on the original checkout"
			}
			if saved && current && oldDestination != newDestination {
				return b[1] + ": alternative destination changed"
			}
		}
		return fmt.Sprintf("follow-up %d action or reason changed", i+1)
	}
	// An explicit empty list records a run that needed no follow-up.
	if f.Follow == nil && len(g.Follow) > 0 && len(f.Browser) > 0 {
		return fmt.Sprintf("follow-up 1: no saved follow-up evidence, current run recorded %d decisions. Save new decisions on the original checkout before comparing", len(g.Follow))
	}
	if len(f.Follow) != len(g.Follow) {
		return fmt.Sprintf("follow-up %d missing or extra", min(len(f.Follow), len(g.Follow))+1)
	}
	if diff := firstEvent("page error", f.PageErrors, g.PageErrors); diff != "" {
		return diff
	}
	if diff := firstEvent("service check", f.Checks, g.Checks); diff != "" {
		return diff
	}
	if f.Verdict != g.Verdict {
		return "app result changed"
	}
	return ""
}

func firstEvent(name string, a, b []string) string {
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			if name == "browser" {
				if strings.HasPrefix(a[i], "screen ") && strings.HasPrefix(b[i], "screen ") {
					return fmt.Sprintf("browser event %d: observed screen changed during exploration", i+1)
				}
				if b[i] == "ownership-unrecorded" {
					return fmt.Sprintf("browser event %d: saved field has no form owner. Save new decisions on the original checkout before comparing", i+1)
				}
				oldRoute, _, oldPresence := strings.Cut(a[i], " presence ")
				newRoute, _, newPresence := strings.Cut(b[i], " presence ")
				if oldPresence && newPresence && oldRoute == newRoute {
					if strings.HasSuffix(a[i], " unavailable") || strings.HasSuffix(b[i], " unavailable") {
						return fmt.Sprintf("browser event %d: availability of submitted field evidence changed after POST", i+1)
					}
					return fmt.Sprintf("browser event %d: submitted field presence changed after POST (empty or nonempty in submission order)", i+1)
				}
				if !oldPresence && newPresence && strings.HasPrefix(a[i], "reply POST ") {
					return fmt.Sprintf("browser event %d: older POST recording cannot separate destination and field changes. Save new decisions on the original checkout", i+1)
				}
				show := func(s string) string { return regexp.MustCompile(digest).ReplaceAllString(s, "[target]") }
				if show(a[i]) != show(b[i]) {
					return fmt.Sprintf("browser event %d: expected %s, got %s", i+1, show(a[i]), show(b[i]))
				}
				return fmt.Sprintf("browser event %d: %s target changed", i+1, strings.Fields(a[i])[0])
			}
			// Only describe the newly measured result, not arbitrary file text.
			if name == "saved data" && strings.Contains(b[i], "happened=false error=false skipped=false") {
				return fmt.Sprintf("saved data %d changed: the expected write did not happen", i+1)
			}
			if name != "task outcome" {
				return fmt.Sprintf("%s %d changed: now %s", name, i+1, regexp.MustCompile(digest).ReplaceAllString(b[i], "[target]"))
			}
			return fmt.Sprintf("%s %d changed", name, i+1)
		}
	}
	if name == "page error" && len(b) > len(a) {
		return fmt.Sprintf("new page error: %s", regexp.MustCompile(digest).ReplaceAllString(b[len(a)], "[target]"))
	}
	if len(a) != len(b) {
		return fmt.Sprintf("%s %d missing or extra", name, min(len(a), len(b))+1)
	}
	return ""
}

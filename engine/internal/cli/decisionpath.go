package cli

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/invariant"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/privatefs"
	"github.com/antifailure/antifailure/engine/internal/replay"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/servicehealth"
	"github.com/antifailure/antifailure/engine/internal/urlshape"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The file supplies no commands, addresses, answers or policy. Recompute the
// choices on this checkout. Only the browser prefix may veto an action.
type decisionFile struct {
	Routes                  []journeyFile             `json:"routes,omitempty"`
	Health                  *decisionHealth           `json:"serviceHealth,omitempty"`
	Migration               string                    `json:"migration,omitempty"`
	Writes                  []invariant.WriteEvidence `json:"writes,omitempty"`
	PlatformCallsUnobserved bool                      `json:"platformCallsUnobserved,omitempty"`
	Version                 int                       `json:"version"`
	Scope                   string                    `json:"scope"`
	Attempts                int                       `json:"attempts"`
	Start                   []report.Decision         `json:"start"`
	ObservedBrowser         []string                  `json:"observedBrowser,omitempty"`
	Browser                 []string                  `json:"browser"`
	PageErrors              []string                  `json:"pageErrors,omitempty"`
	Services                []string                  `json:"services"`
	State                   []string                  `json:"state"`
	Outcomes                []string                  `json:"outcomes"`
	Follow                  []report.Decision         `json:"follow"`
	Checks                  []string                  `json:"checks"`
	Verdict                 string                    `json:"verdict"`
}

func pathID(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

const digest = "[a-f0-9]{64}"

var browserEvent = regexp.MustCompile("^(task " + digest + " attempt [12]|open " + digest +
	"|reply (GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS|OTHER) [1-5][0-9]{2} " + digest +
	"|reply POST [1-5][0-9]{2} " + digest + " presence (unavailable|" + digest + ")" +
	"|ownership-unrecorded|option " + digest +
	"|(platform( (goal|choice|result|setup|appium-unavailable|missing-control))?|goal|screen|discover (click|goto|fill)) " + digest +
	"|fill (workflow-answer|known-field|required-field) " + digest +
	"|check (required-radio|required-option|required-box) " + digest +
	"|click (submit-form|named-control|progress-control|retry|advised) " + digest +
	"|done expectation-met|stuck (no-control|server-error|unchanged-form))$")

func validBrowser(events []string) bool {
	return len(events) > 0 && len(events) <= 2048 && (strings.HasPrefix(events[0], "task ") || strings.HasPrefix(events[0], "goal ") || strings.HasPrefix(events[0], "platform ")) &&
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

func (f decisionFile) validFor(plan checkPlan, commands bool) bool {
	if plan.workerOnly {
		return f.Version == 4 && len(f.Start) > 0 && len(f.Checks) > 0 && len(f.Browser) == 0 && len(f.ObservedBrowser) == 0 && len(f.Outcomes) == 0 &&
			slices.ContainsFunc(f.Follow, func(d report.Decision) bool { return strings.HasSuffix(d.Action, ": inspect-worker") })
	}
	return f.validPath(commands)
}

func (f decisionFile) validPath(commands bool) bool {
	if len(f.Start) == 0 {
		return false
	}
	if commands {
		return f.Version == 3 && len(f.Checks) > 0 && len(f.Browser) == 0 && len(f.ObservedBrowser) == 0 && len(f.Outcomes) == 0
	}
	return (f.Version == 1 || f.Version == 2) && validBrowser(f.Browser) && len(f.Outcomes) > 0
}

func runDecisions(ctx context.Context, e *Env, opts CheckOptions, save, read string, journey journeyOptions) error {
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
	var baseline string
	guard := &env.DecisionPath{}
	if read != "" {
		body, err := readReplayFile(read)
		if err != nil {
			return replayError(err)
		}
		if replay.Decode(body, &expected) != nil || !expected.validFor(plan, m.ChecksOnly()) || (expected.Verdict != report.VerdictWarn && !report.Known(expected.Verdict)) {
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
		baseline = pathID(string(body))
	}
	if journey.read == "" && !opts.NoCache && !opts.Fresh {
		// Never share work between an ordinary check, a recording and a replay.
		file := save
		if read != "" {
			file = read
		}
		abs, err := filepath.Abs(file)
		if err != nil {
			return replayError(err)
		}
		plan.decisionRun = pathID(fmt.Sprintf("%s\x00%s\x00%d\x00%s", abs, baseline, opts.Attempts, opts.Scope))
	}
	_, selectionErr := selectedAdapter(m, plan)
	plan.offerParts = m.ChecksOnly() && selectionErr == nil && save != "" && plan.decisionRun != "" && journey.save == ""
	if journey.part != "" {
		selections := strings.SplitN(journey.part, "/", 3)
		target := &plan.part
		for _, selection := range selections {
			id, number, _ := strings.Cut(selection, ":")
			n, err := strconv.Atoi(number)
			if !plan.offerParts || len(selections) > 2 || err != nil || n < 1 || !regexp.MustCompile("^[0-9a-f]{64}$").MatchString(id) {
				return replayError(fmt.Errorf("use ID:NUMBER or ID:NUMBER/ID:NUMBER from a stopped local journey"))
			}
			*target = &check.JourneyPart{ID: id, Number: n}
			target = &(*target).Child
		}
	}
	root := repoRoot(path)
	target, err := decisionTarget(root, m, e)
	if err != nil {
		return err
	}
	var adapter string
	if journey.save != "" || journey.read != "" {
		if opts.Scope == "change" && !m.ChecksOnly() {
			plan.pathRoot = root
			plan.pathChange, plan.Priority, err = copiedChange(ctx, root, m)
			if err != nil {
				return replayError(err)
			}
		}
		adapter, err = selectedAdapter(m, plan)
		if err != nil {
			return replayError(err)
		}
		if !m.ChecksOnly() {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, 5*time.Minute)
			defer cancel()
		}
		if journey.read != "" {
			if !m.ChecksOnly() {
				return replayCopiedJourney(ctx, e, target, m, plan, opts, adapter, journey.read)
			}
			return replayJourney(ctx, e, target.Orchestrator, adapter, opts.Scope, journey.read)
		}
		a, err := filepath.Abs(save)
		b, other := filepath.Abs(journey.save)
		if err != nil || other != nil || a == b {
			return replayError(fmt.Errorf("choose separate files for a journey and full decisions"))
		}
		plan.pathSelection = &check.PathSelection{Number: journey.number}
	}
	if opts.Scope == "change" && plan.pathChange == "" {
		profile, _ := target.Change(ctx, env.ChangeOptions{Getenv: target.getenv})
		selected := planForChange(m, os.DirFS(root), profile)
		plan.Priority = selected.Priority
		if !m.ChecksOnly() {
			plan.Migration = selected.Migration
		}
	}
	var tree string
	if !m.ChecksOnly() && len(plan.Only) >= 3 {
		shape := plan
		if shape.Scope == "change" {
			shape.Scope = "app"
		}
		if name, selectErr := selectedAdapter(m, shape); selectErr == nil {
			// Full decisions cover every selected check even on a clean tree.
			// Only exporting a single change path needs service ownership.
			adapter = name
			plan.pathSelection = &check.PathSelection{Number: journey.number, Collect: true}
			tree = routeFingerprint(ctx, root)
		}
	}
	for _, record := range expected.Routes {
		if !record.validRoute(opts, adapter) {
			return replayError(fmt.Errorf("invalid isolated route evidence"))
		}
	}
	out := driveDecisions(ctx, e, target, m, plan, opts, guard)
	if err := couldNotCheck(out); err != nil {
		if out.UpErr == nil && out.stopped != nil && plan.part == nil {
			return interruptedDecision(out, m.ChecksOnly())
		}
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
	var got decisionFile
	if m.ChecksOnly() {
		got, err = commandRecord(out, opts.Attempts)
	} else {
		out.platformCallsUnobserved = out.platformCallsUnobserved || terminalObserved(m, out.Test)
		got, err = decisionRecord(out, opts.Attempts)
		got.Migration = out.recordedMigration(m)
	}
	if err != nil {
		return replayError(err)
	}
	var journeys []check.JourneyCounts
	pending := false
	for _, c := range out.Checks {
		if c.Journey != nil {
			journeys = append(journeys, *c.Journey)
			pending = pending || c.Journey.Pending > 0
		}
	}
	var pathNote string
	var pathErr error
	var copies *copyProgress
	selection := plan.pathSelection
	// Compare discovery itself when the browser or expected write failed.
	// Only a verified starting state can be repeated for isolated deliveries.
	if selection != nil && selection.Collect && !blockedDelivery(out.Checks) && browserAnchor(out.Test) != "" && copyDataPresent(out, m) {
		copies = &copyProgress{Pending: len(selection.Endings), Next: "Finish service exploration before confirming routes."}
		if !pending {
			var key string
			if tree != "" && plan.decisionRun != "" {
				body, err := json.Marshal([]any{tree, setupID(m), opts.Runner, got, selection.Endings})
				if err != nil || routeFingerprint(ctx, root) != tree {
					return replayError(fmt.Errorf("checkout changed during exploration"))
				}
				key = pathID(string(body))
			}
			copies.run(selection.Endings, selection, key, adapter, opts, m, func(record *journeyFile) error {
				return record.confirmCopy(ctx, e, root, m, plan, opts, out)
			})
			if tree != "" && routeFingerprint(ctx, root) != tree {
				return replayError(fmt.Errorf("checkout changed during route confirmation"))
			}
			copies.apply(&got)
			pending = copies.Pending > 0
			if !pending {
				selection.FinishCopies()
			}
			if got.Verdict == report.VerdictFail {
				pathErr = replayExit(&replay.Report{Verdict: "FAIL"})
			}
		}
	}
	if selection != nil && journey.save != "" {
		switch {
		case copies != nil && pending:
			pathNote = "Waiting for isolated route evidence"
		case pending && selection.Saved == nil:
			pathNote = "No path saved: the selected journey has not completed"
		case selection.Saved == nil || !selection.Saved.Valid():
			if m.ChecksOnly() {
				return replayError(fmt.Errorf("no such completed path to save"))
			}
			pathNote = "No path saved: the requested ending is missing or unverified"
			pathErr = silent(aferrors.Coded(aferrors.AFAGT007, "detail", pathNote))
		default:
			record := journeyFile{Format: "single-journey-v1", Scope: pathID(opts.Scope), Check: pathID(adapter), Path: *selection.Saved}
			if copies != nil {
				for _, candidate := range copies.Results {
					if journey.number == 0 && candidate.Copy.Verdict == report.VerdictFail {
						record = candidate
						break
					}
					if sameEnding(candidate.Path, *selection.Saved) {
						record = candidate
					}
				}
				if record.Copy == nil {
					return replayError(fmt.Errorf("missing selected route evidence"))
				}
			} else if !m.ChecksOnly() {
				pathErr = record.confirmCopy(ctx, e, root, m, plan, opts, out)
				if pathErr != nil {
					pathNote = "No path saved: the isolated copy could not verify this ending"
					break
				}
			}
			if err := writeDecisionFile(journey.save, record); err != nil {
				return replayError(err)
			}
			pathNote = "Saved one completed path only. Path result: " + record.Path.Verdict
			if record.Copy != nil {
				pathNote += ". Isolated copy result: " + record.Copy.Verdict
				if record.Copy.Verdict == report.VerdictFail {
					pathErr = replayExit(&replay.Report{Verdict: "FAIL"})
				}
			}
		}
	}
	result := "Saved decisions"
	difference, incomplete := "", ""
	part := plan.part
	if part != nil {
		if part.Parent == nil || part.Child != nil && part.Child.Parent == nil || len(journeys) != 1 {
			if part.Child != nil {
				return replayError(fmt.Errorf("subpart unavailable: check both stopped IDs, inputs and local cache. A call without a saved result cannot be repeated"))
			}
			return replayError(fmt.Errorf("journey part unavailable: check the identifier, number, original command, cache and inputs"))
		}
		pending = true
		result = "Partial journey. No decisions saved or compared"
		difference = part.FirstDifference
		if child := part.Child; child != nil {
			difference = child.FirstDifference
			if child.ParentVerdict == check.VerdictFail || len(child.FailedParts) > 0 {
				got.Verdict = report.VerdictFail
			}
		}
		if part.ParentVerdict == check.VerdictFail || len(part.FailedParts) > 0 || got.Verdict == report.VerdictFail {
			got.Verdict = report.VerdictFail
		} else {
			got.Verdict = report.VerdictBlocked
		}
	} else if pending {
		result = "Unfinished journey. No decisions saved or compared"
	} else if read != "" {
		difference = expected.difference(got)
		result = "Decisions match"
		if difference != "" {
			result = "different"
		} else if got.Health != nil && got.Health.Incomplete {
			result, incomplete = "unverified", "service observations incomplete"
		} else if got.Migration == "incomplete" {
			result, incomplete = "unverified", "migration rehearsal incomplete"
		} else if incomplete = expected.incompleteWrites(got); incomplete != "" {
			result = "unverified"
		}
	} else if err := got.write(save); err != nil {
		return replayError(err)
	}
	events := len(got.Browser)
	if m.ChecksOnly() || plan.workerOnly {
		events = len(got.Follow)
	}
	source := out.Run.EvidenceSource()
	if copies != nil {
		source = strings.TrimSpace(source + " Journey counts describe service paths. Only completed isolated copies repeated the browser, data and delivery checks on their own.")
	}
	if got.Health != nil {
		source = strings.TrimSpace(source + " Service watch: " + got.Health.summary() + ".")
	}
	for _, decision := range got.Follow {
		if strings.HasSuffix(decision.Action, " attempted recovery") {
			source = strings.TrimSpace(source + " " + decision.Action + " after a new application error.")
		}
	}
	if got.PlatformCallsUnobserved {
		source = strings.TrimSpace(source + " Limited replay of observed UI decisions. Outside calls from the platform app were unobserved.")
	}
	if out.Run.Exploration != nil {
		source = strings.TrimSpace(source + " Browser exploration can stop when goal words appear. Untried choices remain unchecked.")
	}
	if slices.ContainsFunc(m.Workflows, func(w schema.Workflow) bool { return w.Control != "" && slices.Contains(plan.Only, w.Name) }) ||
		slices.ContainsFunc(m.TerminalWorkflows, func(w schema.TerminalWorkflow) bool { return w.Control != "" && slices.Contains(plan.Only, w.Name) }) {
		source = strings.TrimSpace(source + " Each platform goal authorizes one input unless the task lists alternative_controls or a terminal task lists nested_controls or follow_controls. Other visible choices remain outside that goal.")
	}
	source = strings.TrimSpace(source + " " + desktopBuildNote(m, out.Test) + replayCoverage(out))
	if e.Out.Format == FormatJSON {
		summary := map[string]any{"comparison": result, "verdict": got.Verdict, "events": events}
		if copies != nil {
			summary["isolatedCopies"] = copies
		}
		if part != nil {
			summary["part"] = part
			summary["partVerdict"] = out.Checks[0].Verdict
		}
		if pathNote != "" {
			summary["savedJourney"] = pathNote
		}
		if len(journeys) > 0 {
			summary["journeys"] = journeys
		}
		if difference != "" {
			summary["firstDifference"] = difference
		} else if incomplete != "" {
			summary["incompleteReason"] = incomplete
		}
		if source != "" {
			summary["evidenceSource"] = source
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
		if copies != nil {
			e.Out.Printf("Isolated copies: %d completed (%d resumed), %d started, %d known pending. %s\n", copies.Completed, copies.Resumed, copies.Started, copies.Pending, copies.Next)
		}
		if pathNote != "" {
			e.Out.Printf("%s.\n", pathNote)
		}
		if part != nil {
			selectedVerdict := out.Checks[0].Verdict
			if child := part.Child; child != nil {
				selectedVerdict = child.ParentVerdict
				e.Out.Printf("Subpart %d of %d: %s. Part %d stopped with %s and %d branches waiting. Finished subparts: %d. Failed subparts: %v. %s\n", child.Number, child.Parts, out.Checks[0].Verdict, part.Number, child.ParentVerdict, child.Parent.Pending, child.FinishedParts, child.FailedParts, child.Warning)
			}
			e.Out.Printf("Part %d of %d: %s. Original stop: %s, %d paths waiting. Finished parts: %d. Failed parts: %v. Not a full recording. %s\n", part.Number, part.Parts, selectedVerdict, part.ParentVerdict, part.Parent.Pending, part.FinishedParts, part.FailedParts, part.Warning)
		}
		for i, c := range journeys {
			e.Out.Printf("Journey %d: %s, %d restored, %d rebuilt on this copy.\n", i+1, c.Summary(), c.Restored, c.Rebuilt)
			if c.Next != "" {
				e.Out.Printf("%s\n", c.Next)
			}
		}
		if source != "" {
			e.Out.Printf("%s\n", source)
		}
	}
	if part != nil && got.Verdict == report.VerdictFail {
		return replayExit(&replay.Report{Verdict: "FAIL"})
	}
	if pathErr != nil {
		if got.Verdict == report.VerdictFail {
			return replayExit(&replay.Report{Verdict: "FAIL"})
		}
		return pathErr
	}
	if pending {
		if err := ciExit(out.Run); err != nil {
			return err
		}
		return silent(aferrors.Coded(aferrors.AFAGT007, "detail", "journey paths are pending"))
	}
	if difference != "" {
		return replayExit(&replay.Report{Verdict: "FAIL"})
	}
	if incomplete != "" && got.Verdict != report.VerdictFail {
		return silent(aferrors.Coded(aferrors.AFAGT007, "detail", incomplete))
	}
	if got.PlatformCallsUnobserved && got.Verdict == report.VerdictBlocked {
		return silent(aferrors.Coded(aferrors.AFAGT007, "detail", "a required platform task or service check lacks evidence"))
	}
	return decisionExit(m, plan, out, got.Verdict, e.Clock.Now())
}

// decisionExit is how a comparison ends when nothing differed. An exploration whose
// goals were seen says that the same things happened again, and not that the app is
// right, so it never ends as a pass.
func decisionExit(m *schema.Manifest, plan checkPlan, out *checked, verdict string, now time.Time) error {
	if m.ChecksOnly() || plan.workerOnly {
		return ciExit(out.Run)
	}
	_, checkFailure := checksVerdict(m, out.Checks, now)
	seen := out.Run.Exploration != nil && verdict == report.VerdictUnverified
	if err := testVerdict(out.Test, checkFailure, seen); err != nil {
		return err
	}
	if err := ciExit(out.Run); err != nil || !seen {
		return err
	}
	return silent(aferrors.Coded(aferrors.AFAGT007, "detail", "the exploration saw its goals, and only a task with an expectation can say that the app is right"))
}

func decisionPlan(m *schema.Manifest, opts CheckOptions) (checkPlan, error) {
	p, err := scopePlan(m, opts)
	if err != nil {
		return p, err
	}
	if m.ChecksOnly() {
		for _, c := range m.Checks {
			if p.Feature != "" && !slices.Contains(p.Checks, c.Name) {
				continue
			}
			if !check.IsJourney(c.Args) || c.Service != "" || c.Image != "" {
				return p, fmt.Errorf("every selected check must be a local journey adapter")
			}
		}
		p.Scope = opts.Scope
		return p, nil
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
	if len(m.TerminalWorkflows)+len(m.Workflows) > 32 || m.Diversity != nil {
		return p, fmt.Errorf("use at most 32 tasks without agent diversity")
	}
	var names []string
	for _, w := range m.TerminalWorkflows {
		if p.Feature == "" || env.InFeature(w.Name, p.Feature) {
			names = append(names, w.Name)
		}
	}
	for _, w := range m.Workflows {
		if p.Feature != "" && !env.InFeature(w.Name, p.Feature) {
			continue
		}
		if w.Budget != nil && w.Budget.Steps > 64 {
			return p, fmt.Errorf("use tasks of at most 64 steps")
		}
		names = append(names, w.Name)
	}
	if len(names) == 0 && (m.Explore == nil || !m.Explore.Enabled) && m.HasPostgres() && len(m.Invariants) == 0 {
		for _, c := range m.Checks {
			if p.Feature != "" && !env.InFeature(c.Name, p.Feature) {
				continue
			}
			if c.Service == "" || !check.FollowsOutbox(c.Args) {
				return p, fmt.Errorf("without tasks, select only direct PostgreSQL worker checks")
			}
			names = append(names, c.Name)
		}
		if len(names) > 0 {
			timing := p.Feature == "" && m.AutomaticLoad()
			return checkPlan{Scope: opts.Scope, Feature: p.Feature, Only: names, Checks: names, workerOnly: true, Migration: p.Migration, AutomaticLoad: timing, Load: timing}, nil
		}
	}
	if len(names) == 0 {
		if len(m.Workflows) != 0 || p.Feature != "" || m.Explore == nil || !m.Explore.Enabled || len(m.Explore.Goals) == 0 || len(m.Explore.Goals) > 32 {
			return p, fmt.Errorf("no tasks in this scope or unsupported number of exploration goals")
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
	return checkPlan{Scope: opts.Scope, Feature: p.Feature, App: true, Migration: p.Migration, Only: names, Checks: names}, nil
}

// Only copy counts from the runner. The rest of a step or missing item
// can include private screen text.
var untriedCount = regexp.MustCompile(`^Visible choices left untried across visited pages: ([1-9][0-9]{0,8})\.$`)
var outsideCount = regexp.MustCompile(`^Other (visible controls|menu entries) outside this goal: ([1-9][0-9]{0,8})\.$`)

func replayCoverage(out *checked) string {
	var notes strings.Builder
	if goals := out.Run.Exploration; goals != nil {
		for i, goal := range goals.Results {
			for _, missing := range goal.Missing {
				if count := untriedCount.FindStringSubmatch(missing); count != nil {
					fmt.Fprintf(&notes, " Browser goal %d, untried choices: %s.", i+1, count[1])
				}
			}
		}
	}
	if out.Test != nil {
		for i, task := range out.Test.Results {
			if len(task.ControlLeaves) > 0 {
				for j, leaf := range task.ControlLeaves {
					if j < 8 && (report.Known(leaf.Status) || leaf.Status == "changed" || leaf.Status == "not-run") {
						fmt.Fprintf(&notes, " Task %d, approved path %d: %s.", i+1, j+1, leaf.Status)
					}
				}
			} else {
				for j, verdict := range task.ControlVerdicts {
					if j < 8 && report.Known(verdict) {
						fmt.Fprintf(&notes, " Task %d, opening choice %d: %s.", i+1, j+1, verdict)
					}
				}
			}
			for _, step := range task.Steps {
				if count := outsideCount.FindStringSubmatch(step); count != nil {
					fmt.Fprintf(&notes, " Task %d, %s outside this goal: %s.", i+1, count[1], count[2])
				}
			}
		}
	}
	return notes.String()
}

func interruptedDecision(out *checked, checksOnly bool) error {
	for _, result := range out.Checks {
		c := result.Journey
		if c == nil || !c.Stopped {
			continue
		}
		if clean := out.Run.Cleanup; !checksOnly && (clean == nil || clean.Error != "" || len(clean.Pending) > 0) {
			left := "unknown"
			if clean != nil {
				left = fmt.Sprint(len(clean.Pending))
			}
			failure := aferrors.Coded(aferrors.AFRUN030, "count", left)
			failure.Entry.Message = "Journey interrupted. Could not confirm removal of the app copy."
			failure.Entry.NextStep = "Check the remaining resources and run 'af down' before trying again."
			return failure
		}
		detail := fmt.Sprintf("Journey %s was interrupted. %d paths completed, %d branches pending. No decisions saved or compared.", result.Name, c.Completed, c.Pending)
		failure := aferrors.Coded(aferrors.AFAGT007, "detail", detail)
		failure.Entry.Message = "{detail}"
		failure.Entry.NextStep = "No usable checkpoint confirmed. Check the declared inputs and local cache, then start again."
		if c.SavedPrefixes > 0 {
			failure.Entry.NextStep = fmt.Sprintf("Checkpoint saved for %d calls. Repeat the same command in the same checkout with unchanged inputs and cache. The engine will resume only if the checkpoint still matches and the fresh copy verifies earlier work.", c.SavedPrefixes)
		}
		return failure
	}
	return out.stopped
}

func decisionTarget(root string, m *schema.Manifest, e *Env) (liveTarget, error) {
	offline := func(string) string { return "" }
	o, err := env.New(env.Options{Root: root, Manifest: m, Branch: "path-" + rand.Text(), Clock: e.Clock, Redactor: e.Redactor, Secrets: secrets.NewChain(), Getenv: offline})
	return liveTarget{Orchestrator: o, getenv: offline, workingTree: true}, err
}

func driveDecisions(ctx context.Context, e *Env, o checkTarget, m *schema.Manifest, p checkPlan, opts CheckOptions, guard *env.DecisionPath) *checked {
	const budget = 5 * time.Minute
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	return runChangeCheck(ctx, e, o, m, checkOptions{command: "af test", plan: p, runner: opts.Runner, timeout: budget, decisions: guard,
		throwaway: true, fresh: true, noCache: !m.ChecksOnly() || p.decisionRun == "", oneAtATime: true, quietRows: true, attempts: opts.Attempts, concurrency: 1})
}

// Keep the policy exit separate from the application result. Missing
// evidence can block a merge even when no application failure was seen.
func decisionVerdict(run report.Run) string {
	if run.Verdict() != report.VerdictFail {
		return run.Verdict()
	}
	for _, finding := range run.Findings {
		if finding.Level == report.LevelFail && finding.Rule != ruleUnevaluated && finding.Rule != ruleWorkflowsUnverified && finding.Rule != servicehealth.RuleNotChecked {
			return report.VerdictFail
		}
	}
	run.Findings = nil
	if run.Verdict() == report.VerdictFail {
		return report.VerdictFail
	}
	return report.VerdictBlocked
}

// Host adapters rebuild their own copies. Record only validated journey
// steps, never the command, its output, or a diagnostic from the host.
func commandRecord(out *checked, attempts int) (decisionFile, error) {
	f := decisionFile{Version: 3, Scope: pathID(out.Run.Scope), Attempts: attempts, Verdict: decisionVerdict(out.Run)}
	if len(out.Checks) == 0 {
		return f, fmt.Errorf("no journey ran")
	}
	for _, c := range out.Checks {
		if !report.Known(c.Verdict) {
			return f, fmt.Errorf("unknown journey result")
		}
		id := pathID(c.Name)
		f.Start = append(f.Start, report.Decision{Action: "Run journey", Why: id})
		for _, step := range c.Timeline {
			// A fresh comparison may take a different number of invocations.
			if c.Journey != nil && step.Action == "Resume journey" {
				continue
			}
			if c.Journey != nil && step.Action == "Finish journey" {
				counts := *c.Journey
				counts.Started += counts.Restored
				step.Why = counts.Summary()
			}
			f.Follow = append(f.Follow, report.Decision{Action: id + ": " + step.Action, Why: step.Why})
		}
		f.Checks = append(f.Checks, fmt.Sprintf("%s %s %d", id, c.Verdict, c.ExitCode))
	}
	return f, nil
}

func desktopBuildNote(m *schema.Manifest, r *env.TestReport) string {
	if r != nil {
		for _, w := range m.Workflows {
			if w.Surface == schema.SurfaceDesktop && slices.ContainsFunc(r.Results, func(result env.WorkflowResult) bool {
				return result.Workflow == w.Name
			}) {
				return "Desktop tasks use the configured host app. Separate copies can share its build and local files."
			}
		}
	}
	return ""
}

// A terminal can issue its own requests even when the browser proxy is
// healthy. This disclosure is independent of the browser capture gate.
func terminalObserved(m *schema.Manifest, r *env.TestReport) bool {
	if r == nil {
		return false
	}
	observed := func(name string) bool {
		return slices.ContainsFunc(r.Results, func(result env.WorkflowResult) bool { return result.Workflow == name })
	}
	return slices.ContainsFunc(m.Workflows, func(w schema.Workflow) bool {
		return w.Surface == schema.SurfaceTerminal && observed(w.Name)
	}) || slices.ContainsFunc(m.TerminalWorkflows, func(w schema.TerminalWorkflow) bool {
		return observed(w.Name)
	})
}

// Native clients do not route their traffic through the service proxy. Keep
// the local proxy requirement and never waive a missing browser gate.
func platformObservation(m *schema.Manifest, r *env.TestReport) bool {
	if r == nil || len(r.PathEvents) == 0 || len(r.Results) == 0 {
		return false
	}
	for _, event := range r.PathEvents {
		if !strings.HasPrefix(event, "platform ") {
			return false
		}
	}
	return slices.ContainsFunc(m.Workflows, func(w schema.Workflow) bool {
		switch w.Surface {
		case schema.SurfaceDesktop, schema.SurfaceIOS, schema.SurfaceAndroid:
			return slices.ContainsFunc(r.Results, func(result env.WorkflowResult) bool { return result.Workflow == w.Name })
		}
		return false
	})
}

func decisionRecord(out *checked, attempts int) (decisionFile, error) {
	r := out.Test
	run := out.Run
	var f decisionFile
	if run.Cleanup == nil || run.Cleanup.Error != "" || len(run.Cleanup.Pending) > 0 {
		return f, fmt.Errorf("could not confirm removal of the app copy")
	}
	if out.Plan.workerOnly {
		if len(out.Checks) == 0 || len(out.Checks) != len(out.Plan.Checks) || out.pathStart < 1 || out.pathStart >= len(run.Decisions) {
			return f, fmt.Errorf("missing PostgreSQL worker decisions")
		}
		f = decisionFile{Version: 4, Scope: pathID(run.Scope), Attempts: attempts, Start: run.Decisions[:out.pathStart], Follow: run.Decisions[out.pathStart:], Verdict: decisionVerdict(run)}
		for _, c := range out.Checks {
			if !c.DirectOutbox || len(c.Timeline) == 0 || !report.Known(c.Verdict) {
				return f, fmt.Errorf("missing PostgreSQL worker result")
			}
			f.Checks = append(f.Checks, fmt.Sprintf("%s %s %d", pathID(c.Name), c.Verdict, c.ExitCode))
		}
		if !f.validFor(out.Plan, false) {
			return f, fmt.Errorf("missing worker observation")
		}
		f.addServices(out)
		return f, nil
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
	f.PlatformCallsUnobserved = out.platformCallsUnobserved
	if f.PlatformCallsUnobserved && f.Verdict != report.VerdictFail {
		if rules, checks := run.Unevaluated(); rules+checks > 0 || run.RequiredBlocked > 0 {
			f.Verdict = report.VerdictBlocked
		}
	}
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
	f.addServices(out)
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

// Keep the watch separate from proxy replies. Never save logs, timestamps,
// runtime errors or container identifiers in a shared recording.
type decisionHealth struct {
	Observations []string `json:"observations"`
	Incomplete   bool     `json:"incomplete,omitempty"`
}

func observedHealth(m *schema.Manifest, r servicehealth.Reading) *decisionHealth {
	h := &decisionHealth{}
	for _, s := range m.Services {
		if s.IsHTTPCron() {
			continue
		}
		state := "observed"
		if !r.Services[s.Name] {
			if s.Optional || s.Kind == schema.ServiceCron {
				continue
			}
			state = "unobserved"
			h.Incomplete = true
		}
		h.Observations = append(h.Observations, pathID(s.Name)+" "+state)
	}
	for _, u := range r.Unread {
		h.Incomplete = true
		h.Observations = append(h.Observations, pathID(u.Service)+" unread")
	}
	for _, e := range r.Events {
		if e.Count > 0 {
			h.Observations = append(h.Observations, fmt.Sprintf("%s %s exit=%d count=%d restarts=%d", pathID(e.Service), e.Rule, e.ExitCode, e.Count, e.Restarts))
		}
	}
	slices.Sort(h.Observations)
	return h
}

// The saved side is untrusted. Only describe known outcomes and numbers.
var healthEvent = regexp.MustCompile("^" + digest + ` service\.(crashed|stopped|out_of_memory|logged_crash) exit=(-?[0-9]{1,10}) count=[0-9]+ restarts=[0-9]+$`)

func (h *decisionHealth) summary() string {
	for _, observation := range h.Observations {
		if parts := healthEvent.FindStringSubmatch(observation); parts != nil {
			switch parts[1] {
			case "logged_crash":
				return "logged crash"
			case "out_of_memory":
				return "out of memory"
			default:
				return parts[1] + " with exit code " + parts[2]
			}
		}
	}
	if h.Incomplete {
		return "incomplete observations"
	}
	return "no service incident observed"
}

func (f *decisionFile) addServices(out *checked) {
	f.Health = out.pathHealth
	if f.Health != nil && f.Health.Incomplete && f.Verdict != report.VerdictFail {
		f.Verdict = report.VerdictBlocked
	}
	for _, s := range out.pathServices {
		f.Services = append(f.Services, fmt.Sprintf("%s %d blocked=%t error=%t", pathID(fmt.Sprintf("%s %s:%d %s %s", s.Method, s.Host, s.Port, s.Path, s.Mode)), s.Status, !s.Allowed, s.Error != ""))
	}
}

func (f decisionFile) write(path string) error {
	return writeDecisionFile(path, f)
}

func writeDecisionFile(path string, f any) error {
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil || len(b) > replay.MaxBytes {
		return fmt.Errorf("decision file exceeds the size limit")
	}
	file, err := privatefs.CreateExclusive(path)
	if _, single := f.(journeyFile); single && os.IsExist(err) {
		// Continuing a recording can select the same completed path again.
		// Preserve the original bytes and refuse any different destination.
		if info, statErr := os.Lstat(path); statErr == nil && info.Mode().IsRegular() {
			if existing, readErr := readReplayFile(path); readErr == nil && bytes.Equal(existing, b) {
				return nil
			}
		}
	}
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

var deliveryExit = regexp.MustCompile(`(?:^|, )the delivery command exited with status (-?[0-9]{1,3})(?:,| |$)`)

func deliveryObservation(reason string) string {
	switch reason {
	case "the delivery command did not start (blocked)":
		return "did not start"
	case "the delivery command did not confirm completion (blocked)":
		return "completion unconfirmed"
	case "the delivery command timed out (fail)":
		return "timed out"
	}
	if match := deliveryExit.FindStringSubmatch(reason); match != nil {
		return "exit status " + match[1]
	}
	if counts := outboxCounts.FindStringSubmatch(reason); counts != nil {
		return counts[1]
	}
	return ""
}

var outboxView = regexp.MustCompile(`^direct PostgreSQL outbox event=[a-f0-9]{64} pending=[0-9]{1,19} delivered=[0-9]{1,19} view=([a-f0-9]{64})(?:,| )`)

const notificationLabels = `(matched|wrong order|wrong recipient|changed target|duplicate delivery|missing delivery|pending|unverified|count mismatch)`

var branchNotificationResult = regexp.MustCompile(`[.] Direct PostgreSQL notification=` + notificationLabels + `$`)
var recoveryChoice = regexp.MustCompile(`(?:^|: | / )(retry|wait) / recover(?: / inspect-payment)?$`)

var notificationResult = regexp.MustCompile(`, notification=` + notificationLabels + `(?:,| [(])`)

// Only return fixed labels. A saved decision file is untrusted.
func overlapObservation(why string) string {
	_, rest, found := strings.Cut(why, ". Required PostgreSQL overlap ")
	if !found {
		return ""
	}
	for _, label := range []string{"observed with a lock wait", "observed", "not observed", "unavailable", "for two actors"} {
		if rest == label || strings.HasPrefix(rest, label+" (") || strings.HasPrefix(rest, label+". Next ") {
			return label
		}
	}
	return "unavailable"
}

func notificationObservation(reason string) string {
	if reason == "order or notification evidence unavailable (blocked)" {
		return "unverified"
	}
	if m := branchNotificationResult.FindStringSubmatch(reason); m != nil {
		return m[1]
	}
	if !outboxView.MatchString(reason) {
		return ""
	}
	if m := notificationResult.FindStringSubmatch(reason); m != nil {
		return m[1]
	}
	return "counts only"
}

var outboxCounts = regexp.MustCompile(`^direct PostgreSQL outbox event=[a-f0-9]{64} (pending=[0-9]{1,19} delivered=[0-9]{1,19})(?:,| )`)

var workerFact = regexp.MustCompile(`^(single|duplicate|missing)(?:, job=([0-9]{1,5}))?(, posts=[0-9]{1,5}, retries=[0-9]{1,5}, rows=[0-9]{1,5})? [(](pass|fail|blocked)[)]$`)

// Older journey traces used the same observation without the source label.
// Keep the transport, effect counts and event fingerprints significant.
func comparisonReason(why string) string {
	const label = "adapter-reported effects, "
	for _, prefix := range []string{"simulation, ", "local HTTP, ", ""} {
		if observation, ok := strings.CutPrefix(why, prefix+label); ok {
			return prefix + observation
		}
	}
	return why
}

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
	for i, step := range g.Follow {
		if state := overlapObservation(step.Why); state == "unavailable" || state == "not observed" {
			return fmt.Sprintf("required PostgreSQL overlap at follow-up %d: %s", i+1, state)
		}
		if notificationObservation(step.Why) == "unverified" {
			return fmt.Sprintf("notification at follow-up %d: order or recipient evidence unavailable", i+1)
		}
	}
	return ""
}

// Keep SQL, filenames, timings and database error text out of recordings.
func (out *checked) recordedMigration(m *schema.Manifest) string {
	cfg := insights.Configure(m.Insights)
	if out.Plan.featureMigration || out.Plan.Migration && cfg.Enabled && cfg.MigrationRehearsal {
		return migrationOutcome(out.Run)
	}
	return ""
}

func migrationOutcome(run report.Run) string {
	m := run.Migration
	incomplete := m == nil || m.Interrupted || m.Skipped > 0
	var findings []string
	for _, f := range run.Findings {
		if !strings.HasPrefix(f.Rule, "migration_") {
			continue
		}
		if f.Rule == ruleMigrationFailed && !f.NotChecked {
			return "failed"
		}
		incomplete = incomplete || f.NotChecked
		findings = append(findings, fmt.Sprintf("%s:%s:%d", f.Rule, f.Level, f.Count))
	}
	if incomplete {
		return "incomplete"
	}
	if slices.Contains(m.Notes, insights.NoMigrations) {
		return "none"
	}
	if m.Tool == "" {
		return "incomplete"
	}
	slices.Sort(findings)
	return strings.Join(append([]string{fmt.Sprintf("completed (pending: %d)", m.Pending)}, findings...), ", ")
}

func (f decisionFile) difference(g decisionFile) string {
	if f.Migration != g.Migration {
		if f.Migration == "" {
			return "no saved migration rehearsal evidence. Save new decisions on the original checkout before comparing"
		}
		if g.Migration == "" {
			return "migration rehearsal missing from replay"
		}
		if f.Migration == "incomplete" || g.Migration == "incomplete" {
			return "migration rehearsal incomplete in one run"
		}
		return "migration rehearsal outcome changed"
	}
	if f.PlatformCallsUnobserved != g.PlatformCallsUnobserved {
		return "platform outside-call coverage changed"
	}
	if f.Health == nil && g.Health != nil {
		return "no saved service health evidence. Save new decisions on the original checkout before comparing"
	}
	if f.Health != nil && g.Health == nil {
		return "service health evidence missing from replay"
	}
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
	if f.Health != nil && (f.Health.Incomplete != g.Health.Incomplete || !slices.Equal(f.Health.Observations, g.Health.Observations)) {
		if f.Health.summary() == g.Health.summary() {
			return "service health changed: different services, incident counts or restarts"
		}
		return "service health changed: expected " + f.Health.summary() + ", got " + g.Health.summary()
	}
	for i := range min(len(f.Follow), len(g.Follow)) {
		before, after := f.Follow[i], g.Follow[i]
		before.Why = comparisonReason(before.Why)
		after.Why = comparisonReason(after.Why)
		if before == after {
			continue
		}
		// The saved file is untrusted. Only repeat fixed labels and HTTP codes.
		a, b := alternativeReply.FindStringSubmatch(before.Action), alternativeReply.FindStringSubmatch(after.Action)
		if a != nil && b != nil && a[1] == b[1] && a[2] != b[2] {
			return fmt.Sprintf("%s: expected %s, got %s", b[1], a[2], b[2])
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
		oldView, newView := outboxView.FindStringSubmatch(before.Why), outboxView.FindStringSubmatch(after.Why)
		if oldView != nil && newView != nil && oldView[1] != newView[1] {
			return fmt.Sprintf("PostgreSQL delivery view definition changed at follow-up %d", i+1)
		}
		oldCounts, newCounts := outboxCounts.FindStringSubmatch(before.Why), outboxCounts.FindStringSubmatch(after.Why)
		if oldCounts != nil && newCounts != nil && oldCounts[1] != newCounts[1] {
			return fmt.Sprintf("PostgreSQL view at follow-up %d: expected %s, got %s", i+1, oldCounts[1], newCounts[1])
		}
		if old, now := overlapObservation(before.Why), overlapObservation(after.Why); old != now {
			if old == "" || now == "" {
				return fmt.Sprintf("required PostgreSQL overlap evidence added or removed at follow-up %d", i+1)
			}
			return fmt.Sprintf("PostgreSQL overlap at follow-up %d: expected %s, got %s", i+1, old, now)
		}
		oldNotification, newNotification := notificationObservation(before.Why), notificationObservation(after.Why)
		if choice := recoveryChoice.FindStringSubmatch(after.Action); choice != nil && before.Action == after.Action && oldNotification != newNotification {
			if oldNotification == "" {
				oldNotification = "not recorded"
			}
			if newNotification == "" {
				newNotification = "not recorded"
			}
			return fmt.Sprintf("%s recovery notification at follow-up %d: expected %s, got %s", choice[1], i+1, oldNotification, newNotification)
		}
		if oldNotification != "" && newNotification != "" && oldNotification != newNotification {
			return fmt.Sprintf("notification at follow-up %d: expected %s, got %s", i+1, oldNotification, newNotification)
		}
		worker := strings.HasSuffix(after.Action, ": inspect-worker") || strings.HasSuffix(after.Action, " / inspect-worker")
		if before.Action == after.Action && worker {
			expected, actual := deliveryObservation(before.Why), deliveryObservation(after.Why)
			if expected != "" && actual != "" && expected != actual {
				return fmt.Sprintf("delivery worker at follow-up %d: expected %s, got %s", i+1, expected, actual)
			}
			oldFact, newFact := workerFact.FindStringSubmatch(before.Why), workerFact.FindStringSubmatch(after.Why)
			if oldFact != nil && newFact != nil {
				var details []string
				if oldFact[1] != newFact[1] {
					details = append(details, fmt.Sprintf("expected %s, got %s", oldFact[1], newFact[1]))
				}
				if oldFact[2] != "" && newFact[2] != "" && oldFact[2] != newFact[2] {
					details = append(details, fmt.Sprintf("adapter-reported worker count (job) expected %s, got %s", oldFact[2], newFact[2]))
				}
				if len(details) > 0 {
					return fmt.Sprintf("worker observation at follow-up %d: %s", i+1, strings.Join(details, ". "))
				}
			}
		}
		return fmt.Sprintf("follow-up %d action or reason changed", i+1)
	}
	// An explicit empty list records a run that needed no follow-up.
	if f.Follow == nil && len(g.Follow) > 0 && len(f.Browser) > 0 {
		return fmt.Sprintf("follow-up 1: no saved follow-up evidence, current run recorded %d decisions. Save new decisions on the original checkout before comparing", len(g.Follow))
	}
	if len(f.Follow) != len(g.Follow) {
		// This decision follows the check that triggered it, not the other way around.
		short, long := f.Follow, g.Follow
		if len(short) > len(long) {
			short, long = long, short
		}
		if len(long) == len(short)+1 && long[len(short)].Action == remainingChecksAction && long[len(short)].Why == remainingChecksReason {
			if diff := changedCheckVerdict(f.Checks, g.Checks); diff != "" {
				return diff
			}
		}
		return fmt.Sprintf("follow-up %d missing or extra", min(len(f.Follow), len(g.Follow))+1)
	}
	if diff := firstEvent("page error", f.PageErrors, g.PageErrors); diff != "" {
		return diff
	}
	if diff := changedCheckVerdict(f.Checks, g.Checks); diff != "" {
		return diff
	}
	if diff := firstEvent("service check", f.Checks, g.Checks); diff != "" {
		return diff
	}
	if diff := copyDifference(f.Routes, g.Routes); diff != "" {
		return diff
	}
	if f.Verdict != g.Verdict {
		return "app result changed"
	}
	return ""
}

var checkObservation = regexp.MustCompile(`^(` + digest + `) (pass|fail|blocked) -?[0-9]+$`)

// Never quote check names or arbitrary text from a recording.
func changedCheckVerdict(saved, current []string) string {
	for i := range min(len(saved), len(current)) {
		if saved[i] == current[i] {
			continue
		}
		a := checkObservation.FindStringSubmatch(saved[i])
		b := checkObservation.FindStringSubmatch(current[i])
		if a == nil || b == nil || a[1] != b[1] || a[2] == b[2] {
			break
		}
		return fmt.Sprintf("service check %d: expected %s, got %s", i+1, a[2], b[2])
	}
	return ""
}

func firstEvent(name string, a, b []string) string {
	for i := range min(len(a), len(b)) {
		if a[i] != b[i] {
			if name == "browser" {
				if strings.HasPrefix(b[i], "platform ") || strings.HasPrefix(a[i], "platform ") {
					if strings.HasPrefix(b[i], "platform appium-unavailable ") {
						return fmt.Sprintf("platform event %d: Appium unavailable or not ready before launch", i+1)
					}
					if strings.HasPrefix(a[i], "platform appium-unavailable ") && strings.HasPrefix(b[i], "platform goal ") {
						return fmt.Sprintf("platform event %d: Appium is now ready", i+1)
					}
					goal := 0
					control := "opening control"
					for index, event := range b[:i+1] {
						if strings.HasPrefix(event, "platform goal ") {
							goal++
							control = "opening control"
						} else if index < i && strings.HasPrefix(event, "platform choice ") {
							control = "next control"
						}
					}
					if goal > 0 {
						if strings.HasPrefix(b[i], "platform missing-control ") {
							return fmt.Sprintf("platform event %d: configured goal %d, %s missing or ambiguous before click", i+1, goal, control)
						}
						if strings.HasPrefix(a[i], "platform missing-control ") && strings.HasPrefix(b[i], "platform choice ") {
							return fmt.Sprintf("platform event %d: configured goal %d, %s now available", i+1, goal, control)
						}
						for _, stage := range []string{"goal", "choice", "result", "setup"} {
							if strings.HasPrefix(b[i], "platform "+stage+" ") {
								return fmt.Sprintf("platform event %d: configured goal %d, %s observation changed", i+1, goal, stage)
							}
						}
					}
					return fmt.Sprintf("platform event %d: task, screen or choice changed", i+1)
				}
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

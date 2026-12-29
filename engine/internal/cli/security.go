package cli

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/security"
	"github.com/antifailure/antifailure/engine/internal/security/sideeffect"
	"github.com/antifailure/antifailure/engine/pkg/edition"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// changeReader is the part of the orchestrator the security collector needs: a
// diff classified against the manifest, and the messages the run captured.
//
// It is an interface for the reason exploreConfigured takes an explorer rather
// than the orchestrator itself: a call site reachable only through Docker is a
// call site nothing can assert, and this collector is the whole point of the
// lane, so it has a test that stands up a fake reader instead of an
// environment. *env.Orchestrator satisfies it.
type changeReader interface {
	Change(ctx context.Context, opts env.ChangeOptions) (*change.Profile, error)
	Messages(ctx context.Context, limit int) ([]local.Message, error)
	// DependencyFiles is the changed dependency manifests and lockfiles with
	// their added lines, which the supply_chain family reads. It reads the same
	// diff Change classifies; the profile Change returns keeps the added lines
	// off, so a family that reasons about what a dependency change adds needs
	// this beside it.
	DependencyFiles(ctx context.Context, opts env.ChangeOptions) ([]change.File, error)
	// RepoReader reads whole files on both sides of the same diff.
	RepoReader(ctx context.Context, opts env.ChangeOptions) (func(path string, base bool) (string, bool, error), error)
	// BaselineTwin brings a second environment up from the base revision and
	// drives it, so the side_effect family can diff what this change made against
	// what the base branch made. It is on the interface, not called through the
	// concrete orchestrator, so the collector's before/after wiring can be tested
	// with a fake base twin rather than only through Docker, the same reason
	// Change and Messages are here.
	BaselineTwin(ctx context.Context, opts env.BaselineTwinOptions) (*env.BaselineTwin, error)
}

// securityFindings runs the registered security families against the change and
// returns their findings, in one place, so a security finding is an ordinary
// report.Finding that rides the same verdict, exit code, pull request comment
// and MCP surface as everything else.
//
// This is the collector the whole security suite plugs into, and its failure to
// exist was the gap this lane closes: the security contract shipped with a
// Family interface, a registry and a read tool, and NOTHING ever called Probe,
// so the entire suite was capability that looked shipped and did nothing. Here
// is the call site. It is wired into ci's finish in one append line, beside the
// migration, egress, masking, load and cleanup collectors.
//
// It runs while the environment is still up, before teardown, because the
// active families (authz, injection) drive the twin at Env.BaseURL and the
// reader families (ssrf, side_effect, canary_leak) read what the run captured.
// The findings it returns are appended after teardown with the rest, exactly as
// the migration findings are computed during the run and appended in finish.
//
// Nothing here fails the run on its own account: a change the router cannot read
// and a family that cannot complete are both recorded as notes and produce no
// finding, because a gap in our tooling is a fact about us and must never redden
// somebody's build. Only a family that PROVES something about the change emits a
// finding, and that finding's level and exit are the manifest's and the
// family's to decide, not this collector's.
//
// The edition boundary is enforced HERE, at the Probe call site, and nowhere
// else: a family the edition does not license is skipped with a note that names
// the feature, never dropped from the registry, so an unlicensed family and one
// that found nothing never look the same. The security package imports nothing
// under ee for exactly this reason; the licence check lives in the command.
func securityFindings(
	ctx context.Context,
	e *Env,
	o changeReader,
	reg *security.Registry,
	gate report.Policy,
	run *report.Run,
	m *schema.Manifest,
	decisions []local.Decision,
	head string,
	runner string,
	baseTTL time.Duration,
) []report.Finding {
	// No family, no work: the spine ships an empty registry, and until a family
	// lands this returns immediately without reading the diff or the twin, so
	// the product plans and reports exactly as it did before a security family
	// existed. This is also what keeps a docs-only or configuration-only change
	// paying nothing for a suite none of its files routed.
	if reg == nil || len(reg.Families()) == 0 {
		return nil
	}

	profile, err := o.Change(ctx, env.ChangeOptions{Head: head, Getenv: e.Getenv})
	if err != nil {
		// The router could not read the change, which is not evidence about the
		// change. It is said in a note and no security check runs, the same way
		// a load run that could not complete is a note rather than a failure.
		run.Notes = append(run.Notes,
			"the security router could not read the change, so no security check ran: "+err.Error())
		return nil
	}

	selections := security.Select(reg, profile)
	if len(selections) == 0 {
		return nil
	}

	// The reader artifacts, gathered once and handed to every family. Messages
	// are read here, while the twin is up; the decisions were already read for
	// the egress summary and are passed in rather than fetched twice; the
	// browser evidence is folded out of what exploration already captured.
	//
	// All three of these are sourced now, each honestly absent when its data is
	// not present. Routes is sourced from what the browsers of the run reached:
	// observedRoutes returns the routes the browser reached and nil when there
	// no browser reached anything, which the injection family reads as
	// UNAVAILABLE rather than as a clean pass. Observations are folded out of
	// what the exploration recorded: the runner emits a structured per-persona
	// reading for each object it reached across an ownership boundary, and
	// observationsFrom collects them into the candidate artifact the authz
	// differential reads, nil when no such reading was made, which authz fails
	// closed on rather than reading as "no violation". The base twin is built
	// here, but only when a selected family reads it and only when there is a
	// change to compare: baselineArtifact returns nil for a change that routes
	// no baseline reader, which a reader reads as "not measured" and skips its
	// comparison rather than diffing against a base of zero. Nil here is absent,
	// never a misleading empty.
	messages, messagesErr := o.Messages(ctx, securityLogLimit)
	compared := baselineArtifact(ctx, e, o, selections, run, m, runner, baseTTL)
	if messagesErr != nil && compared.wanted {
		compared.changeDidLess = append(compared.changeDidLess, "what the change sent could not be read: "+messagesErr.Error())
	}
	artifacts := security.RunArtifacts{
		Decisions: decisions,
		Messages:  messages,
		Observations: mergeObservations(
			observationsFrom(run.Exploration), observationsFrom(run.AccessProbe)),
		Evidence: explorationEvidence(run.Exploration),
		Routes:   observedRoutes(run),
		Baseline: compared.base,
		// The dependency diff, read only when the change touched the dependency
		// surface, so a code-only change does not pay for a second read of the
		// diff. Nil otherwise, which the supply family reads as "not measured".
		DependencyFiles: dependencyArtifacts(ctx, o, e, profile, head, run),
	}
	if artifacts.DependencyFiles != nil {
		artifacts.RepoFile = repoFile(ctx, o, e, head, run)
	}

	base := security.Input{
		Env:    security.Environment{BaseURL: run.URL},
		Golden: withOwnerOnly(goldenFromManifest(m), run, m),
		Policy: resolveSecurityPolicy(gate, reg),
		Clock:  e.Clock,
	}

	var out []report.Finding
	for _, sel := range selections {
		fam := sel.Family
		if feature := fam.Licensed(); feature != "" && !edition.Permits(ctx, feature) {
			// Refused, not absent. The family stays in the plan and this run
			// records that the edition withheld it, naming the feature, so a
			// reader can tell "not licensed here" from "ran and found nothing".
			run.Notes = append(run.Notes, fmt.Sprintf(
				"the %s security family was not run: this edition does not license %q.",
				fam.Name(), feature))
			continue
		}

		in := base
		in.Targets = sel.Targets
		in = in.WithRunArtifacts(artifacts)

		findings, probeErr := fam.Probe(ctx, in)
		if probeErr != nil {
			// A blocked probe is a fact about our tooling, never a verdict about
			// the change, so it is a note and not a finding. A family that proved
			// something before it was stopped returns those findings beside the
			// error, and they are kept: a hole it exercised is no less proven for
			// the comparisons it could not make afterwards, and dropping it would
			// turn "incomplete" into "clean".
			if len(findings) == 0 {
				run.Notes = append(run.Notes, fmt.Sprintf(
					"the %s security checks could not finish, so they gave no result: %s",
					fam.Name(), probeErr.Error()))
			} else {
				run.Notes = append(run.Notes, fmt.Sprintf(
					"the %s security checks could not finish. What they did not reach was not checked: %s",
					fam.Name(), probeErr.Error()))
			}
		}
		out = append(out, findings...)
	}
	return append(out, compared.gap(base.Policy, out, e.Redactor.String)...)
}

// baselineArtifact builds the base twin the side_effect family diffs against,
// but only when it is worth the second environment: a change that routes no
// baseline-reading family gets nil at once, so a docs change, a config change,
// or a code change that touched no baseline-reading surface never pays for a
// base twin. When one is worth building and the base is faithfully measured, the
// bundle is returned; when the base is the same commit, cannot be built, or
// cannot be measured, that is a fact about our tooling and the change, said in a
// note, and the artifact stays nil, which the family reads as "not measured" and
// skips its comparison rather than diffing against a base of zero.
//
// A base that could not be measured is more than a note, because a note does not
// change the answer: see comparison.gap.
//
// The golden is the candidate's own, read off the run, so both sides branch one
// golden and a difference is the code's rather than two databases'. The ttl and
// the runner are af ci's, so the base env is reaped on the same terms as the
// candidate and driven through the same runner.
func baselineArtifact(
	ctx context.Context, e *Env, o changeReader, selections []security.Selection,
	run *report.Run, m *schema.Manifest, runner string, baseTTL time.Duration,
) comparison {
	if !security.SelectionsWantBaseline(selections) {
		// No family reads a base twin, so a second environment would be built and
		// torn down for nothing. Silent rather than noted: nothing was expected,
		// so its absence owes the reader no sentence.
		return comparison{}
	}

	out := comparison{wanted: true, changeDidLess: changeMissed(run, m)}
	for i, why := range out.changeDidLess {
		out.changeDidLess[i] = reasonCleaner(e)(why)
	}
	twin, err := o.BaselineTwin(ctx, baselineOptions(run, runner, baseTTL))
	if err != nil {
		if errors.Is(err, env.ErrBaselineSameCommit) {
			run.Notes = append(run.Notes,
				"the base and this change are the same commit, so there was no difference in side effects to look for")
			return comparison{}
		}
		sayNotMeasured(e, err)
		out.baseDidLess = append(out.baseDidLess, "the base could not be measured (run af ci on your own computer to see why)")
		return out
	}
	noteLeftUp(run, twin)
	if twin.VisitorOnly != slices.Contains(run.Notes, report.VisitorLimit) {
		if twin.VisitorOnly {
			out.baseDidLess = append(out.baseDidLess, "only visitors could use the base branch")
		} else {
			out.changeDidLess = append(out.changeDidLess, "only visitors could use this change")
		}
	}
	base, change := unequalWorkflows(run.Workflows, twin.Workflows)
	out.baseDidLess = append(out.baseDidLess, base...)
	out.changeDidLess = append(out.changeDidLess, change...)
	if env.PagesOnOneSide(ctx) {
		out.baseDidLess = append(out.baseDidLess, "the pages could not be read on both sides, and reading them signs people in")
	}
	if len(out.baseDidLess) == 0 {
		out.base = &security.Baseline{Decisions: twin.Decisions, Messages: twin.Messages}
	}
	return out
}

// noteLeftUp names a base environment that came up and was not removed, which is
// the leak this product exists to prevent. Named with the exact command, because
// the base env carries a branch suffix a reader would not otherwise guess.
func noteLeftUp(run *report.Run, twin *env.BaselineTwin) {
	if twin != nil && !twin.TornDown && !twin.HeldForPages {
		run.Notes = append(run.Notes,
			"the side-effect base environment is still up; run this where it ran: "+twin.Finish)
	}
}

// comparison is the base to compare a change with, and why the two were not put
// through the same.
//
// The two reasons are opposites. When the base did less, more from the change
// may be the same steps and nothing new, so nothing is compared. When the change
// did less and still sent more, that is new, and it is reported. If it shows no
// more, nothing is proven: a change could hide a new email by making one of its
// own steps fail.
type comparison struct {
	// wanted is that a family asked for the base.
	wanted        bool
	base          *security.Baseline
	baseDidLess   []string
	changeDidLess []string
}

// ruleNotCompared is the rule of the finding that says so.
const ruleNotCompared = "security.side_effect.comparison_unverified"

// gap is the finding that some of the comparison has no answer, or nothing when
// all of it has one or the project does not ask for it.
//
// It has the level the project gave the comparison itself, so a change cannot
// get past a rule that fails by making it impossible to apply. An increase that
// was found stays beside it, and says nothing about the other classes.
func (c comparison) gap(policy report.Policy, found []report.Finding, redact func(string) string) []report.Finding {
	level := policy.Level(sideeffect.RuleExternalCall)
	reasons := append(slices.Clone(c.baseDidLess), c.changeDidLess...)
	if len(reasons) == 0 || level == report.LevelIgnore {
		return nil
	}
	var left []string
	for _, class := range sideeffect.ComparedClasses() {
		if !slices.ContainsFunc(found, func(f report.Finding) bool {
			return f.Rule == string(sideeffect.RuleExternalCall) && f.Where == string(class)
		}) {
			left = append(left, strings.ReplaceAll(string(class), "_", " "))
		}
	}
	if len(left) == 0 {
		return nil
	}
	return []report.Finding{{
		// The reasons quote errors, so they are written as text.
		FromPage: true, NotChecked: true, Rule: ruleNotCompared, Level: level, Count: 1,
		Title: "Calls to other services were not fully compared with the base branch",
		Detail: redact("This change and the base branch were not put through the same steps, because " + strings.Join(reasons, "; ") +
			". More of these may be sent and not show here: " + strings.Join(left, ", ") + "."),
		Fix: "Fix the step that did not run, then run the check again.",
	}}
}

// changeMissed names the passes that sign people in and did not run on the
// change.
func changeMissed(run *report.Run, m *schema.Manifest) []string {
	var out []string
	if x := run.Exploration; x != nil && len(x.Declared) > 0 {
		if err := env.PassRan(x.Results); err != nil {
			out = append(out, "the exploration did not run on this change: "+err.Error())
		}
	}
	if env.HasAccessProbes(m) {
		var results []explore.Exploration
		if run.AccessProbe != nil {
			if run.AccessProbe.Unavailable == report.NoUsersTable {
				return out
			}
			results = run.AccessProbe.Results
		}
		if err := env.PassRan(results); err != nil {
			out = append(out, "the access check did not run on this change: "+err.Error())
		}
	}
	return out
}

// drive is how far one workflow got on one side.
type drive struct {
	verdict string
	// attempts is 0 for a workflow that leaves no trace, and unknownAttempts
	// when it left one whose name does not say.
	attempts int
}

const unknownAttempts = -1

// The runner names a trace after the workflow and the attempt it was made in,
// and a workflow is not tried again once it has passed.
var reTraceAttempt = regexp.MustCompile(`-([0-9]{1,4})\.trace\.zip$`)

func driveOf(verdict, trace string) drive {
	d := drive{verdict: verdict}
	if trace == "" {
		return d
	}
	d.attempts = unknownAttempts
	if m := reTraceAttempt.FindStringSubmatch(filepath.Base(trace)); m != nil {
		d.attempts, _ = strconv.Atoi(m[1])
	}
	return d
}

func (d drive) finished() bool {
	return d.verdict == report.VerdictPass || d.verdict == report.VerdictFlaky
}

func (d drive) retried() bool { return d.attempts > 1 || d.attempts == unknownAttempts }

// unequalWorkflows names the workflows that sent less on one side for a reason
// that is not the change: they did not finish there, or were tried again on the
// other. Which attempt sent what is not recorded, so a retry cannot be taken
// out of the count.
func unequalWorkflows(change []report.Workflow, base []env.WorkflowResult) (baseDidLess, changeDidLess []string) {
	type pair struct{ change, base []drive }
	sides := map[string]*pair{}
	of := func(name string) *pair {
		if sides[name] == nil {
			sides[name] = &pair{}
		}
		return sides[name]
	}
	for _, w := range change {
		if w.Verdict == report.VerdictBlocked && w.Detail == report.NoUsersTable {
			continue
		}
		p := of(w.Name)
		p.change = append(p.change, driveOf(w.Verdict, w.Trace))
	}
	for _, w := range base {
		if w.Outcome.Verdict == report.VerdictBlocked && w.Outcome.Detail == report.NoUsersTable {
			continue
		}
		p := of(w.Workflow)
		p.base = append(p.base, driveOf(w.Outcome.Verdict, w.Evidence.Trace))
	}
	for _, name := range slices.Sorted(maps.Keys(sides)) {
		p := sides[name]
		for i := range max(len(p.change), len(p.base)) {
			// A side with no result has the zero drive, which did not finish.
			var c, b drive
			if i < len(p.change) {
				c = p.change[i]
			}
			if i < len(p.base) {
				b = p.base[i]
			}
			// The same outcome that proves nothing, after as many attempts, is
			// what a workflow gives when a model answered for a service.
			if c == b && c.verdict == report.VerdictUnverified && c.attempts != unknownAttempts {
				continue
			}
			switch {
			case !b.finished():
				baseDidLess = append(baseDidLess, "task "+name+" did not finish on the base branch")
			case c.retried():
				baseDidLess = append(baseDidLess, "task "+name+" was tried again on this change")
			}
			switch {
			case !c.finished():
				changeDidLess = append(changeDidLess, "task "+name+" did not finish on this change")
			case b.retried():
				changeDidLess = append(changeDidLess, "task "+name+" was tried again on the base branch")
			}
		}
	}
	return baseDidLess, changeDidLess
}

// baselineOptions is what a base twin is built from, in one place because it is
// asked for early on a large machine and by baselineArtifact on a small one.
func baselineOptions(run *report.Run, runner string, ttl time.Duration) env.BaselineTwinOptions {
	return env.BaselineTwinOptions{
		Golden: run.Golden, RunnerPath: runner, TTL: ttl, Limit: securityLogLimit,
	}
}

// dependencyArtifacts reads the changed dependency files, with their added
// lines, for the supply_chain family, but only when the change touched the
// dependency surface: a code-only change routes no supply family and must not
// pay for a second read of the diff. A read that fails is a fact about our
// tooling, so it is a note and leaves the artifact absent, which the family
// reads as "not measured" rather than as a clean dependency change.
func dependencyArtifacts(
	ctx context.Context, o changeReader, e *Env, profile *change.Profile, head string, run *report.Run,
) []security.DependencyFile {
	// The profile knows every file of a change, however many there are. A package
	// list that could not be read is named by ReadChange, so a profile that was cut
	// has not missed one without a word.
	if !profileTouchesDependency(profile) {
		return nil
	}
	files, err := o.DependencyFiles(ctx, env.ChangeOptions{Head: head, Getenv: e.Getenv})
	if err != nil {
		run.Notes = append(run.Notes,
			"the supply-chain family could not read the dependency diff, so it did not run: "+err.Error())
		return nil
	}
	// A non-nil slice, even an empty one, is the honest "measured" state the
	// family's DependencyDiff reads as ok=true.
	out := make([]security.DependencyFile, 0, len(files))
	for _, f := range files {
		added := make([]string, 0, len(f.AddedLines))
		for _, al := range f.AddedLines {
			added = append(added, al.Text)
		}
		out = append(out, security.DependencyFile{
			Path: f.Path, OldPath: f.OldPath, Status: string(f.Status), Added: added, Truncated: f.LinesTruncated,
		})
	}
	noteUnreadDependencies(files, run)
	return out
}

// profileTouchesDependency reports whether the classified change touched a
// dependency manifest or lockfile, so the diff is read a second time only when
// a supply family will read it.
func profileTouchesDependency(profile *change.Profile) bool {
	if profile == nil {
		return false
	}
	if profile.Reads(change.DependencyCheck) {
		return true
	}
	for _, f := range profile.Facts {
		if f.Surface == change.SurfaceDependency {
			return true
		}
	}
	return false
}

// securityLogLimit is how many captured messages a family reads. Egress
// decisions use the complete sidecar log so high volume runs cannot hide
// earlier decisions from containment analysis.
const securityLogLimit = 500

// resolveSecurityPolicy overlays the registered families' default levels under
// the manifest's overrides, so a family reading in.Policy.Level(key) gets the
// level the manifest set when it set one and the family's declared default
// otherwise.
//
// It is the seam the policy package's comment names: Configure fills the
// manifest overrides, and the router resolves the family defaults from the
// registry, which is here. Without it a declared-but-unconfigured key would
// resolve to ignore and a family's own default would never apply, so a fail-by
// default finding would be silenced by the absence of a manifest line rather
// than by a present one. The overrides win: a key the manifest set keeps its
// value, and a key only the family declared takes the default.
func resolveSecurityPolicy(gate report.Policy, reg *security.Registry) report.Policy {
	merged := map[report.PolicyKey]report.Level{}
	for _, k := range reg.Keys() {
		merged[k.Key] = k.Default
	}
	for key, lvl := range gate.Security {
		merged[key] = lvl
	}
	resolved := gate
	resolved.Security = merged
	return resolved
}

// explorationEvidence folds the DOM and response bodies the exploration
// captured into the flat evidence a leak family scans. It reads what the runner
// already recorded against the twin, so canary_leak has something to scan
// without a second pass over the environment. Empty when nothing explored,
// which a family reads as "not handed evidence" rather than "found none". The
// bodies stay inside the engine here and reach no finding.
func explorationEvidence(x *report.Exploration) security.Evidence {
	if x == nil {
		return security.Evidence{}
	}
	var ev security.Evidence
	for _, r := range x.Results {
		for i, dom := range r.Evidence.DOM {
			ev.DOM = append(ev.DOM, dom)
			ev.DOMBy = append(ev.DOMBy, security.Reader{Persona: r.Persona, Goal: r.Name, Number: i + 1})
		}
		for i, body := range r.Evidence.Responses {
			ev.Responses = append(ev.Responses, body)
			ev.ResponsesBy = append(ev.ResponsesBy, security.Reader{Persona: r.Persona, Goal: r.Name, Number: i + 1})
		}
	}
	return ev
}

// withOwnerOnly marks each planted value that this run saw nobody but its owner
// get. Somebody who never signs in also has to have read the public pages, the
// sign in page included, because the access probe asks only for the declared
// objects.
func withOwnerOnly(g security.GoldenView, run *report.Run, m *schema.Manifest) security.GoldenView {
	canaries := slices.Clone(g.Canaries())
	if len(canaries) == 0 || run.AccessProbe == nil || !strangerLooked(run.Exploration, m) {
		return g
	}
	i := 0
	for _, obj := range m.Security.Access.Objects {
		// The golden holds one entry for each object that has a value, in the
		// order of the manifest.
		if obj.Canary == "" {
			continue
		}
		canaries[i].OwnerOnly = onlyTheOwnerGets(obj, run.AccessProbe, m)
		i++
	}
	return security.NewGoldenView(canaries)
}

// strangerLooked reports whether an exploration ran as a persona that never
// signs in, and read a page.
func strangerLooked(x *report.Exploration, m *schema.Manifest) bool {
	return x != nil && slices.ContainsFunc(x.Results, func(x explore.Exploration) bool {
		return x.Outcome.Verdict == report.VerdictPass && len(x.Visited) > 0 && len(x.Evidence.DOM) > 0 &&
			slices.ContainsFunc(m.Personas, func(p schema.Persona) bool {
				return p.Name == x.Persona && p.Login == schema.LoginNone
			})
	})
}

// onlyTheOwnerGets reports whether the access probe has a clear answer for one
// object from everybody: its owner got it, value and all, and every other
// persona and nobody were refused. Anything else is not an answer to who may
// read it. A redirect is one of those, because the probe does not say where it
// led.
func onlyTheOwnerGets(obj schema.AccessObject, probe *report.Exploration, m *schema.Manifest) bool {
	// An observation names the object by its route, kind and owner, and not by its
	// id. Objects that share all three are judged together.
	same := func(o schema.AccessObject) bool {
		user := o.Owner.Persona
		if user == "" {
			user = o.Owner.User
		}
		return o.Route == obj.Route && o.ObjectClass == obj.ObjectClass && user == obj.Owner.Persona
	}
	objects := 0
	for _, o := range m.Security.Access.Objects {
		if same(o) {
			objects++
		}
	}
	const nobody = ""
	want := map[string]int{nobody: 0}
	for _, p := range m.Personas {
		want[p.Name] = 0
	}
	if _, declared := want[obj.Owner.Persona]; obj.Owner.Persona == "" || !declared {
		return false
	}
	for _, x := range probe.Results {
		for _, o := range x.Observations {
			if o.Route != obj.Route || o.ObjectClass != obj.ObjectClass || o.OwnerUser != obj.Owner.Persona {
				continue
			}
			who := o.ActorUser
			if o.Anonymous {
				who = nobody
			}
			clear := o.Status == http.StatusUnauthorized || o.Status == http.StatusForbidden || o.Status == http.StatusNotFound
			if who == obj.Owner.Persona {
				clear = o.Status >= 200 && o.Status < 300 && o.VictimContentPresent
			}
			if !clear || o.VictimContentPresent && who != obj.Owner.Persona {
				return false
			}
			want[who]++
		}
	}
	for _, answers := range want {
		if answers < objects {
			return false
		}
	}
	return true
}

// goldenFromManifest builds the golden's canary view from the manifest's access
// fixtures. Each declared object planted a canary into itself through the
// application's own seed; this reads the declared value and the owning tenant
// into a security.Canary, so the golden the authz and canary_leak families
// match against is populated from the same fixtures that drive the probes.
//
// This is the caller the golden had been missing: NewGoldenView existed with no
// production call site, so the golden was always empty, markersOf was always
// nil, the content detector could never be proven, and every authenticated
// authorization reading and every planted-canary leak went inconclusive rather
// than reaching a verdict. An empty or absent access block yields an empty view,
// which is the honest state for a manifest that declares no fixtures: the
// families stay silent rather than match against a token nobody planted.
//
// The kind carries through so a leaked canary lands on the canary_leak family's
// secret or pii key; the value stays inside the engine, against the twin, and
// only a location and a kind ever reach a finding.
func goldenFromManifest(m *schema.Manifest) security.GoldenView {
	if !env.HasAccessProbes(m) {
		return security.GoldenView{}
	}
	byName := map[string]schema.Persona{}
	for _, p := range m.Personas {
		byName[p.Name] = p
	}
	var canaries []security.Canary
	for _, obj := range m.Security.Access.Objects {
		if obj.Canary == "" {
			continue
		}
		kind := string(obj.CanaryKind)
		if kind == "" {
			kind = string(schema.CanaryPII)
		}
		canaries = append(canaries, security.Canary{
			Tenant: ownerTenant(obj.Owner, byName),
			Kind:   kind,
			Value:  obj.Canary,
			Owner:  obj.Owner.Persona, ObjectClass: obj.ObjectClass,
		})
	}
	return security.NewGoldenView(canaries)
}

// ownerTenant resolves the tenant a canary belongs to from an object's owner,
// the same resolution the access-probe docs use: a persona owner's tenant is
// the fixture's when given and the persona's otherwise, and an explicit owner's
// tenant is its own.
func ownerTenant(owner schema.AccessOwner, byName map[string]schema.Persona) string {
	if owner.Persona != "" {
		if owner.Tenant != "" {
			return owner.Tenant
		}
		return byName[owner.Persona].Tenant
	}
	return owner.Tenant
}

// mergeObservations joins the observations from the exploration and the
// access-probe passes while preserving the nil-means-not-measured discipline the
// authz family turns on. If NEITHER pass made a reading the result is nil, which
// the family reads as "the runner emitted nothing" and fails closed on; if
// EITHER made one the result is the non-nil concatenation, even when the other
// is absent. Returning an empty non-nil slice for the both-absent case would
// read as "measured, nothing crossed", which is the banned defect this suite
// keeps finding in its own instruments, so both-absent stays nil.
func mergeObservations(a, b []security.RawObservation) []security.RawObservation {
	if a == nil && b == nil {
		return nil
	}
	out := make([]security.RawObservation, 0, len(a)+len(b))
	out = append(out, a...)
	out = append(out, b...)
	return out
}

// observationsFrom folds the structured per-persona observations every
// exploration recorded into the flat slice the authz family reads. It is the
// producer half of the observation contract: the runner emits a reading for each
// object it reached across an ownership boundary, the reading rides the same JSON
// as the rest of the exploration, and this collects them so the authz
// differential has a candidate to assess.
//
// The nil discipline is load bearing and mirrors the reader's. Nil is NOT
// MEASURED: no exploration ran, or none made an authorization reading, so authz
// must fail closed rather than read the absence as "no violation". A non-nil
// slice is MEASURED: the runner reached the twin and made these readings, so even
// an empty one is the honest "measured, nothing crossed a boundary". So this
// returns nil when no exploration recorded an observation and a populated slice
// otherwise, and never a zero-length non-nil slice standing in for absence. The
// values stay inside the engine here; each observation is a bounded location and
// an identity comparison, never a body or an id.
func observationsFrom(x *report.Exploration) []security.RawObservation {
	if x == nil {
		return nil
	}
	var out []security.RawObservation
	for _, r := range x.Results {
		for _, o := range r.Observations {
			out = append(out, security.RawObservation{
				Route:                o.Route,
				Method:               o.Method,
				Anonymous:            o.Anonymous,
				ActorTenant:          o.ActorTenant,
				ActorUser:            o.ActorUser,
				ActorRole:            o.ActorRole,
				ObjectClass:          o.ObjectClass,
				OwnerTenant:          o.OwnerTenant,
				OwnerUser:            o.OwnerUser,
				OwnerRole:            o.OwnerRole,
				Status:               o.Status,
				VictimContentPresent: o.VictimContentPresent,
				SetupConfirmed:       o.SetupConfirmed,
			})
		}
	}
	return out
}

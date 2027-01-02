package env

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/load"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/modelcall"
	"github.com/antifailure/antifailure/engine/internal/personality"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
	reportpkg "github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runnerpath"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/internal/urlshape"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The runner is a subprocess with a document boundary rather than a library.
//
// The engine is Go and the browser automation that actually works is
// TypeScript. The alternatives are a worse browser driver or a foreign
// function interface, and a JSON document in and a JSON document out is
// neither. It is also a boundary a person can drive by hand, which is worth
// more than it sounds the first time somebody has to debug it.

// TestOptions configure a run.
type TestOptions struct {
	Alternatives bool
	Decisions    *DecisionPath
	Priority     []string
	Feature      string
	// Only runs just the named workflows. Empty runs all of them.
	Only []string
	// Attempts is how many times a workflow is tried before being called
	// flaky or failed.
	Attempts int
	// Concurrency is how many independent workflows run at once. Zero leaves the
	// runner's own default in place, which is AF_CONCURRENCY or the smaller of
	// four and the CPU count, so nothing is sent and the runner decides.
	Concurrency int
	// Headed shows the browser, for somebody watching it work.
	Headed bool
	// RunnerPath overrides where the runner lives.
	RunnerPath string
	// LiveSocket, when set, is a local socket path the runner streams frames and
	// events to while the run is going, for a watcher. Empty runs with no live
	// channel, exactly as before.
	LiveSocket string
	// InterfaceLater leaves the inspection of the interface to the caller. af ci
	// does it once nothing is left to measure. A caller that drives workflows
	// for another reason, such as a baseline to compare with or a window to
	// watch, leaves it out, because it would spend minutes on an answer nobody
	// reads.
	InterfaceLater bool
	// LoadOverlap says the load phase is sending traffic while this run goes,
	// which af ci sets when load runs during the agents. The report then says
	// that an invented response may have been caused by the load rather than by
	// the workflow it falls in. The sidecar cannot tell the two apart.
	LoadOverlap bool
	// LoadRunning says whether load is being sent at this moment. The
	// invariants are asked less often while it is, and a slow one least,
	// because it would change what the load measures. Nil means no load.
	LoadRunning func() bool
	// Before is what AskBeforeWorkflows returned, for a caller that had to ask
	// earlier than Test would. Nil means Test asks.
	Before *InvariantsBefore
}

// loadOverlapNote is what the report says when load ran during the agents. The
// attribution is by time window, so a decision inside a window may have been
// made for a load request, and the note says the verdict errs toward unverified
// for that reason.
const loadOverlapNote = "load ran at the same time as the agents, so an invented response in a task's time window may have been caused by the load traffic; attribution is by time window only and errs toward unverified."

// TestReport is what a run produced.
type TestReport struct {
	VerifiedCopies  int              `json:"verifiedCopies,omitempty"`
	AgentRunID      string           `json:"-"`
	Journeys        []Journey        `json:"journeys,omitempty"`
	ObservedBrowser []string         `json:"observedBrowser,omitempty"`
	PathEvents      []string         `json:"pathEvents,omitempty"`
	Results         []WorkflowResult `json:"results"`
	Passed          int              `json:"passed"`
	Failed          int              `json:"failed"`
	Flaky           int              `json:"flaky"`
	Blocked         int              `json:"blocked"`
	Unverified      int              `json:"unverified"`
	// Invariants is what the data said after the workflows ran. Filled by the
	// engine rather than by the runner, which never sees the database.
	Invariants []InvariantResult `json:"invariants,omitempty"`
	// MustHappen is what the run was meant to do at least once.
	MustHappen []MustHappenResult `json:"mustHappen,omitempty"`
	// InvariantFindings is what those two found that is not a broken rule, with
	// the level the manifest's policy gives each.
	InvariantFindings []reportpkg.Finding `json:"-"`
	// Checks are the plain commands the manifest declared, filled by the caller
	// that ran them with RunChecks rather than by Test, which is also what lets a
	// checks-only project skip Test entirely. See ChecksFailed.
	Checks []CheckResult `json:"checks,omitempty"`
	// UI is what the inspection of the interface found, and UIFindings is the
	// same with the level the manifest's policy gives each. Nil when the
	// application has no interface, or the run was narrowed to one workflow.
	UI         *uiinspect.Report   `json:"ui,omitempty"`
	UIFindings []reportpkg.Finding `json:"-"`
	// Notes say what the run noticed that belongs to no single workflow.
	// Filled by the engine, which is the only half that sees the environment.
	Notes []string `json:"notes,omitempty"`
	// Phases is where the time went during af test: the status check, the
	// personas, the agents, the invariants and the evidence upload. Filled on
	// the success path only, the same as the rest of the report.
	Phases []phasetime.Timing `json:"phases,omitempty"`
	// Usage is what the model calls in this run cost, summed across every
	// workflow result. Absent when no result carried usage: a run with no
	// model calls has no usage field, not a free run.
	Usage    *Usage        `json:"usage,omitempty"`
	Duration time.Duration `json:"-"`
}

// InvariantsViolated counts the invariants shown to be broken.
func (r TestReport) InvariantsViolated() int {
	n := 0
	for _, inv := range r.Invariants {
		if inv.Violated() {
			n++
		}
	}
	return n
}

// InvariantsBlocked counts the invariants that produced no verdict.
//
// Named blocked rather than failed for the same reason a workflow is: the
// check not happening is a fact about us, and counting it against the
// application would make an incomplete environment indistinguishable from
// broken data.
func (r TestReport) InvariantsBlocked() int {
	n := 0
	for _, inv := range r.Invariants {
		if inv.Error != "" {
			n++
		}
	}
	return n
}

// Usage is what one span of running spent on the model, and how honestly it
// can say so.
//
// calls is every completed model call, reported or not. unreportedCalls is
// the ones that came back with no usage figures at all: a provider that
// omitted them, or a cassette recording made before usage was recorded. They
// contribute zero tokens and are counted separately, because zero tokens must
// never be mistaken for a free call.
//
// source says where the calls came from: provider, cassette, or mixed when a
// single span did both. A record run that hit some recordings on disk and
// asked the model for the rest is mixed, and the reader learns that its
// numbers come from two different places rather than assuming one.
type Usage struct {
	InputTokens     int64  `json:"inputTokens"`
	OutputTokens    int64  `json:"outputTokens"`
	Calls           int64  `json:"calls"`
	UnreportedCalls int64  `json:"unreportedCalls"`
	Source          string `json:"source"`
}

// ChecksFailed counts the checks that exited with a status other than the one
// they expect. Whether that fails the run is the policy's decision, made by the
// gate from the same results, so this is a count and not a verdict.
func (r TestReport) ChecksFailed() int {
	return countCheckVerdict(r.Checks, "fail")
}

// ChecksBlocked counts the checks that could not be run at all. They say
// nothing about the change, so they are reported and never counted against it.
func (r TestReport) ChecksBlocked() int {
	return countCheckVerdict(r.Checks, "blocked")
}

func countCheckVerdict(checks []CheckResult, verdict string) int {
	n := 0
	for _, c := range checks {
		if c.Verdict == verdict {
			n++
		}
	}
	return n
}

// WorkflowResult is one workflow's outcome.
type TaskSchedule struct {
	Start int `json:"start"`
	Rank  int `json:"rank"`
}

// ControlLeaf keeps the verdict but not the menu text in the engine report.
type ControlLeaf struct {
	Status string `json:"status"`
}

type WorkflowResult struct {
	ControlLeaves   []ControlLeaf `json:"controlLeaves,omitempty"`
	ControlVerdicts []string      `json:"controlVerdicts,omitempty"`
	Scheduling      *TaskSchedule `json:"scheduling,omitempty"`
	Alternatives    []string      `json:"alternatives,omitempty"`
	// A later comparison cannot clear a doubt about the build or outside calls.
	cannotCompare bool
	Workflow      string `json:"workflow"`
	// Personality is the id of the personality that drove this run, empty for
	// a neutral run. Present so the report can show which behavioral lens
	// produced a verdict when several agents drive one workflow.
	Personality string `json:"personality,omitempty"`
	Outcome     struct {
		Verdict      string   `json:"verdict"`
		Cause        string   `json:"cause"`
		Detail       string   `json:"detail"`
		Reproduction []string `json:"reproduction"`
	} `json:"outcome"`
	Steps    []string `json:"steps"`
	Evidence struct {
		Video      string `json:"video"`
		Trace      string `json:"trace"`
		Screenshot string `json:"screenshot"`
		// StepsAt is the second of the video each step was noted at, and
		// FailedAt the one to open it at when the workflow did not pass. Nil
		// from an older runner, or when the video is not of these steps: there
		// is no second then, and zero would be the start.
		StepsAt  []float64 `json:"stepsAt,omitempty"`
		FailedAt *float64  `json:"failedAt,omitempty"`
		Console  []string  `json:"console"`
		Failed   []string  `json:"failed"`
	} `json:"evidence"`
	// Watch opens the stored video in the console, at the failing second when
	// there is one. Set after an upload that was answered, never read from the
	// runner's document.
	Watch      string `json:"-"`
	DurationMs int64  `json:"durationMs"`
	// StartedAt and FinishedAt are when the runner ran this workflow, RFC 3339
	// in UTC. They exist so an outbound request can be attributed to the
	// workflow that caused it; see markSynthesized.
	StartedAt  string `json:"startedAt"`
	FinishedAt string `json:"finishedAt"`
	// Usage is what this workflow's model calls cost, summed across every
	// attempt. Absent when the workflow never called the model: no usage
	// field is not a free call, it is no call at all.
	Usage *Usage `json:"usage,omitempty"`
	// Visited is the document URLs the page stood on across every attempt, with
	// every typed value removed, in first seen order. Absent when the runner
	// observed nothing, which reads as no observation rather than an empty page.
	Visited []string `json:"visited,omitempty"`
	// Requests is the requests the application received across every attempt,
	// by method and path, with every typed value removed. Absent when nothing
	// was observed.
	Requests []ObservedRequest `json:"requests,omitempty"`
	// Refused is what the egress rules kept the page the workflow ended on from.
	Refused []RefusedRequest `json:"refused,omitempty"`
	// ServerErrors is the pages that answered with an error of the server, also when
	// the workflow went on and passed. Absent from an older runner.
	ServerErrors []ServerError `json:"serverErrors,omitempty"`
}

// ServerError is a page that answered with HTTP 500 or above.
type ServerError struct {
	Page   string `json:"page"`
	Status int    `json:"status"`
	// Opened says that no task came to the page. Antifailure followed a link to it after
	// the task had passed.
	Opened bool `json:"opened,omitempty"`
}

// RuleServerError is a page that answered with an error of the server while a workflow
// passed.
const RuleServerError = "workflow.server_error"

// ServerErrorFindings asks about the pages that failed on the way of a workflow that
// passed. The workflow may have been written to meet one, which only its author knows,
// so it never fails a run. The report does not repeat the detail of a workflow that
// passed, and without this it said ready to merge with no word about them. One page is
// one finding, whoever met it and for however many records.
func ServerErrorFindings(results []WorkflowResult) []reportpkg.Finding {
	type met struct {
		statuses                []string
		passed, retried, opened []string
	}
	var order []string
	pages := map[string]*met{}
	add := func(to *[]string, s string) {
		if !slices.Contains(*to, s) {
			*to = append(*to, s)
		}
	}
	for _, r := range results {
		if r.Outcome.Verdict != "pass" && r.Outcome.Verdict != "flaky" {
			continue
		}
		for _, e := range r.ServerErrors {
			page := urlshape.Page(e.Page)
			m := pages[page]
			if m == nil {
				m = &met{}
				pages[page], order = m, append(order, page)
			}
			add(&m.statuses, strconv.Itoa(e.Status))
			switch {
			case e.Opened:
				add(&m.opened, r.Workflow)
			case r.Outcome.Verdict == "pass":
				add(&m.passed, r.Workflow)
			default:
				add(&m.retried, r.Workflow)
			}
		}
	}
	var out []reportpkg.Finding
	for _, page := range order {
		m := pages[page]
		var says []string
		if len(m.passed) > 0 {
			says = append(says, named(m.passed)+" met it on the way and passed.")
		}
		if len(m.retried) > 0 {
			says = append(says, named(m.retried)+" met it and passed only sometimes, so it can be why a try failed.")
		}
		fix := "Read af logs for the cause. If the task is meant to meet this error, nothing has to change."
		if len(says) == 0 {
			fix = "Read af logs for the cause."
		}
		if len(m.opened) > 0 {
			says = append(says, "Antifailure opened it from a link of the app after "+lowerFirst(named(m.opened))+" passed.")
			if len(says) == 1 {
				says = append(says, "No task opened it.")
			}
		}
		slices.Sort(m.statuses)
		out = append(out, reportpkg.Finding{
			FromPage: true, Uncompared: true, Ask: true, Rule: RuleServerError, Level: reportpkg.LevelWarn, Where: page, Count: 1,
			Title:  "A page answered with HTTP " + strings.Join(m.statuses, " and "),
			Detail: strings.Join(says, " ") + " This run did not look whether the target branch does the same.",
			Fix:    fix,
		})
	}
	return out
}

// named is up to three tasks by name, and how many more there are.
func named(tasks []string) string {
	const most = 3
	switch n := len(tasks); {
	case n == 1:
		return "Task " + tasks[0]
	case n <= most:
		return "Tasks " + strings.Join(tasks[:n-1], ", ") + " and " + tasks[n-1]
	default:
		return fmt.Sprintf("Tasks %s and %d more", strings.Join(tasks[:most], ", "), n-most)
	}
}

// ObservedRequest is one request the application received while a workflow
// ran: its method and its path, with the query kept.
type ObservedRequest struct {
	Method string `json:"method"`
	Path   string `json:"path"`
}

// AnyFailed reports whether anything counted against the application.
//
// Blocked does not, and that is deliberate: an incomplete environment must not
// be indistinguishable from a broken application, or people stop reading
// either.
//
// A violated invariant does count, and it is the reason invariants exist. A
// workflow that signed in, placed an order and saw a success page has passed
// on the screen; if that order now has no user, the run is a failure and the
// screen was never going to say so.
func (r TestReport) AnyFailed() bool {
	return r.Failed > 0 || r.InvariantsViolated() > 0 || r.InvariantsFailed() != nil || r.UIFailed() != nil
}

// UIFailed is the first finding about the interface that fails the run. One that this
// change is known to have comes before one that nobody could compare.
func (r TestReport) UIFailed() *reportpkg.Finding {
	var open *reportpkg.Finding
	for i := range r.UIFindings {
		f := &r.UIFindings[i]
		switch {
		case f.Level != reportpkg.LevelFail:
		case !f.NotChecked:
			return f
		case open == nil:
			open = f
		}
	}
	return open
}

// UIInspected reports that the interface was looked at and an answer reached.
func (r TestReport) UIInspected() bool {
	return r.UI != nil && (r.UI.Verdict == "pass" || r.UI.Verdict == "fail")
}

// NothingVerified reports that no workflow reached a verdict about the
// application.
//
// The counterpart to AnyFailed and not a weakening of it. AnyFailed answers
// "did we find something wrong", and the comment above is right that a blocked
// workflow must not answer yes. This answers "did we find anything at all",
// which nothing asked until now: `af test` exited zero on a run where every
// workflow was blocked, which tells a pipeline the application was checked and
// found fine when it was never driven.
//
// Passed, failed and flaky are verdicts about the application. Blocked and
// unverified are statements about us. A run made only of the second kind, or of
// no workflows at all, has tested nothing.
func (r TestReport) NothingVerified() bool {
	if r.Passed+r.Failed+r.Flaky != 0 {
		return false
	}
	// Nobody has to write a workflow for the interface to be inspected, so a
	// manifest without one is verified by the inspection.
	if len(r.Results) == 0 && r.UIInspected() {
		return false
	}
	// A manifest with no workflows is verified by its checks, when one of them
	// reached a verdict about the change. Without this a project whose only
	// verification is a unit suite would be told, on a green run, that nothing
	// was verified. A blocked check does not count: it is not a verdict.
	if len(r.Results) == 0 && countCheckVerdict(r.Checks, "pass")+countCheckVerdict(r.Checks, "fail") > 0 {
		return false
	}
	return true
}

// DecisionPath asks for deterministic browser decisions. Expected events
// can stop a different choice, never tell the browser what to do.
type DecisionPath struct {
	Discovered []string `json:"-"`
	Observed   []string `json:"-"`
	Expected   []string `json:"expected,omitempty"`
}

// jobDocument is what the runner reads.
type jobDocument struct {
	ChoiceService string        `json:"choiceService,omitempty"`
	Decisions     *DecisionPath `json:"decisions,omitempty"`
	BaseURL       string        `json:"base_url"`
	Artifacts     string        `json:"artifacts"`
	Workflows     []workflowDoc `json:"workflows"`
	// Goals are the exploratory runs, empty for 'af test'. One document shape
	// rather than two, because everything around the planner is identical.
	Goals []goalDoc `json:"goals,omitempty"`
	// AccessProbes are the declared ownership-scoped objects the runner reaches
	// as each persona for the authenticated authorization differential. Empty
	// for a run with no access fixtures, which is every run today, and then the
	// runner does no access probing.
	AccessProbes []accessProbeDoc `json:"accessProbes,omitempty"`
	Personas     []personaDoc     `json:"personas"`
	// Others asks for the first user's addresses to be opened as somebody else.
	Others *othersDoc `json:"others,omitempty"`
	// Terminal are the command line workflows. Empty for a run that drives
	// only a browser, which is most runs, and then the runner opens no pseudo
	// terminal and loads none of the machinery for one.
	Terminal []terminalDoc `json:"terminal,omitempty"`
	// Surface is which surface this run drives. Sent as "terminal" when the
	// run has terminal workflows and no browser ones, which is what tells the
	// runner not to open a browser, consult the goals or probe access: none of
	// those mean anything without a page. Absent means the ordinary web run.
	Surface string `json:"surface,omitempty"`
	// Desktop is the application a desktop run opens, and it is the whole
	// reason that surface is reachable rather than merely nameable. The
	// runner refuses a desktop run that carries no application, because
	// there is no default the way there is a default address. Absent for
	// every run whose workflows drive a browser, which is most runs.
	Desktop *desktopAppDoc `json:"desktop,omitempty"`
	// Mobile is the application a phone run drives, under the names the
	// runner's MobileDoc reads. Absent for every run that drives no phone.
	// Until it existed the runner refused every iOS run, because it requires
	// the application's identifier and nothing here could carry one.
	Mobile *mobileAppDoc `json:"mobile,omitempty"`
	// Diversity is the resolved per-agent personality plan. Absent means one
	// neutral agent per workflow, today's behavior. The engine resolves it so
	// the runner stays a mechanism that consumes a fixed plan rather than
	// drawing anything itself, which is what keeps a run replayable.
	Diversity *personality.Resolved `json:"diversity,omitempty"`
	AF        string                `json:"af,omitempty"`
	WorkDir   string                `json:"work_dir,omitempty"`
	// Branch names the environment this run drives, for the engine commands
	// the runner makes on the way: the inbox it reads a sign in link or code
	// from, and the session it asks for. Those commands run in WorkDir, and
	// told nothing they read the branch checked out there. The baseline the
	// security check brings up beside the candidate is driven from the
	// candidate's directory under a branch name of its own, so the runner
	// pressed sign in on the baseline's page, the link was captured in the
	// baseline's inbox, and the runner waited thirty seconds on the
	// candidate's inbox for it and gave up. Every sign in by link or by code
	// on that baseline went that way, and the candidate's side effects were
	// compared with an application nobody had signed in to. A run given
	// --branch for a branch that is not the one checked out read the wrong
	// inbox in the same way. See runnerDocument for where it is set.
	Branch string `json:"branch,omitempty"`
	// UI asks for an inspection of the interface. See inspectUI.
	UI *uiDoc `json:"ui,omitempty"`
	// Pages asks what the pages of this copy say. See ReadPages.
	Pages *pagesDoc `json:"pages,omitempty"`
	// Gate is the proxy the browser has to use. invokeRunner sets it, for every
	// job there is.
	Gate *gateDoc `json:"gate,omitempty"`
	// envID is the environment whose sidecar decides for the browser, when that is
	// not the orchestrator's own.
	envID    string
	Attempts int `json:"attempts,omitempty"`
	// Concurrency is how many independent workflows the runner may run at once.
	// Omitted when zero, so the runner's own default applies and the document
	// reads as it did before this was a choice.
	Concurrency int  `json:"concurrency,omitempty"`
	Headless    bool `json:"headless"`
	// Live is the path to a local socket the engine listens on so a watcher can
	// follow the run as it happens. Empty means nobody is watching, which is the
	// ordinary case: the runner streams nothing and the run is unchanged. The
	// frames it carries never leave this machine for the control plane.
	Live string `json:"live,omitempty"`
	// Secrets are the values this run keeps out of everything it writes, for
	// the runner to keep out of what it sends to a model. Set in
	// runnerDocument, and only for a job whose pages a model may read. The
	// document travels on standard input and is written nowhere.
	Secrets []string `json:"secrets,omitempty"`
	// ShortSecrets are the ones that are hidden only where they stand by
	// themselves, because they are short enough to be a part of a word.
	ShortSecrets []string `json:"short_secrets,omitempty"`
}

type workflowDoc struct {
	AlternativeControls []string `json:"alternativeControls,omitempty"`
	Control             string   `json:"control,omitempty"`
	Alternatives        bool     `json:"alternatives,omitempty"`
	DiscoverViews       bool     `json:"discoverViews,omitempty"`
	defaultPersona      bool
	// surface is unexported and never marshalled. The runner dispatches ONE
	// driver per run from the job document's own `surface`, so a per workflow
	// copy on the wire would be a second answer to a question already
	// answered, and the two could disagree. It is carried here only so
	// surfaceFor can read what the manifest said without being handed the
	// manifest again.
	surface     string
	Name        string `json:"name"`
	Description string `json:"description"`
	Persona     string `json:"persona,omitempty"`
	// Personas is the ordered list a workflow about one browser holding
	// several sessions signs in as. Empty for the ordinary single persona
	// workflow, which keeps using Persona.
	Personas  []string `json:"personas,omitempty"`
	Expect    []string `json:"expect"`
	OpenOnly  bool     `json:"openOnly,omitempty"`
	StartPath string   `json:"startPath,omitempty"`
	// MaxSteps and MaxMs are the workflow's declared budget. Both were
	// normalised and validated and then sent nowhere, so every workflow ran to
	// the runner's own forty steps and for as long as that took, whatever the
	// manifest said. Zero means the runner's default for that half.
	MaxSteps int   `json:"maxSteps,omitempty"`
	MaxMs    int64 `json:"maxMs,omitempty"`
	// Independent says the manifest allows this workflow to run alongside its
	// neighbours. The runner reads it to decide what may overlap; without it
	// every workflow ran in declared order whatever the manifest said.
	Independent bool `json:"independent,omitempty"`
	ChangedPage bool `json:"changedPage,omitempty"`
}

// terminalDoc is one command line workflow as the runner reads it. The screen
// is a pointer for the same reason it is one in the manifest: its absence says
// the program prints rather than draws, and that selects a pipe over a pseudo
// terminal.
type terminalDoc struct {
	NestedControls      schema.NestedControls `json:"nestedControls,omitempty"`
	AlternativeControls []string              `json:"alternativeControls,omitempty"`
	FollowControls      []string              `json:"followControls,omitempty"`
	Control             string                `json:"control,omitempty"`
	Name                string                `json:"name"`
	Command             string                `json:"command"`
	Args                []string              `json:"args,omitempty"`
	Input               []string              `json:"input,omitempty"`
	Expect              []string              `json:"expect"`
	// Never is sent as written. The runner both matches it and decides how
	// long to watch from whether it is empty, so a dropped field here would
	// not only lose the check, it would end the watch early as well.
	Never  []string           `json:"never,omitempty"`
	Screen *terminalScreenDoc `json:"screen,omitempty"`
	// Cwd is already absolute by the time it is sent. The runner has no idea
	// where the manifest lives and resolving it there would be a second answer
	// to a question the engine has already answered.
	Cwd   string `json:"cwd,omitempty"`
	MaxMs int64  `json:"maxMs,omitempty"`
}

type terminalScreenDoc struct {
	Rows int `json:"rows"`
	Cols int `json:"cols"`
}

// desktopAppDoc is the application a desktop run drives, in the shape
// runner/src/drivers/desktop.ts reads rather than the shape the manifest
// writes: the path is already absolute and the process name already derived by
// the time it is sent.
//
// The field names are the RUNNER's, not the manifest's, because this document
// IS the driver's input. executablePath is what ElectronTarget reads and
// bundlePath and name are what MacTarget reads, and naming them after the
// manifest's `application` would mean a translation living in the one place
// that cannot be tested from either side.
type desktopAppDoc struct {
	Kind           string   `json:"kind"`
	ExecutablePath string   `json:"executablePath,omitempty"`
	Args           []string `json:"args,omitempty"`
	BundlePath     string   `json:"bundlePath,omitempty"`
	Name           string   `json:"name,omitempty"`
}

// mobileAppDoc is the application a phone run drives, in the shape the
// runner's MobileDoc reads.
type mobileAppDoc struct {
	ID     string `json:"id"`
	App    string `json:"app,omitempty"`
	Device string `json:"device,omitempty"`
}

// accessProbeDoc is one declared object the runner reaches as each persona. The
// owner identity is already resolved by the engine, so the runner compares the
// acting persona's identity to it and never has to know a persona's fields; the
// canary value rides along so the runner can decide content presence inside the
// run and emit only the flag.
type accessProbeDoc struct {
	Route       string         `json:"route"`
	ID          string         `json:"id"`
	ObjectClass string         `json:"objectClass"`
	Canary      string         `json:"canary"`
	Owner       accessOwnerDoc `json:"owner"`
}

// accessOwnerDoc is the resolved owning identity of an access object.
type accessOwnerDoc struct {
	Tenant string `json:"tenant,omitempty"`
	User   string `json:"user,omitempty"`
	Role   string `json:"role,omitempty"`
}

type personaDoc struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Phone    string `json:"phone,omitempty"`
	Password string `json:"password,omitempty"`
	Role     string `json:"role,omitempty"`
	// Tenant is the persona's account boundary, carried so the runner can stamp
	// the acting identity on an access-probe observation and a cross-tenant
	// reach can be decided. An identity label only, never a credential.
	Tenant string `json:"tenant,omitempty"`
	Login  string `json:"login"`
	// SignInPath is where this persona's form lives when it is not where the
	// workflow starts, carried so the runner looks there first.
	SignInPath string `json:"signInPath,omitempty"`
	// TOTPSecret is the base32 secret the adapter enrolled, present when the
	// persona has a second factor. The runner holds it so that it can
	// complete a challenge, which is what the manifest's `mfa` field promises.
	TOTPSecret string `json:"totpSecret,omitempty"`
}

// Test runs the manifest's workflows against the running environment.
func (o *Orchestrator) Test(ctx context.Context, opts TestOptions) (*TestReport, error) {
	// A manifest with checks or invariants and nothing to drive has no use for
	// the environment, the runner or a browser: return before they are asked for.
	inspect, _ := o.inspects(opts)
	if len(o.workflowDocs(opts.Only))+len(o.terminalDocs(opts.Only)) == 0 && !inspect && o.declaresChecksOrInvariants() {
		report := &TestReport{}
		var baseline *InvariantsBefore
		if opts.Decisions != nil {
			baseline = opts.Before
		}
		o.askFinal(ctx, report, nil, baseline)
		return report, nil
	}

	defer o.Using("af test")()
	// The phases start before the reporting session exists, so their events
	// are held and delivered once it opens; see queuedEmitter.
	held := &queuedEmitter{}
	rec := phasetime.New(o.opts.Clock, held.emit)

	var status *Result
	if err := rec.Run("status", func() error {
		s, err := o.Status(ctx)
		if err != nil {
			return err
		}
		status = s
		if status.URL == "" {
			return aferrors.Coded(aferrors.AFAGT001,
				"detail", "nothing is running for this branch; bring it up with 'af up' first")
		}
		return nil
	}); err != nil {
		return nil, err
	}

	workflows := o.workflowDocs(opts.Only)
	for i := range workflows {
		workflows[i].ChangedPage = slices.Contains(opts.Priority, workflows[i].Name)
	}
	terminals := o.terminalDocs(opts.Only)
	if len(workflows)+len(terminals) == 0 && !inspect {
		return nil, aferrors.Coded(aferrors.AFAGT001,
			"detail", "the manifest declares no workflows to run")
	}

	// The personas have to exist before the browser opens. Until this call
	// was here, the runner was handed a name, an address and a derived
	// password for an account nobody had created, the application refused the
	// sign in, and settle() reported it as the application refusing a
	// correct password. Every workflow failed, and it failed with a finding
	// against the application rather than against the environment, which is
	// the most expensive kind of wrong answer this product can give.
	//
	// Idempotent, so a persona already provisioned into the golden or by an
	// earlier run is reconciled rather than duplicated.
	var provisioned *personas.Result
	if err := rec.Run("personas", func() error {
		p, err := o.ProvisionPersonas(ctx)
		provisioned = p
		return err
	}); err != nil {
		return nil, err
	}

	workflows, blocked := availableWorkflows(workflows, provisioned)
	var runner string
	var err error
	if len(workflows)+len(terminals) > 0 || inspect && !opts.InterfaceLater {
		runner, err = o.findRunner(opts.RunnerPath)
		if err != nil {
			return nil, err
		}
	}
	// Asked before the browser opens, because an install may end while it is open.
	oldRunner := o.OldRunnerNote(opts.RunnerPath)
	artifacts := filepath.Join(o.opts.Root, StateDir, "artifacts", o.envID)
	if err := os.MkdirAll(artifacts, 0o755); err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFAGT001, "detail", err.Error())
	}

	// The run is reported from here, and this session is why the reporting
	// exists at all. agent.started, agent.finished and agent.verdict were three
	// of the event types the control plane sink translates and nothing emitted,
	// because af test runs in its own process and opened no session, so there
	// was no bus to emit onto. The consequence was two empty tables: the
	// console's runs list and every verdict under it had no writer in the whole
	// repository except the test harness and the staging seeder.
	//
	// Opened before the runner starts rather than after it finishes, so that a
	// run which is killed part way through has still been announced. A run
	// nobody was told about is indistinguishable from a run that never
	// happened, and those call for opposite responses.
	rs := o.openReporting(ctx)
	defer closeSession(rs)
	held.setTarget(o.phaseEmitter(rs, "af test"))
	runStartedAt := o.opts.Clock.Now()
	id := runID(runStartedAt, o.envID)
	o.reportRunStarted(rs, id, "workflows", runStartedAt, len(workflows)+len(terminals)+len(blocked))

	// The personality plan is resolved here, in the process that owns the run
	// identity and the seed, so the runner consumes a fixed assignment rather
	// than drawing one and the run replays. Disabled or absent yields no plan,
	// which the runner reads as one neutral agent per workflow. The run id is
	// the default seed, so a run with no explicit seed still replays within
	// itself and records the seed it used.
	refs := o.diversityRefs(opts.Only)
	if len(blocked) > 0 {
		refs = slices.DeleteFunc(refs, func(ref personality.WorkflowRef) bool {
			return slices.ContainsFunc(blocked, func(r WorkflowResult) bool { return r.Workflow == ref.Name })
		})
	}
	div := personality.Resolve(o.opts.Manifest.Diversity, refs, id)
	var divPtr *personality.Resolved
	if len(div.Assignments) > 0 {
		divPtr = &div
	}

	var report *TestReport
	var watch *invariantWatch
	err = rec.Run("agents", func() error {
		if len(workflows)+len(terminals) == 0 {
			report = &TestReport{}
			return nil
		}
		watch = o.watchInvariants(ctx, opts)
		defer watch.stop()
		r, err := o.driveTasks(ctx, runnerJob{
			ChoiceService: choiceService(o.opts.Manifest, status),
			Decisions:     opts.Decisions, Runner: runner, BaseURL: status.URL, Artifacts: artifacts,
			Workflows: workflows, Personas: o.personaDocs(provisioned),
			Terminal: terminals, Surface: surfaceFor(workflows, terminals),
			Desktop:   o.desktopApp(workflows),
			Mobile:    o.mobileApp(workflows),
			Diversity: divPtr,
			WorkDir:   o.opts.Root, Attempts: opts.Attempts, Headless: !opts.Headed,
			Concurrency: opts.Concurrency,
			LiveSocket:  opts.LiveSocket,
		}, opts.Alternatives)
		report = r
		return err
	})
	if err != nil {
		// Failed, not complete. The runner could not be driven, so nothing was
		// learned about the application, and a run recorded as complete with no
		// verdicts under it says the opposite.
		o.reportRunFinished(rs, id, runStartedAt, nil, "failed")
		return nil, err
	}

	report.addBlocked(blocked)
	if provisioned.VisitorOnly() {
		report.Notes = append(report.Notes, reportpkg.VisitorLimit)
	}

	// First, because a reader who sees only some of the notes has to see this one.
	if oldRunner != "" {
		report.Notes = append([]string{oldRunner}, report.Notes...)
	}

	// The diversity plan is reported as a note, so a reader learns how much
	// behavioral spread the run actually achieved and the seed that replays
	// it. A plan nobody is told about is a plan nobody can reproduce.
	if divPtr != nil {
		report.Notes = append(report.Notes, fmt.Sprintf(
			"personalities: %d built in used across the run, %d distinct strategies, uniqueness %.2f, seed %q. Replay with diversity.seed set to this seed.",
			divPtr.Diagnostics.PersonaCount, divPtr.Diagnostics.StrategyCount,
			divPtr.Diagnostics.UniquenessScore, divPtr.Seed))
	}

	// Asked again after the workflows, of the rows they left behind. This is the
	// only part of a run that looks at the data rather than at the screen, and
	// until it was here the manifest's invariants were parsed, validated,
	// shown in `af explain` and never executed, so a green run said nothing
	// whatsoever about whether they held.
	//
	// A failure to run them does not fail the run. The workflows have already
	// produced a real result and discarding it because a follow up check could
	// not be made would throw away the more expensive answer of the two; the
	// invariants that could not be asked are reported as blocked instead.
	//
	// Timed as the invariants phase. The phase is marked failed when the
	// check could not be made, and the error is not returned, for the reason
	// above; the run carries on either way.
	_ = rec.Run("invariants", func() error {
		o.askAfterWorkflows(ctx, report, watch)

		// Last, because it reads the log of what the workflows made the
		// application do. See markSynthesized: this is the only place the fact
		// that a response was invented can reach a verdict.
		o.markSynthesized(ctx, report, opts.LoadOverlap)
		if n := report.InvariantsBlocked(); n > 0 {
			return fmt.Errorf("%d invariants could not be checked", n)
		}
		return nil
	})
	o.markNotBuilt(report, status.Services)
	// An application that stopped working may have been stopped by the masked
	// copy and not by the change. Which columns nobody chose a replacement for is
	// a fact this side has and the page does not show.
	if report.Failed > 0 {
		if note := o.MaskedByDefaultNote(ctx); note != "" {
			report.Notes = append(report.Notes, note)
		}
	}
	// After the invariants, because the inspection submits every form and fails
	// requests on purpose, and what that leaves in the data is not what the
	// workflows left. It cannot take their results with it: an inspection that
	// did not come back is a finding that says so.
	if inspect && !opts.InterfaceLater {
		_ = rec.Run("interface", func() error {
			ui, findings, uErr := o.InspectInterface(ctx, opts)
			if uErr != nil {
				report.Notes = append(report.Notes, uiinspect.NotInspected(ui)+o.hide(uErr.Error()))
			}
			report.UI, report.UIFindings = ui, findings
			return uErr
		})
	}
	// Only publish the answer the caller receives. The runner's pass can
	// become unverified after the proxy log is read, and a completed run must
	// not be announced while its database checks are still running.
	report.AgentRunID = id
	o.reportVerdicts(rs, id, report.Results)
	o.reportRunFinished(rs, id, runStartedAt, report, "complete")
	// After the run is finished and reported, so the recordings are filed
	// under a run the control plane already holds, and so an upload that is
	// slow or refused can never change the verdict.
	_ = rec.Run("evidence", func() error {
		report.Notes = append(report.Notes, o.uploadEvidence(ctx, rs, id, artifacts, report)...)
		return nil
	})
	report.Phases = rec.Timings()
	report.Notes = append(report.Notes, slices.Concat(o.BrowserNotes(), o.BrowserUnwatched())...)
	return report, nil
}

// declaresChecksOrInvariants reports whether the manifest asks for anything
// that Test can answer without workflows: checks, which the caller runs, or
// invariants, which Test asks of the data.
func (o *Orchestrator) declaresChecksOrInvariants() bool {
	return len(o.opts.Manifest.Checks) > 0 || len(o.opts.Manifest.Invariants) > 0
}

// markSynthesized downgrades a workflow that touched a response a model
// invented.
//
// THE PROMISE THIS KEEPS, which was made in five places and kept in none. The
// proxy's synth mode asks a model to invent a response for a host with no
// sandbox and no fixture, and every description of it says the same thing: a
// workflow that touched one reports unverified rather than passed, because
// what it saw came from a model rather than from the thing under test. The
// sidecar has always recorded `synthesized` on the decision and set an
// `X-Antifailure-Synthesized` response header. Nothing on this side of the
// boundary had a field for it, so the decode dropped it, and the runner's
// mapping from `synthesized-response` to unverified sat there with its only
// producer firing on a completely different condition, a page nobody could
// read. A green run over an invented Stripe charge reported PASSED.
//
// IT HAS TO BE HERE RATHER THAN IN THE RUNNER. The runner drives a browser. A
// synthesized call is made by the APPLICATION, server side, and never appears
// in anything the browser can see. Only the proxy knows, and only the engine
// reads the proxy. That is why the runner emits a window instead of a verdict
// for this case.
//
// Attribution is by time window. Dependent workflows run one after another, so
// a window there holds exactly the decisions its workflow caused. Independent
// workflows may overlap, and then one decision can fall inside two windows and
// is attributed to both. That is deliberate. Each workflow it touches is
// downgraded to unverified, which is the safe direction: an answer that might
// have been invented is never reported as evidence. Assigning it to one of the
// two would be a guess, and a guess here could let an invented response pass.
// The attribution stays honest about what it cannot do: a request the
// application makes AFTER the workflow that triggered it has finished, from a
// background job say, lands on whatever workflow was running then or on none.
// That is recorded rather than hidden, and a decision inside no window is
// reported as a note on the run instead of being attributed to a workflow that
// did not cause it.
//
// A log that cannot be read does not let a pass stand either. The workflows
// produced their results, and discarding those is not the point; what is
// wrong is calling a run clean when the one record that would show an invented
// answer could not be read.
//
// The whole log is read, not a tail. A tail is a window too, and a busy run
// pushes an early synthesized response out of it: a load run or a long agent
// run can write thousands of ordinary decisions after a workflow that touched
// an invented answer, and that workflow would then be reported as passed. The
// cost of reading everything is one log read per run, which is cheap next to
// the run itself.
//
// Two reads cannot be trusted to mean "nothing was invented": one that fails,
// and one that returns nothing at all while the sidecar exists. For those the
// passes cannot stand, because whether a workflow touched an invented response
// is unknown. The one case that changes nothing is an environment with no
// sidecar and no egress declared, where there was never any outbound traffic to
// attribute.
func (o *Orchestrator) markSynthesized(ctx context.Context, report *TestReport, loadOverlap bool) {
	if loadOverlap {
		report.Notes = append(report.Notes, loadOverlapNote)
	}
	read := o.readDecisions
	if read == nil {
		read = o.Decisions
	}
	decisions, err := read(ctx, -1)
	switch {
	case err != nil && egressUndeclaredAndAbsent(o.opts.Manifest, err):
		return
	case err != nil:
		o.markEvidenceUnchecked(report, err.Error())
	case decisions == nil:
		o.markEvidenceUnchecked(report, "the gateway returned no log of its decisions")
	default:
		attributeSynthesized(report, decisions)
		o.noteSkippedNames(report, decisions)
	}
}

// egressUndeclaredAndAbsent is the one read failure that means nothing to
// attribute: the manifest declares no egress and there is no sidecar to read.
// With egress declared, an absent sidecar is not evidence of no traffic.
func egressUndeclaredAndAbsent(m *schema.Manifest, err error) bool {
	return m != nil && m.Egress == nil && strings.Contains(err.Error(), "egress sidecar is absent")
}

// markEvidenceUnchecked makes every passing workflow unverified, because the
// egress log could not be read and so an invented response cannot be ruled
// out. Failures stay failures: a defect the application showed is a defect
// whatever the log holds. The run note names the cause, so a reader can tell
// this apart from a workflow that really did touch an invented answer.
func (o *Orchestrator) markEvidenceUnchecked(report *TestReport, cause string) {
	for i := range report.Results {
		r := &report.Results[i]
		r.cannotCompare = true
		if r.Outcome.Verdict != "pass" {
			continue
		}
		report.Passed--
		report.Unverified++
		r.Outcome.Verdict = "unverified"
		r.Outcome.Cause = "synthesized-response-unchecked"
		r.Outcome.Detail = "This task passed, but the log of outside calls could not be read, so whether " +
			"it touched a response a model invented is unknown. Nothing it showed is evidence " +
			"either way until the log can be read and the run is repeated."
		r.Outcome.Reproduction = nil
	}
	note := fmt.Sprintf("the log of outside calls could not be read (%s), so the run cannot tell whether a task "+
		"touched a response a model invented. Every task that passed is reported as unverified. "+
		"If the log is too large to read (the limit is 64 MiB), repeat the run with a shorter load "+
		"duration or fewer tasks. Otherwise check that the gateway is running with af doctor.", cause)
	if o.opts.Redactor != nil {
		note = o.hide(note)
	}
	report.Notes = append(report.Notes, note)
}

// attributeSynthesized is markSynthesized without the environment, so the
// decision it makes can be tested against a log rather than against a running
// Docker daemon. The reading of the log is the part that needs one; which
// workflow owns which invented response is arithmetic on timestamps.
func attributeSynthesized(report *TestReport, decisions []local.Decision) {
	var synthesized []local.Decision
	refused := 0
	for _, d := range decisions {
		if d.Synthesized && d.Reason == modelcall.LimitReached {
			refused++
		}
		if d.Synthesized {
			synthesized = append(synthesized, d)
		}
	}
	if len(synthesized) == 0 {
		return
	}

	if refused > 0 {
		report.Notes = append(report.Notes, fmt.Sprintf(
			"%s, so %d requests got an error from Antifailure in place of a made up answer.", modelcall.LimitReached, refused))
	}
	attributed := make([]bool, len(synthesized))
	for i := range report.Results {
		r := &report.Results[i]
		from, to, ok := window(r.StartedAt, r.FinishedAt)
		if !ok {
			r.cannotCompare = true
			continue
		}
		var hosts []string
		seen := map[string]bool{}
		for j, d := range synthesized {
			at := d.At
			if at.IsZero() {
				parsed, pErr := time.Parse(time.RFC3339Nano, d.AtRaw)
				if pErr != nil {
					continue
				}
				at = parsed
			}
			if at.Before(from) || at.After(to) {
				continue
			}
			attributed[j] = true
			if !seen[d.Host] {
				seen[d.Host] = true
				hosts = append(hosts, d.Host)
			}
		}
		if len(hosts) == 0 {
			continue
		}
		r.cannotCompare = true
		sort.Strings(hosts)
		// Only a pass is downgraded. A failure is a real finding about the
		// application and stays one: the application did the wrong thing with
		// an invented answer, and calling that unverified would hide a defect
		// behind our own escape hatch. Blocked and unverified are already not
		// passes and are left alone.
		if r.Outcome.Verdict != "pass" {
			continue
		}
		report.Passed--
		report.Unverified++
		r.Outcome.Verdict = "unverified"
		r.Outcome.Cause = "synthesized-response"
		r.Outcome.Detail = fmt.Sprintf(
			"This task passed, and it touched a response a model invented rather than one "+
				"%s returned, so nothing it showed is evidence either way. Give %s a sandbox "+
				"credential or a mock fixture and run it again.",
			strings.Join(hosts, " and "), pick(len(hosts) == 1, "that host", "those hosts"))
		r.Outcome.Reproduction = nil
	}

	// A synthesized call inside no workflow's window is still worth saying.
	// Attributing it to a workflow that did not cause it would be worse than
	// not attributing it, and saying nothing would put the run back where it
	// started.
	stray := map[string]bool{}
	for j, d := range synthesized {
		if !attributed[j] {
			stray[d.Host] = true
		}
	}
	if len(stray) > 0 {
		hosts := make([]string, 0, len(stray))
		for h := range stray {
			hosts = append(hosts, h)
		}
		sort.Strings(hosts)
		report.Notes = append(report.Notes, fmt.Sprintf(
			"a model invented %d responses outside any workflow's run, for %s. They count "+
				"toward no result here. See 'af net log'.",
			countOutside(synthesized, attributed), strings.Join(hosts, ", ")))
	}
}

// countOutside counts the synthesized decisions no workflow claimed.
func countOutside(all []local.Decision, attributed []bool) int {
	n := 0
	for i := range all {
		if !attributed[i] {
			n++
		}
	}
	return n
}

// window parses a workflow's start and end.
//
// A workflow with no window is skipped rather than given the whole run. The
// timestamps come from the runner, and a runner from before they existed, or
// one somebody is driving by hand, sends none: attributing every synthesized
// call in the log to every workflow would be a confident wrong answer, which
// is the failure this whole file is written against.
func window(startedAt, finishedAt string) (time.Time, time.Time, bool) {
	from, err := time.Parse(time.RFC3339Nano, startedAt)
	if err != nil {
		return time.Time{}, time.Time{}, false
	}
	to, err := time.Parse(time.RFC3339Nano, finishedAt)
	if err != nil {
		return time.Time{}, time.Time{}, false
	}
	if to.Before(from) {
		return time.Time{}, time.Time{}, false
	}
	return from, to, true
}

// runnerJob is one invocation of the agent runner.
//
// A struct rather than a growing parameter list because there are two callers
// now: af test drives the environment's own services, and the rolling deploy
// check drives a second environment running the PREVIOUS release, with that
// release's own workflows and personas rather than this one's.
type runnerJob struct {
	ChoiceService string
	Decisions     *DecisionPath
	Runner        string
	// EnvID is the environment being driven, when it is not the orchestrator's own.
	EnvID     string
	BaseURL   string
	Artifacts string
	WorkDir   string
	Workflows []workflowDoc
	Terminal  []terminalDoc
	Surface   string
	// Desktop is the application a desktop run opens, nil for every other
	// run. Built by desktopApp from the workflows this run will actually
	// drive, so a --only that selects no desktop workflow sends no
	// application and the runner is never asked to launch one for nothing.
	Desktop *desktopAppDoc
	// Mobile is the application a phone run drives, nil for every other run,
	// built by mobileApp for the reason Desktop is built by desktopApp.
	Mobile    *mobileAppDoc
	Personas  []personaDoc
	Diversity *personality.Resolved
	Attempts  int
	// Concurrency is the most independent workflows the runner runs at once,
	// zero for the runner's default.
	Concurrency int
	Headless    bool
	// LiveSocket is the watcher's socket path, empty when nobody is watching.
	LiveSocket string
}

// documentFor is the job document a runnerJob becomes, and the one place that
// mapping is written. It was a literal inside driveRunner, which meant the only
// way to learn whether a field made it onto the wire was to run the runner, and
// so no test ever asked: a field added to runnerJob and forgotten here reaches
// the runner as nothing, silently, which is the phone surface's defect again.
func documentFor(job runnerJob, self string) jobDocument {
	return jobDocument{
		ChoiceService: job.ChoiceService,
		Decisions:     job.Decisions, envID: job.EnvID,
		BaseURL: job.BaseURL, Artifacts: job.Artifacts,
		Workflows: job.Workflows, Personas: job.Personas,
		Terminal: job.Terminal, Surface: job.Surface,
		Desktop:   job.Desktop,
		Mobile:    job.Mobile,
		Diversity: job.Diversity,
		AF:        self, WorkDir: job.WorkDir,
		Attempts: job.Attempts, Concurrency: job.Concurrency, Headless: job.Headless,
		Live: job.LiveSocket,
	}
}

// driveRunner writes the job document, runs the runner, and reads its verdict.
//
// A non zero exit with a readable report is a test failure, which the caller
// decides about. Only an unreadable one is an error here, and it is reported
// as AF-AGT-003 so that the runner's own failure is never counted against the
// application.
func (o *Orchestrator) driveRunner(ctx context.Context, job runnerJob) (*TestReport, error) {
	self, err := os.Executable()
	if err != nil {
		// Without the engine's own path the runner cannot read the inbox, so
		// a workflow waiting on a message is blocked rather than failed. That
		// is the right answer and it is said out loud rather than guessed at.
		self = ""
	}

	started := o.opts.Clock.Now()
	// Through invokeRunner rather than starting the subprocess here, so there
	// is still one place that decides how the runner is started and what a
	// runner that writes nothing means. This landed as a second copy of that
	// code, which is the drift its comment was written to prevent.
	stdout, err := o.invokeRunner(ctx, job.Runner, documentFor(job, self))
	if err != nil {
		return nil, err
	}

	report, err := decodeTestReport(stdout)
	if err != nil {
		return nil, err
	}
	if !job.coveredChoices(report.Results, report.PathEvents, report.VerifiedCopies) {
		return nil, aferrors.Coded(aferrors.AFAGT003, "detail", "the runner did not verify every approved opening choice; use a runner that supports alternative_controls")
	}
	report.Duration = o.opts.Clock.Since(started)
	o.explainAndHide(ctx, job.EnvID, report)
	return report, nil
}

// Older runners ignore unknown job fields. A single pass from one of
// them cannot stand in for all the approved controls.
func (job runnerJob) coveredChoices(results []WorkflowResult, events []string, verified int) bool {
	// Replay stops dispatching later tasks at the first differing event.
	diverged := false
	if job.Decisions != nil && len(job.Decisions.Expected) > 0 {
		for i, event := range events {
			if i >= len(job.Decisions.Expected) || job.Decisions.Expected[i] != event {
				diverged = true
				break
			}
		}
	}
	covered := func(name string, count int, nested bool) bool {
		if count == 1 && !nested {
			return true
		}
		for _, r := range results {
			if r.Workflow != name {
				continue
			}
			if nested && r.Outcome.Verdict == "fail" && !slices.ContainsFunc(r.ControlLeaves, func(leaf ControlLeaf) bool { return leaf.Status == "fail" }) {
				return false
			}
			if nested && (r.Outcome.Verdict == "fail" || r.Outcome.Verdict == "pass") && len(r.ControlLeaves) != count {
				return false
			}
			if r.Outcome.Verdict == "pass" {
				if nested {
					for _, leaf := range r.ControlLeaves {
						if leaf.Status != "pass" {
							return false
						}
					}
				}
				if len(r.ControlVerdicts) != count || slices.ContainsFunc(r.ControlVerdicts, func(v string) bool { return v != "pass" }) {
					return false
				}
				if job.ChoiceService != "none" {
					if (job.ChoiceService != "local-v1" && job.ChoiceService != "postgres-v1") || verified < len(r.ControlVerdicts) {
						return false
					}
					verified -= len(r.ControlVerdicts)
				}
			}
		}
		return diverged || slices.ContainsFunc(results, func(r WorkflowResult) bool { return r.Workflow == name })
	}
	for _, w := range job.Workflows {
		if !covered(w.Name, 1+len(w.AlternativeControls), false) {
			return false
		}
	}
	for _, w := range job.Terminal {
		count := 1 + len(w.AlternativeControls)
		if w.NestedControls != nil {
			count += w.NestedControls.Paths() - 1
		}
		if !covered(w.Name, count, w.NestedControls != nil) {
			return false
		}
	}
	return true
}

// explainAndHide takes the secrets out last, because what was refused is named by its
// address, and a secret can be in one.
func (o *Orchestrator) explainAndHide(ctx context.Context, envID string, report *TestReport) {
	o.explainRefusals(ctx, envID, report)
	report.Results = withoutSecrets(o, report.Results)
}

// decodeTestReport reads the runner's result document. Every address the report
// keeps is reduced again here, so a report that leaves the engine carries names
// only in its queries, whatever the runner sent: a token that a sign in carried
// must not reach a stored report because one side of the boundary missed it.
func decodeTestReport(stdout []byte) (*TestReport, error) {
	var report TestReport
	if err := json.Unmarshal(stdout, &report); err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFAGT003,
			"detail", "the runner's output could not be read: "+err.Error())
	}
	for i := range report.Results {
		r := &report.Results[i]
		r.Visited = urlshape.ReduceAll(r.Visited)
		r.Requests = reduceObservedRequests(r.Requests)
		r.Refused = readRefused(r.Refused)
		r.ServerErrors = reduceServerErrors(r.ServerErrors)
		// The free text a runner wrote can hold an address a sign in left in a
		// sentence: a step, the outcome's detail and reproduction, and a failed
		// request. Each is scrubbed here, so one side of the boundary missing an
		// address never lets it into a stored report.
		r.Steps = urlshape.ScrubAll(r.Steps)
		r.Alternatives = urlshape.ScrubAll(r.Alternatives)
		// A status outside the known set counts as blocked, so a word the runner
		// made up can neither pass a choice nor reach a stored report.
		for j, verdict := range r.ControlVerdicts {
			if !reportpkg.Known(verdict) {
				r.ControlVerdicts[j] = "blocked"
			}
		}
		for j, leaf := range r.ControlLeaves {
			if !reportpkg.Known(leaf.Status) && leaf.Status != "changed" && leaf.Status != "not-run" {
				r.ControlLeaves[j].Status = "blocked"
			}
		}
		r.Outcome.Detail = urlshape.ScrubText(r.Outcome.Detail)
		r.Outcome.Reproduction = urlshape.ScrubAll(r.Outcome.Reproduction)
		r.Evidence.Failed = urlshape.ScrubAll(r.Evidence.Failed)
		r.Evidence.Console = urlshape.ScrubAll(r.Evidence.Console)
	}
	return &report, nil
}

// reduceServerErrors reduces the address of each page that failed. One whose address
// cannot be read keeps its entry, because the page failed all the same.
func reduceServerErrors(in []ServerError) []ServerError {
	for i := range in {
		if in[i].Page = urlshape.Reduce(in[i].Page); in[i].Page == "" {
			in[i].Page = "/" + urlshape.TokenSegment
		}
	}
	return in
}

// reduceObservedRequests reduces the path of each request the application
// received, dropping one whose path reduces to nothing and one that repeats an
// earlier method and path. A nil input stays nil, so an absent observation
// stays absent.
func reduceObservedRequests(in []ObservedRequest) []ObservedRequest {
	if in == nil {
		return nil
	}
	out := make([]ObservedRequest, 0, len(in))
	seen := map[string]bool{}
	for _, r := range in {
		path := urlshape.Reduce(r.Path)
		if path == "" {
			continue
		}
		key := r.Method + " " + path
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, ObservedRequest{Method: r.Method, Path: path})
	}
	return out
}

// findRunner locates the runner's entry point.
//
// Looked for inside the checkout first, so a checkout works with no
// installation, then where an install put one, then beside the binary, so an
// installed engine finds an installed runner. A clear refusal beats a
// mysterious exec failure.
//
// The candidate list is shared with `af runner install`, which is the whole
// point of it living in runnerpath. This function used to keep its own copy:
// o.opts.Root and one level above it, and nothing else. o.opts.Root is the
// directory holding the manifest, so a project one directory further down than
// that never reached the runner at the top of its own checkout. Every nightly
// leg that ran an example under examples/ failed here, naming four paths and
// not the one the runner was in, and so did any customer whose manifest is not
// at the top of their repository.
//
// Nearest that CAN RUN, not simply nearest. Widening the search to the top of
// the checkout put this repository's own runner/ ahead of ~/.antifailure/runner
// for every run inside it, and on a fresh checkout runner/ is source with no
// node_modules. So `af runner install` populated Home, `af runner check` read
// Home and said ready, and the run took runner/ and died inside node with
// ERR_MODULE_NOT_FOUND on playwright. A directory that cannot resolve the
// dependencies it declares is not a runner, and runnerpath.Choose is where
// that is decided, so this and `af runner check` cannot answer about different
// trees again.
func (o *Orchestrator) findRunner(override string) (string, error) {
	if override != "" {
		if _, err := os.Stat(override); err == nil {
			return override, nil
		}
		return "", aferrors.Coded(aferrors.AFAGT004, "detail", "looked in "+override)
	}
	choice := runnerpath.Choose(o.opts.Root)
	if choice.Runner.Exists() {
		// Said out loud rather than substituted quietly. A nearer runner that
		// cannot run is still the one somebody is editing, and watching your
		// edits do nothing because a different copy ran is a worse afternoon
		// than being told which copy ran.
		//
		// Guarded because a directly constructed Orchestrator has no progress
		// func, and a run must not crash for want of somewhere to say this.
		for _, p := range choice.InCheckout() {
			if o.progress != nil {
				o.progress(fmt.Sprintf("the runner at %s %s, so this run uses the one at %s",
					p.Dir, p.Why(), choice.Runner.Dir))
			}
		}
		return choice.Runner.Entry, nil
	}
	// A runner that is present and cannot run is a better thing to report than
	// the list of every path that held nothing. This case used to be returned
	// as success, and af test then died inside node with ERR_MODULE_NOT_FOUND,
	// which named a package rather than the fact that the runner was never
	// installed.
	if len(choice.PassedOver) > 0 {
		p := choice.PassedOver[0]
		return "", aferrors.Coded(aferrors.AFAGT004,
			"detail", "the runner at "+p.Dir+" "+p.Why()+
				", and no other runner was found; install one with: af runner install (a build from source needs --from <your antifailure checkout>/runner)")
	}
	candidates := make([]string, 0, len(choice.Looked))
	for _, d := range choice.Looked {
		candidates = append(candidates, filepath.Join(d, "src", "main.ts"))
	}
	return "", aferrors.Coded(aferrors.AFAGT004,
		"detail", "looked in "+strings.Join(candidates, ", "))
}

// OldRunnerNote is the note for a run that findRunner gives a copy of the runner that
// is not the one that came with this af. A runner that was named is left alone.
func (o *Orchestrator) OldRunnerNote(override string) string {
	if override != "" {
		return ""
	}
	return runnerpath.Choose(o.opts.Root).Runner.OldNote()
}

// NoRunner reports that this machine has no runner that can start, so no task and no
// page check can give an answer. A runner that was named is left to findRunner, which
// says what is wrong with that path.
func (o *Orchestrator) NoRunner(override string) bool {
	return override == "" && !runnerpath.Choose(o.opts.Root).Runner.Exists()
}

func (o *Orchestrator) workflowDocs(only []string) []workflowDoc {
	wanted := map[string]bool{}
	for _, n := range only {
		wanted[n] = true
	}
	var out []workflowDoc
	for _, w := range o.opts.Manifest.Workflows {
		if len(wanted) > 0 && !wanted[w.Name] {
			continue
		}
		doc := workflowDoc{
			AlternativeControls: w.AlternativeControls,
			Control:             w.Control,
			Name:                w.Name, Description: w.Description, Persona: w.Persona,
			defaultPersona: w.Persona != "" && !o.opts.Manifest.AskedForPersona(w),
			OpenOnly:       w.OpensStartPage(),
			Personas:       w.Personas, Expect: w.Expect, StartPath: w.StartPath,
			Independent: w.Independent,
			surface:     string(w.Surface),
		}
		if w.Budget != nil {
			doc.MaxSteps = w.Budget.Steps
			if d, err := manifest.ParseDuration(w.Budget.Duration); err == nil && d > 0 {
				doc.MaxMs = d.Milliseconds()
			}
		}
		out = append(out, doc)
	}
	return out
}

// terminalDocs builds the command line workflows the run will drive, filtered
// by the same --only set the browser ones are, so a person naming one workflow
// gets that workflow whichever surface it is written for.
//
// The working directory is resolved HERE and sent absolute. The runner is a
// subprocess started from somewhere the manifest never mentions, so a relative
// path resolved there would mean a different directory than the one the author
// wrote down, and the symptom would be a program that could not find its own
// files for a reason nothing in the report could name.
func (o *Orchestrator) terminalDocs(only []string) []terminalDoc {
	wanted := map[string]bool{}
	for _, n := range only {
		wanted[n] = true
	}
	var out []terminalDoc
	for i := range o.opts.Manifest.TerminalWorkflows {
		w := &o.opts.Manifest.TerminalWorkflows[i]
		if len(wanted) > 0 && !wanted[w.Name] {
			continue
		}
		doc := terminalDoc{
			NestedControls:      w.NestedControls,
			AlternativeControls: w.AlternativeControls,
			FollowControls:      w.FollowControls,
			Control:             w.Control,
			Name:                w.Name, Command: w.Command, Args: w.Args,
			Input: w.Input, Expect: w.Expect, Never: w.Never,
			Cwd: o.opts.Root,
		}
		if w.Cwd != "" {
			doc.Cwd = w.Cwd
			if !filepath.IsAbs(doc.Cwd) {
				doc.Cwd = filepath.Join(o.opts.Root, w.Cwd)
			}
		}
		if w.Screen != nil {
			doc.Screen = &terminalScreenDoc{Rows: w.Screen.Rows, Cols: w.Screen.Cols}
		}
		if w.Budget != nil {
			if d, err := manifest.ParseDuration(w.Budget.Duration); err == nil && d > 0 {
				doc.MaxMs = d.Milliseconds()
			}
		}
		out = append(out, doc)
	}
	return out
}

// desktopApp is the application this run opens, or nil when nothing in it
// drives the desktop.
//
// THE HOP THAT DID NOT EXIST. A workflow could name the desktop surface, the
// engine could select the desktop driver, and the runner had nothing to open:
// `runDesktop` is given an application or it refuses the run, and no manifest
// could name one. The surface was reachable and the run was dead one field
// short of working.
//
// Read from the workflows this run will actually drive rather than from the
// manifest alone, so a --only that selects no desktop workflow sends no
// application. A document carrying an application nothing opens would invite
// the runner to launch something for a run with no use for it, and the
// validator's refusal of that manifest is the answer to the question this
// keeps honest rather than a reason to stop asking it.
//
// The path is made absolute HERE. The runner is a subprocess started from
// somewhere the manifest never mentions, so a relative path resolved there
// would name a different file, and the symptom would be an application that
// could not be found for a reason nothing in the report could name.
func (o *Orchestrator) desktopApp(workflows []workflowDoc) *desktopAppDoc {
	app := o.opts.Manifest.Desktop
	if app == nil {
		return nil
	}
	drives := false
	for _, w := range workflows {
		if w.surface == string(schema.SurfaceDesktop) {
			drives = true
			break
		}
	}
	if !drives {
		return nil
	}

	resolved := app.Application
	if !filepath.IsAbs(resolved) {
		resolved = filepath.Join(o.opts.Root, resolved)
	}
	if app.Kind == schema.DesktopMacOS {
		// Name rather than Process, because this document is MacTarget's
		// input and that is what MacTarget calls it. Normalisation has
		// already derived it from the bundle when the manifest left it out,
		// so this never sends an empty one for a native application.
		return &desktopAppDoc{
			Kind: app.Kind, Args: app.Args,
			BundlePath: resolved, Name: app.Process,
		}
	}
	return &desktopAppDoc{Kind: app.Kind, Args: app.Args, ExecutablePath: resolved}
}

// mobileApp is the application a phone run drives, or nil when none of the
// workflows this run will actually drive is on a phone. Built from the same
// filtered list desktopApp is, so a --only that selects no phone workflow
// sends no application. A relative App is resolved against the project root
// before it is sent, for the reason desktopApp gives: the runner is started
// from somewhere the manifest never mentions.
func (o *Orchestrator) mobileApp(workflows []workflowDoc) *mobileAppDoc {
	app := o.opts.Manifest.Mobile
	if app == nil {
		return nil
	}
	drives := false
	for _, w := range workflows {
		if w.surface == string(schema.SurfaceIOS) || w.surface == string(schema.SurfaceAndroid) {
			drives = true
			break
		}
	}
	if !drives {
		return nil
	}
	doc := &mobileAppDoc{ID: app.ID, Device: app.Device}
	if app.App != "" {
		doc.App = app.App
		if !filepath.IsAbs(doc.App) {
			doc.App = filepath.Join(o.opts.Root, doc.App)
		}
	}
	return doc
}

// surfaceFor is which surface the runner is told this run drives, which is
// which DRIVER it dispatches.
//
// It is read from what the workflows say they drive, so a manifest is what
// selects a driver. Until this read the manifest, a surface could be built,
// registered and available in the runner and still reachable from nothing,
// which is the defect this whole seam exists to close: the terminal driver
// lived that way for its whole life and the desktop driver was one merge away
// from the same.
//
// "terminal" only when there is nothing for a browser to do. A run with both
// kinds is a web run that also has terminal workflows in it, and saying
// otherwise would stop the browser half from running at all. A run with
// neither cannot reach here: Test refuses it above.
//
// The workflows have one surface between them, because the runner dispatches
// ONE driver per run and hands it the whole list. A manifest that mixes them
// is refused at validation rather than here, so the message arrives before an
// environment is built.
func surfaceFor(workflows []workflowDoc, terminals []terminalDoc) string {
	if len(workflows) == 0 {
		if len(terminals) > 0 {
			return "terminal"
		}
		return ""
	}
	// Normalisation fills every workflow's surface in, and validation refuses
	// a manifest whose browser-shaped workflows do not agree, so the first one
	// speaks for all of them. Empty means web, which the runner defaults to.
	if s := workflows[0].surface; s != string(schema.SurfaceWeb) {
		return s
	}
	return ""
}

// diversityRefs is the workflow name and personality pin the resolver needs,
// filtered by the same --only set that workflowDocs uses, so the personality
// plan covers exactly the workflows that run and no others.
func (o *Orchestrator) diversityRefs(only []string) []personality.WorkflowRef {
	wanted := map[string]bool{}
	for _, n := range only {
		wanted[n] = true
	}
	var out []personality.WorkflowRef
	for _, w := range o.opts.Manifest.Workflows {
		if len(wanted) > 0 && !wanted[w.Name] {
			continue
		}
		out = append(out, personality.WorkflowRef{Name: w.Name, Personality: w.Personality})
	}
	return out
}

// A task that names several users needs every one of them.
func availableWorkflows(all []workflowDoc, people *personas.Result) (run []workflowDoc, blocked []WorkflowResult) {
	if !people.VisitorOnly() {
		return all, nil
	}
	for _, w := range all {
		if w.defaultPersona {
			w.Persona = ""
		}
		if people.Missing[w.Persona] || slices.ContainsFunc(w.Personas, func(name string) bool { return people.Missing[name] }) {
			r := WorkflowResult{Workflow: w.Name}
			r.Outcome.Verdict = "blocked"
			r.Outcome.Cause = "environment-incomplete"
			r.Outcome.Detail = reportpkg.NoUsersTable
			blocked = append(blocked, r)
			continue
		}
		run = append(run, w)
	}
	return run, blocked
}

func (r *TestReport) addBlocked(blocked []WorkflowResult) {
	r.Results = append(r.Results, blocked...)
	r.Blocked += len(blocked)
}

func (o *Orchestrator) personaDocs(provisioned *personas.Result) []personaDoc {
	var out []personaDoc
	for _, p := range o.opts.Manifest.Personas {
		if provisioned != nil && provisioned.Missing[p.Name] {
			continue
		}
		login := string(p.Login)
		if login == "" {
			login = string(schema.LoginPassword)
		}
		doc := personaDoc{
			Name: p.Name, Email: p.Email, Phone: p.Phone, Role: p.Role, Login: login,
			Tenant: p.Tenant, SignInPath: p.SignInPath,
		}

		// Taken from what provisioning actually created, rather than derived
		// again here. Two derivations that agree today are two derivations
		// that can disagree tomorrow, and the symptom would be a sign in
		// refused for a password that is correct everywhere except in the one
		// place it is typed.
		if provisioned != nil {
			if account, ok := provisioned.Account(p.Name); ok {
				doc.Email = account.Email
				doc.Phone = account.Phone
				doc.Password = account.Password.Reveal()
				doc.TOTPSecret = account.TOTPSecret.Reveal()
				out = append(out, doc)
				continue
			}
		}
		out = append(out, doc)
	}
	return out
}

// LoadOptions configure a load run.
//
// Duration and Scale are what the CALLER asked for, and zero means the caller
// did not ask. That distinction is the whole point of the two Default fields
// beside them, and it exists because it was missing: a cobra flag holds its
// default value whether or not anybody typed it, so `af load run` handed 60s
// and scale 1.0 down here on every invocation and the manifest's own
// load.scale and load.duration were unreachable. A repository whose manifest
// said `scale: 0.05` because it was pointing this at something fragile got
// production's full arrival rate, while `af explain` read the 5 percent back
// correctly. Only the command knows whether a value was typed; only these
// fields let it say so.
type LoadOptions struct {
	// Duration and Scale override the manifest. Zero means the caller did not
	// ask, and the manifest decides.
	Duration time.Duration
	Scale    float64
	// DefaultDuration and DefaultScale apply when neither the caller nor the
	// manifest named one. They are the command's own defaults, carried here
	// rather than baked into a flag, so that an untyped flag cannot be
	// mistaken for a choice.
	DefaultDuration time.Duration
	DefaultScale    float64
	// Ceiling caps the resolved values at the two Default fields, for a
	// caller whose defaults are a promise rather than a preference.
	// `af load smoke` promises a short burst; a manifest asking for five
	// minutes at production's rate must not silently turn one into a full
	// run. It only ever lowers, so it cannot cause the defect above.
	Ceiling bool

	Seed     int64
	Progress func(load.Progress)
	// Cover asks for every route of the shape to be sent at least once. Set by
	// `af load smoke`, whose promise is that the environment answered each
	// declared route, which a random sample cannot promise.
	Cover bool
}

// ResolveLoadRate settles how long to send for and at what multiple of
// production's rate.
//
// Three sources in precedence order, and the order is the fix: what the caller
// explicitly asked for, then what the manifest configured, then the caller's
// own fallback. A caller that passes its fallback in the first slot, which is
// what a cobra flag default does, makes the middle one unreachable.
//
// Exported because the defect was a disagreement between two layers about
// exactly this, and neither could see the other. The command decides what the
// user typed; the engine decides what that means beside the manifest. A test
// that asserts one of those and not the seam between them stayed green through
// the whole thing.
func ResolveLoadRate(opts LoadOptions, cfg *schema.Load) (time.Duration, float64) {
	duration := opts.Duration
	if duration <= 0 && cfg != nil && cfg.Duration != "" {
		if d, parseErr := time.ParseDuration(cfg.Duration); parseErr == nil {
			duration = d
		}
	}
	if duration <= 0 {
		duration = opts.DefaultDuration
	}
	scale := opts.Scale
	if scale <= 0 && cfg != nil && cfg.Scale > 0 {
		scale = cfg.Scale
	}
	if scale <= 0 {
		scale = opts.DefaultScale
	}

	// The cap applies to the manifest and to the default, never to a typed
	// flag: somebody who types --duration 5m on a smoke has said what they
	// want, and refusing it would be a second surprise rather than a fix.
	if opts.Ceiling {
		if opts.Duration <= 0 && opts.DefaultDuration > 0 && duration > opts.DefaultDuration {
			duration = opts.DefaultDuration
		}
		if opts.Scale <= 0 && opts.DefaultScale > 0 && scale > opts.DefaultScale {
			scale = opts.DefaultScale
		}
	}
	return duration, scale
}

// Load sends traffic shaped like production's at the environment.
//
// The shape comes from the manifest's source when one is configured, and from
// a default otherwise. The default says so in the report, because a shape that
// is a guess and a shape that is production's should never be mistaken for
// each other.
func (o *Orchestrator) Load(ctx context.Context, opts LoadOptions) (*load.Result, []load.Route, error) {
	status, err := o.Status(ctx)
	if err != nil {
		return nil, nil, err
	}
	if status.URL == "" {
		return nil, nil, aferrors.Coded(aferrors.AFLOD010,
			"detail", "nothing is running for this branch; bring it up with 'af up' first")
	}
	defer o.Using("af load")()

	shape, err := o.trafficShape()
	if err != nil {
		return nil, nil, err
	}
	cfg := o.opts.Manifest.Load
	safe, unsafe := o.SafeRoutes()
	// Production's own p95 per route, for the routes this shape could not
	// carry one for. Without it load.thresholds.p95_increase is a threshold
	// with nothing on the other side of the comparison, which is what this
	// repository's own manifest says of it: "It was set to 0.5 here and had
	// never once been able to fire."
	profile, profileWhy := o.trafficProfile()
	shape, filled := withProfileBaselines(shape, profile)
	baselines := baselineNote(shape, profile, filled, profileWhy)
	sendable, refused := shape.Safe(safe, unsafe)
	if len(sendable.Routes) == 0 {
		return nil, refused, aferrors.Coded(aferrors.AFLOD010,
			"detail", "every route in the shape is unsafe to send; add safe_routes to the manifest")
	}

	duration, scale := ResolveLoadRate(opts, cfg)

	res, err := load.Run(ctx, load.Options{
		BaseURL: status.URL, Shape: sendable, Scale: scale, Duration: duration,
		Seed: opts.Seed, Clock: o.opts.Clock, Progress: opts.Progress,
		Baselines: baselines, Cover: opts.Cover,
	})
	return res, refused, err
}

// ScenarioOptions configure a scenario run.
type ScenarioOptions struct {
	// Only runs just the named scenarios. Empty runs all of them.
	Only []string
	Seed int64
	// Concurrency bounds requests in flight, as it does for the mix.
	Concurrency int
	Progress    func(load.Progress)
}

// Scenarios runs the declared journeys against the environment.
//
// Beside the mix rather than instead of it: a scenario says what order the
// requests come in and what must hold afterwards, and the mix says what the
// rest of production is doing at the same time. Both are sent by the same
// generator and both obey the same safe list.
func (o *Orchestrator) Scenarios(ctx context.Context, opts ScenarioOptions) ([]load.ScenarioResult, error) {
	status, err := o.Status(ctx)
	if err != nil {
		return nil, err
	}
	if status.URL == "" {
		return nil, aferrors.Coded(aferrors.AFLOD010,
			"detail", "nothing is running for this branch; bring it up with 'af up' first")
	}

	runs, err := o.scenarioRuns(opts.Only)
	if err != nil {
		return nil, err
	}
	if len(runs) == 0 {
		return nil, aferrors.Coded(aferrors.AFLOD010,
			"detail", "no scenarios are declared; add load.scenarios to the manifest")
	}

	safe, unsafe := o.SafeRoutes()

	return load.RunScenarios(ctx, load.ScenarioOptions{
		BaseURL: status.URL, Runs: runs,
		SafeRoutes: safe, UnsafeRoutes: unsafe,
		Seed: opts.Seed, Concurrency: opts.Concurrency,
		Clock: o.opts.Clock, Progress: opts.Progress,
	})
}

// scenarioRuns reads and validates every scenario the manifest declares.
//
// All of them are read before any of them runs, so a typo in the third
// document is a message rather than a run that sends two journeys and then
// stops halfway.
func (o *Orchestrator) scenarioRuns(only []string) ([]load.ScenarioRun, error) {
	cfg := o.opts.Manifest.Load
	if cfg == nil {
		return nil, nil
	}
	wanted := map[string]bool{}
	for _, name := range only {
		wanted[name] = true
	}

	var runs []load.ScenarioRun
	seen := map[string]string{}
	for _, entry := range cfg.Scenarios {
		full := filepath.Join(o.opts.Root, filepath.FromSlash(entry.Path))
		body, err := os.ReadFile(full)
		if err != nil {
			return nil, aferrors.Wrap(err, aferrors.AFLOD013, "path", entry.Path, "detail", err.Error())
		}
		sc, err := load.ParseScenario(body)
		if err != nil {
			return nil, aferrors.Wrap(err, aferrors.AFLOD013, "path", entry.Path, "detail", err.Error())
		}
		if where, dup := seen[sc.Name]; dup {
			return nil, aferrors.Coded(aferrors.AFLOD013, "path", entry.Path,
				"detail", fmt.Sprintf("the scenario name %q is already used by %s", sc.Name, where))
		}
		seen[sc.Name] = entry.Path
		if len(wanted) > 0 && !wanted[sc.Name] {
			continue
		}

		run := load.ScenarioRun{Scenario: sc, Sessions: entry.Sessions, Iterations: entry.Iterations}
		if entry.StartAfter != "" {
			d, err := time.ParseDuration(entry.StartAfter)
			if err != nil {
				return nil, aferrors.Wrap(err, aferrors.AFLOD013, "path", entry.Path,
					"detail", fmt.Sprintf("start_after %q is not a duration", entry.StartAfter))
			}
			run.StartAfter = d
		}
		runs = append(runs, run)
	}
	if len(wanted) > 0 && len(runs) == 0 {
		return nil, aferrors.Coded(aferrors.AFLOD010,
			"detail", "no scenario matched the names given")
	}
	return runs, nil
}

// Thresholds returns the limits a load run is judged against.
func (o *Orchestrator) Thresholds() (p95Increase, errorRate float64) {
	if o.opts.Manifest.Load == nil || o.opts.Manifest.Load.Thresholds == nil {
		return 0, 0
	}
	t := o.opts.Manifest.Load.Thresholds
	return t.P95Increase, t.ErrorRate
}

// trafficShape reads the mix from whatever source is configured.
func (o *Orchestrator) trafficShape() (load.Shape, error) {
	cfg := o.opts.Manifest.Load
	if cfg == nil || cfg.Source == "" || cfg.Source == schema.LoadNone {
		// The safe list before the default, because a project that wrote one
		// has said more about its own traffic than the default knows. The
		// default's only route is `GET /`, and Safe below can only remove
		// routes, so a manifest naming four pages and no source produced an
		// empty mix and AF-LOD-010 on every run. Falling back when nothing
		// concrete survives keeps the smoke test for a manifest whose safe
		// list is a single glob.
		if cfg != nil {
			if shape, ok := load.ShapeFromSafeRoutes(cfg.SafeRoutes); ok {
				return shape, nil
			}
		}
		return load.DefaultShape(), nil
	}

	switch cfg.Source {
	case schema.LoadAccessLog, schema.LoadOTel:
	default:
		// Datadog and New Relic used to reach here. They were in the schema,
		// so a person could set them, and they were refused at run time, so
		// they could never work. They are gone from the schema now and this
		// arm catches a manifest that reached the engine without being
		// validated, naming what does work rather than what does not.
		return load.Shape{}, aferrors.Coded(aferrors.AFLOD012, "source", string(cfg.Source))
	}

	path := cfg.SourceConfig["path"]
	if path == "" {
		return load.Shape{}, aferrors.Coded(aferrors.AFLOD010,
			"detail", "the load source is "+string(cfg.Source)+" and no source_config.path is configured")
	}
	body, err := os.ReadFile(filepath.Join(o.opts.Root, filepath.FromSlash(path)))
	if err != nil {
		return load.Shape{}, aferrors.Wrap(err, aferrors.AFLOD010, "detail", err.Error())
	}

	if cfg.Source == schema.LoadOTel {
		read, err := load.FromOTLP(body)
		if err != nil {
			// The skip counts go in the message. An export full of client
			// spans and an export whose exporter wrote the old attribute
			// names both produce nothing, and "no requests were found" is a
			// much harder message to act on than the reason.
			return load.Shape{}, aferrors.Coded(aferrors.AFLOD010,
				"detail", err.Error()+" in "+path+describeSkipped(read.Skipped))
		}
		return read.Shape, nil
	}

	shape := load.FromAccessLog(strings.Split(string(body), "\n"))
	if len(shape.Routes) == 0 {
		return load.Shape{}, aferrors.Coded(aferrors.AFLOD010,
			"detail", "no requests could be read from "+path)
	}
	if shape.RequestsPerSecond == 0 {
		// No line in the log carried a readable timestamp, so the arrival
		// rate is a guess. It says so in the source, because presenting a
		// guessed rate as production's is how a load run reports a number
		// nobody measured.
		shape.RequestsPerSecond = 10
		shape.Source = "access_log, arrival rate assumed"
	}
	return shape, nil
}

// describeSkipped renders what a trace read passed over, worst first.
func describeSkipped(skipped map[string]int) string {
	if len(skipped) == 0 {
		return ""
	}
	type pair struct {
		reason string
		n      int
	}
	pairs := make([]pair, 0, len(skipped))
	for reason, n := range skipped {
		pairs = append(pairs, pair{reason, n})
	}
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].n != pairs[j].n {
			return pairs[i].n > pairs[j].n
		}
		return pairs[i].reason < pairs[j].reason
	})
	parts := make([]string, 0, len(pairs))
	for _, p := range pairs {
		parts = append(parts, fmt.Sprintf("%d %s", p.n, p.reason))
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

// pick chooses between two words. Not plural, which is next door in oracle.go
// and prefixes the count, and a count in front of "that host" reads wrong.
func pick(one bool, a, b string) string {
	if one {
		return a
	}
	return b
}

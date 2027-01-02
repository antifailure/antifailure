package mcp

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// CheckOptions is what check_change passes to the check.
//
// There is no base commit and no list of checks to leave out. A caller that
// chose the base could choose one with no difference and call that a pass.
type CheckOptions struct {
	// Progress receives one line at a time, for the server log. It may be nil.
	Progress func(line string)
}

// checkChange runs every check the change calls for, exactly as af test does.
// Its report says for itself what did not run.
type checkChange func(ctx context.Context, opts CheckOptions) (report.Run, error)

// cancelPoll is how often a running check looks for a cancel request.
const cancelPoll = time.Second

// maxGapsReported bounds the list of checks with no answer.
const maxGapsReported = 15

// changeAnswer is the detail of a finished check_change run. The problems
// themselves are the run's findings.
type changeAnswer struct {
	// MayMerge is yes, no or could_not_tell.
	MayMerge string `json:"may_merge"`
	Why      string `json:"why"`
	// NotChecked are the checks that were meant to run and have no answer.
	NotChecked      []uncheckedPart `json:"not_checked"`
	NotCheckedTotal int             `json:"not_checked_total"`
	// From says which check this is, when the caller asked for the last one.
	From *checkedBy `json:"last_check,omitempty"`
	Next []string   `json:"next"`
	// StoppedBy is the error that ended the check early, when one did.
	StoppedBy *errorCause `json:"stopped_by,omitempty"`
	Branch    string      `json:"branch,omitempty"`
	Commit    string      `json:"commit,omitempty"`
	// CopyLeftRunning says a copy of the application is still up.
	CopyLeftRunning bool   `json:"copy_left_running"`
	URL             string `json:"url,omitempty"`
	// NoProductionData says the database was built from the migrations alone.
	NoProductionData bool            `json:"no_production_data,omitempty"`
	Migration        *migrationTimes `json:"migration,omitempty"`
	Load             *loadNumbers    `json:"load,omitempty"`
}

// uncheckedPart is one check with no answer. The reason is held back, because an
// error, a page or a file in the change wrote it.
type uncheckedPart struct {
	Kind  string `json:"kind"`
	Says  string `json:"says"`
	Next  string `json:"next"`
	Name  string `json:"name,omitempty"`
	Count int    `json:"count"`
}

// migrationTimes is what the migrations did, in numbers.
type migrationTimes struct {
	Skipped int        `json:"skipped,omitempty"`
	Edited  int        `json:"edited,omitempty"`
	Pending int        `json:"pending_migrations"`
	TotalMS float64    `json:"total_ms"`
	Locks   []lockTime `json:"locks"`
}

type lockTime struct {
	Table    string  `json:"table"`
	Mode     string  `json:"mode"`
	HeldMS   float64 `json:"held_ms"`
	Blocking bool    `json:"blocking"`
}

type loadNumbers struct {
	Requests  int     `json:"requests"`
	PerSecond float64 `json:"per_second"`
	P95MS     float64 `json:"p95_ms"`
	Failed    float64 `json:"failed_share"`
}

// newCheckChangeTool builds check_change.
func newCheckChangeTool(p *Project, eng *Engine, check checkChange) *Tool {
	return &Tool{
		Name: "check_change", Title: "Check my change",
		// It starts a copy of the application and leaves it up.
		ReadOnly: false,
		Description: "Check the change on this branch before it merges. This is the tool to " +
			"use after you edit code. It reads the diff and runs every check the change " +
			"calls for: the project's own tests, the migrations on a copy of your data, " +
			"the app in a real browser, the data rules, and the security checks, such as " +
			"whether one customer can see another customer's data. It is the same check " +
			"as af test. It returns a run_id at once and takes minutes. Poll " +
			"get_rehearsal_run with it. The finished run says whether the change may " +
			"merge, what is wrong, where, and what to do next. It starts a temporary copy " +
			"of your app, called an app copy, if none is running, and leaves it running.",
		Input: &Schema{Type: "object", Properties: map[string]*Schema{
			"project_id":      projectIDSchema(),
			"idempotency_key": idempotencyKeySchema(),
		}},
		Handler: func(_ context.Context, call *Call, args map[string]any) (any, *Fault) {
			if fault := p.checkAssertion(args); fault != nil {
				return nil, fault
			}
			if check == nil {
				return nil, faultf(FaultUnsupported,
					"NOT AVAILABLE. This build cannot check a whole change through this server, "+
						"so nothing was checked. This is not a pass. Run 'af test' in a terminal.")
			}
			// Its own refusal would name a flag, which this tool does not have.
			if _, err := currentBranch(p.Root); err != nil {
				return nil, refineBranchFault(asFault(err))
			}
			return eng.Submit(call, "check_change", args,
				func(ctx context.Context, runID string) (string, *ResultBody, *Fault) {
					return runCheckChange(ctx, eng, runID, check)
				})
		},
	}
}

func runCheckChange(
	ctx context.Context, eng *Engine, runID string, check checkChange,
) (string, *ResultBody, *Fault) {
	eng.Phase(ctx, runID, "checking the change")

	// The run context belongs to the server, so a cancel request reaches the
	// check only through this watcher.
	checkCtx, stop := context.WithCancel(ctx)
	watched := make(chan struct{})
	go func() {
		defer close(watched)
		tick := time.NewTicker(cancelPoll)
		defer tick.Stop()
		for {
			select {
			case <-checkCtx.Done():
				return
			case <-tick.C:
				if eng.Cancelled(ctx, runID) {
					stop()
					return
				}
			}
		}
	}()
	run, err := check(checkCtx, CheckOptions{Progress: func(line string) { eng.logf("%s", safeText(line, 400)) }})
	stopped := checkCtx.Err() != nil
	stop()
	<-watched

	if stopped || errors.Is(err, context.Canceled) {
		return "", nil, &Fault{Code: FaultSafetyUnavailable, Retryable: true, wrapped: err,
			Detail: "The check was stopped before it finished, so it says nothing about the change."}
	}
	if err != nil && foundNothing(run) {
		// The cause goes into the detail, because a stored run keeps only that.
		return "", nil, &Fault{Code: FaultSafetyUnavailable, Retryable: true, wrapped: err, withoutCause: true,
			Detail: "The change could not be checked, so there is no answer about it. This is not a pass. " +
				causeWithoutValues(err).sentences()}
	}
	native, body := describeChange(run, err)
	return native, body, nil
}

// foundNothing reports a run that has nothing to say beside its error.
func foundNothing(run report.Run) bool {
	return run.Stopped == "" && len(run.Workflows)+len(run.Checks)+len(run.Invariants)+len(run.Findings) == 0
}

// describeChange turns the report into the short answer, and into the engine
// word the run is stored under. stopped is the error that ended the check early.
//
// Every sentence comes from checktext.go or from report.Answer, which quotes
// nothing. See the top of checktext.go before you add a field here.
func describeChange(run report.Run, stopped error) (string, *ResultBody) {
	if stopped != nil {
		// What was found before the error still counts. What was not reached is a
		// gap, so the answer can be no, and can never be yes.
		run.Unfinished = append(run.Unfinished[:len(run.Unfinished):len(run.Unfinished)], report.Unfinished{Check: "the_whole_check"})
	}
	// It can quote the application, and this answer quotes nothing.
	run.ReplaySummary = ""
	said := run.Answer()
	native := run.Verdict()
	switch {
	case said.MayMerge == report.MayMergeNo:
		native = report.VerdictFail
	case said.MayMerge == report.MayMergeUnknown:
		// Verdict can say pass, warn or fail over a check that has no answer.
		// None of those is what happened.
		if native != report.VerdictBlocked {
			native = report.VerdictUnverified
		}
	case verdictFor(native) != VerdictPass:
		// A workflow that passed only sometimes. The run is not a pass, so it
		// does not say yes.
		said.MayMerge = report.MayMergeUnknown
		said.Says = "Could not tell if this is ready to merge"
		said.Because = "A task passed only sometimes. This is not a pass."
	}

	findings := changeFindings(run)
	answer := changeAnswer{
		MayMerge: said.MayMerge, Why: said.Because, StoppedBy: causeWithoutValues(stopped),
		NotChecked: []uncheckedPart{}, NotCheckedTotal: len(said.Gaps),
		Branch: matching(branchPattern, run.Branch), Commit: matching(commitPattern, run.Commit),
		CopyLeftRunning: run.Environment != "" && run.Cleanup == nil,
		Migration:       migrationNumbers(run.Migration), Load: loadNumbersOf(run.Load),
		NoProductionData: run.EmptySource,
	}
	for i, gap := range said.Gaps {
		if i == maxGapsReported {
			break
		}
		text, known := gapTexts[gap.Kind]
		kind := gap.Kind
		if !known {
			text, kind = unknownGap, "other"
		}
		name := checkedName(gap.Name)
		if kind == report.GapFinding {
			name = checkedRule(gap.Name)
		}
		answer.NotChecked = append(answer.NotChecked, uncheckedPart{
			Kind: strings.ReplaceAll(kind, " ", "_"), Says: text.says, Next: text.do, Name: name, Count: gap.Count,
		})
	}
	if answer.CopyLeftRunning {
		answer.URL = localURL(run.URL)
	}
	answer.Next = nextAfterCheck(answer, findings)
	if said.MayMerge == report.MayMergeUnknown {
		for _, f := range run.Findings {
			if stop := insights.InterruptionFor(f.Title); f.NotChecked && stop != "" {
				_, fix := stop.Advice()
				answer.Why = f.Title
				answer.Next = append([]string{fix}, answer.Next...)
				break
			}
		}
	}
	switch {
	case strings.HasPrefix(run.Skipped, report.NothingNeeded):
		answer.Next = []string{"Tell the person that this change needed no check and that nothing was checked. Do not report this as a pass."}
	case strings.HasPrefix(run.Skipped, report.OnlyYourChecks):
		answer.Next = []string{"Tell the person that only the project's own checks ran, and that the application was not checked. Do not report this as a pass."}
	case run.Skipped != "":
		answer.Next = []string{"Do not report this as a pass. Run 'af test' in a terminal to read why nothing was checked."}
	}

	why := answer.Why
	if answer.NoProductionData {
		why += " " + noProductionData + " So this says nothing about the rows you have there, and a migration can take longer there."
	}
	return native, &ResultBody{
		Summary: said.Says + ". " + why + " Next: " + answer.Next[0], Findings: findings, Detail: answer,
		Evidence: []Evidence{{URI: "af://test", Kind: "command",
			Note: "Run af test in a terminal for the full report. It has the text this result leaves out."}},
	}
}

// noProductionData is for a database that the migrations built and nothing filled. An
// agent that is not told says that the change passed on a copy of production.
const noProductionData = "The database held no production data, because antifailure.yaml names no production database."

// localURL is where the copy answers: a scheme, a host and a port. A path or a
// query could carry a sentence, and the copy's address has neither.
func localURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" && u.Scheme != "https" || !identifierPattern.MatchString(u.Hostname()) {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// lockModes are the table locks Postgres has, as pg_locks names them. The rehearsal
// reads them there.
var lockModes = map[string]bool{
	"AccessShareLock": true, "RowShareLock": true, "RowExclusiveLock": true, "ShareUpdateExclusiveLock": true,
	"ShareLock": true, "ShareRowExclusiveLock": true, "ExclusiveLock": true, "AccessExclusiveLock": true,
}

func migrationNumbers(m *report.Migration) *migrationTimes {
	if m == nil {
		return nil
	}
	out := &migrationTimes{Pending: m.Pending, Skipped: m.Skipped, Edited: m.Edited, TotalMS: m.TotalMS, Locks: []lockTime{}}
	for i, l := range m.Locks {
		if i == 10 {
			break
		}
		mode := l.Mode
		if !lockModes[mode] {
			mode = "unknown"
		}
		out.Locks = append(out.Locks, lockTime{Table: checkedName(l.Table), Mode: mode, HeldMS: l.HeldMS, Blocking: l.Blocking})
	}
	return out
}

func loadNumbersOf(l *report.Load) *loadNumbers {
	if l == nil || l.Sent == 0 {
		return nil
	}
	return &loadNumbers{Requests: l.Sent, PerSecond: l.Rate, P95MS: l.P95Ms, Failed: l.ErrorRate}
}

func nextAfterCheck(a changeAnswer, findings FindingPage) []string {
	var next []string
	switch a.MayMerge {
	case report.MayMergeYes:
		next = append(next, "Nothing here stops the merge.")
		if len(findings.more) > 0 || slices.ContainsFunc(findings.Items, func(f Finding) bool { return f.Older }) {
			next = append(next, "Read the findings. Those marked older were also on the target branch.")
		} else if findings.Total > 0 {
			next = append(next, "Read the warnings in findings.")
		}
	case report.MayMergeNo:
		next = append(next, "Fix each finding at level fail, then call check_change again.")
	default:
		next = append(next, "Do not report this as a pass. Read not_checked, fix what stopped those checks, then call check_change again. Run 'af test' in a terminal to read the reasons.")
	}
	if a.MayMerge == report.MayMergeNo && a.NotCheckedTotal > 0 {
		next = append(next, "Some checks have no answer. Read not_checked too.")
	}
	if a.CopyLeftRunning {
		next = append(next, "An app copy is still running. Call find_tools with "+
			"teardown_environment to remove it, or let the person run 'af down'.")
	}
	return next
}

// changeFindings is everything wrong, worst first: failed workflows, data rules
// that did not hold, then the findings the run already carries.
func changeFindings(run report.Run) FindingPage {
	var in []report.Finding
	for _, w := range run.Workflows {
		level, says := report.LevelFail, "This task failed."
		switch w.Verdict {
		case report.VerdictFail:
		case report.VerdictFlaky:
			level, says = report.LevelWarn, "This task passed only sometimes."
		default:
			continue
		}
		in = append(in, report.Finding{
			Rule: "workflow", Level: level, Title: says, Where: checkedName(w.Name), Count: 1,
			Detail: fmt.Sprintf("It got through %d %s.", len(w.Steps), plural(len(w.Steps), "step", "steps")),
			Fix:    "Run 'af test --only' with this name in a terminal to see each step and the recording.",
		})
	}
	for _, i := range run.Invariants {
		if !i.Violated() {
			continue
		}
		// One that was seen broken while the workflows ran is as broken as one that
		// was broken after them, so the title does not say when.
		n := report.RowCount(i.Rows, i.WithheldRows)
		count := fmt.Sprintf("%d %s", n, plural(n, "row", "rows"))
		if i.More {
			count = "more than " + count
		}
		in = append(in, report.Finding{
			Rule: "invariant", Level: report.LevelFail, Count: n, Where: checkedName(i.Name),
			Title:  "This data rule did not hold in this run.",
			Detail: count + " returned, and the rule allows none.",
			Fix:    "Read the statement in antifailure.yaml. Run 'af test' in a terminal to see the rows.",
		})
	}
	for _, f := range run.Findings {
		text := checkFindingText(f)
		in = append(in, report.Finding{
			Rule: checkedRule(f.Rule), Level: checkedLevel(f.Level), Count: f.Count, NotChecked: f.NotChecked, Older: f.Older,
			Title: text.says, Fix: text.do, Where: placeOf(f.Rule, f.Where), Detail: faultDetail(f, exitOf(f, run.Checks)),
		})
	}
	return boundFindings(in)
}

// exitOf is the status of the first command that failed, for the finding that is
// about it.
func exitOf(f report.Finding, checks []report.Check) string {
	if f.Rule != ruleCheckFailed {
		return ""
	}
	for _, c := range checks {
		if c.Verdict == report.VerdictFail {
			return fmt.Sprintf("The command %q exited with status %d.", checkedName(c.Name), c.ExitCode)
		}
	}
	return ""
}

package cli

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/workload"
)

// af workload is what a hosted control plane asks this engine to do.
//
// It replaces a case statement in a workflow file, and the three things it
// adds are the three things that case statement could not do. It refuses a
// knob the command it runs has no flag for, instead of dropping it silently.
// It writes a structured result, instead of leaving an exit code as the only
// thing anybody learns. And every result carries the plain af command that
// reproduces it, which is what makes a hosted number checkable on a laptop.
//
// It is not a fifth way to run anything. Each kind executes through the same
// orchestrator call af load run, af load scenario, af test and af explore
// already make, so a contract those commands hold is held here by
// construction rather than by a second implementation agreeing with the first.

func newWorkloadCommand(e *Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "workload",
		Short: "Used by the hosted control plane. You do not run this yourself",
		// Hidden, and the reason is a naming decision rather than a technical
		// one. The commands a person runs are af load, af test and af explore,
		// and the product surface is called Load everywhere else: the console,
		// the site and the manifest. A top level command introducing a fifth
		// noun into af --help would be one more word to learn for a thing
		// nobody types, and this repository has already deleted five product
		// names for that reason.
		//
		// This is plumbing. Its own design says so: every result it writes
		// carries the plain af load run or af test that reproduces the run,
		// never af workload run. concepts/workloads documents it for whoever
		// is wiring a control plane to it.
		Hidden: true,
		Long: strings.TrimSpace(`
The control plane calls this when someone starts a run in the console. It runs
the same thing as 'af load run', 'af load scenario', 'af test' or 'af explore'.
It records the result with the command that repeats it.

A workload picks from what antifailure.yaml already declares. It cannot send
traffic to a route you did not list as safe.`),
	}
	cmd.AddCommand(newWorkloadRunCommand(e))
	cmd.AddCommand(newWorkloadTeardownCommand(e))
	cmd.AddCommand(newWorkloadPromoteCommand(e))
	cmd.AddCommand(newWorkloadCompareCommand(e))
	return cmd
}

func newWorkloadRunCommand(e *Env) *cobra.Command {
	var (
		kind, selection, duration, scale, seed, concurrency string
		runID, branch, result                               string
		timeout                                             time.Duration
		teardown                                            bool
	)
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run one workload and write the result",
		Long: strings.TrimSpace(`
Reads a workload definition, runs it and writes a result document. The result
includes the command to repeat the run yourself.

A setting that kind of workload does not support is refused before anything is
sent. For example, observed_load does not accept a concurrency.

The run uses the environment of this branch when there is one, and leaves it up.
When there is none, it starts one and removes it at the end.`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// Before anything is looked for, started or claimed. A fork that may not
			// start an environment may not send its work to one that is up either.
			if fork := forkGate(e); fork.Refused {
				return refuseFork(fork)
			}
			plan, parseErr := workload.Parse(workload.Request{
				RunID: runID, Kind: kind, Select: selection,
				Duration: duration, Scale: scale, Seed: seed, Concurrency: concurrency,
			})
			// A parse failure with no plan cannot produce a result document at
			// all, because there is nothing to say what was asked for.
			if plan == nil {
				return parseErr
			}

			o, m, err := orchestratorWithManifest(e, branch)
			if err != nil {
				return err
			}
			// The repository root and the manifest digest come from the same
			// lookup the orchestrator did, rather than from the working
			// directory, so evidence paths are relative to the tree the run
			// actually read and not to wherever the command was typed.
			manifestPath, err := manifest.Find(e.WorkDir)
			if err != nil {
				return err
			}
			root := repoRoot(manifestPath)

			// The control plane comes before the work, because the run it
			// hands back is the row everything after this reports against, and
			// because a run claimed after the work has started is a run that
			// spent the whole of that work looking abandoned.
			reporter, reporterErr := newHostedReporter(e, hostedStateDir(root), o.EnvID(), runID, root)
			if reporterErr != nil {
				// Survived rather than fatal: the work is the thing and the
				// reporting is a view of it. Named, because a control plane
				// that is configured and unusable is worth seeing.
				e.Out.Status(e.Out.S(StyleDim, SymbolSkip), "control plane",
					"this run is not being reported: "+reporterErr.Error())
			}
			defer reporter.Close()
			reporter.Claim(cmd.Context(), runID, plan.Kind)
			if reporter.Reporting() {
				// The plan carries it, so the result document echoes the same
				// identifier the events do and an artifact can be matched to
				// the row without a second lookup.
				plan.RunID = reporter.RunID()
			}

			e.Out.Section("Running the " + string(plan.Kind) + " workload")
			// Start returns the context the work runs on, which the reporter
			// cancels when a cancel command arrives or when this engine loses
			// its lease. Nothing else can carry either fact to work that is
			// already going.
			work := reporter.Start(cmd.Context(), plan.Kind)
			// Asked of the running binary, for the same reason af version
			// asks. This read a package variable that no build ever stamped,
			// so every result document an enterprise run wrote recorded the
			// community edition, and the document is the artifact an auditor
			// keeps after the run is gone.
			declared, _ := declaredEdition(cmd.Context())
			options := workload.Options{
				Plan: plan, Runner: o, Clock: e.Clock,
				Engine:         workload.Engine{Version: Version, Commit: Commit, Edition: declared.Name},
				Branch:         o.Branch(),
				Root:           root,
				ManifestDigest: manifestDigest(manifestPath),
				Timeout:        timeout,
				BringUp:        bringUpIfNone(e, o, plan.Kind == workload.SQLWorkload),
				Teardown:       teardown,
			}
			if kind == "agents" {
				hostedTasks(&options, e, liveTarget{Orchestrator: o, getenv: e.Getenv, workingTree: branch == ""}, m, branch)
			}
			res, err := workload.Execute(work, options)
			clean := reasonCleaner(e)
			if err != nil {
				err = cleanError(err, clean)
				// A run with no document to write still has to say what
				// happened to it. Returning here without a word would leave
				// the claimed run to abandon at its deadline, which says
				// nobody reported when somebody did.
				reporter.Failed(cmd.Context(), err.Error())
				return err
			}
			noteHostedStop(res, reporter.StoppedBy())
			cleanWorkloadResult(res, clean)

			// The report goes out before the document is written and before the
			// exit code is decided, so that a failure to write a file, or a
			// non-zero exit, cannot be the reason a run reads as abandoned.
			reporter.Finish(cmd.Context(), res)
			if res.Check != nil {
				c := res.Check
				if res.State != workload.StateSucceeded {
					c.History.Complete = false
				}
				o.ReportTaskPlan(cmd.Context(), env.TaskPlan{
					ID: c.AgentRunID, Scope: taskScopeLabel(c.Scope, plan.Select), Verdict: res.Verdict, Summary: c.Detail, Started: res.StartedAt, History: c.History,
					Repeat: repeatTasks(c.Scope, plan.Select),
				})
			}

			if writeErr := writeWorkloadResult(e, res, result); writeErr != nil {
				return writeErr
			}
			return workloadExit(res)
		},
	}
	// The list comes from the package rather than from a string here, because
	// a help text naming three of four kinds is drift nothing catches.
	cmd.Flags().StringVar(&kind, "kind", "",
		"Which kind of workload: "+workload.KindNames())
	cmd.Flags().StringVar(&selection, "select", "",
		"Names from antifailure.yaml to run, separated by commas")
	cmd.Flags().StringVar(&duration, "duration", "",
		"How long to send traffic, such as 60s. observed_load only")
	cmd.Flags().StringVar(&scale, "scale", "",
		"Multiplier on production's request rate. observed_load only")
	cmd.Flags().StringVar(&seed, "seed", "",
		"Use the same value to repeat a run. A number for load, any text for exploration")
	cmd.Flags().StringVar(&concurrency, "concurrency", "",
		"The most requests to have running at once. http_scenario only")
	cmd.Flags().StringVar(&runID, "run-id", "",
		"Report to this hosted run. Without it, the next waiting run is used")
	cmd.Flags().StringVar(&branch, "branch", "",
		"Git branch whose app copy to use (default: the current branch)")
	cmd.Flags().StringVar(&result, "result", "",
		"Also write the result to this file")
	cmd.Flags().DurationVar(&timeout, "timeout", 0,
		"Stop after this long and report a timeout")
	cmd.Flags().BoolVar(&teardown, "teardown", false,
		"Delete the app copy at the end, whatever the result")
	return cmd
}

// workloadOutcome names why a run is not a clean pass, or reports that it is.
//
// One function rather than two, because the terminal has to print the same
// answer the process exits with. Deciding it twice is how a run says pass on
// screen and exits 7, and the person reading has no way to tell which is
// wrong.
//
// The table, and the one row that differs from af test on purpose:
//
//	pass, flaky            0
//	fail                   8, the same as a failing workflow
//	blocked, unverified    7, verification failure
//	cancelled, timed out   9
//	resources still up     10, whatever the verdict was
//	a refused knob         2, usage
//
// af test exits 0 on unverified and does not count blocked against a run, and
// that single fact is how an entire nightly corpus in this repository went
// green having never once reached an agent. A hosted workload is a job whose
// exit code somebody gates on, so a run that measured nothing must not be
// indistinguishable from a run that found nothing. The result document says
// which it was; the code says only that it was not a clean pass.
func workloadOutcome(res *workload.Result) (aferrors.Code, string, bool) {
	// Standing resources outrank the verdict. A run that passed and left
	// containers behind costs money for as long as nobody looks, and reporting
	// it as clean is how nobody looks.
	if res.Teardown != nil && len(res.Teardown.Pending) > 0 {
		return aferrors.AFRUN030, fmt.Sprint(len(res.Teardown.Pending)), false
	}
	switch res.State {
	case workload.StateCancelled, workload.StateTimedOut:
		return aferrors.AFWLD014, orDefaultDetail(res), false
	case workload.StateFailed:
		if res.FailureCode == string(aferrors.AFWLD002) {
			return aferrors.AFWLD002, refusedKnobs(res.Refusals), false
		}
		return aferrors.AFWLD013, orDefaultDetail(res), false
	}
	switch res.Verdict {
	case workload.VerdictFail:
		return aferrors.AFWLD012, orDefaultDetail(res), false
	case workload.VerdictBlocked, workload.VerdictUnverified:
		return aferrors.AFWLD013, orDefaultDetail(res), false
	}
	return "", "", true
}

// codedOutcome builds the error a failing outcome carries.
func codedOutcome(res *workload.Result) error {
	code, detail, clean := workloadOutcome(res)
	if clean {
		return nil
	}
	switch code {
	case aferrors.AFRUN030:
		return aferrors.Coded(code, "count", detail)
	case aferrors.AFWLD002:
		return aferrors.Coded(code, "kind", string(res.Kind), "knobs", detail)
	default:
		return aferrors.Coded(code, "detail", detail)
	}
}

// workloadExit turns a result into the process's answer.
//
// Silent, because the render above has already said what happened and, in JSON
// mode, has already written the document a script is parsing. A second one
// after it would be a second document in the same stream.
func workloadExit(res *workload.Result) error {
	err := codedOutcome(res)
	if err == nil {
		return nil
	}
	return silent(err)
}

func orDefaultDetail(res *workload.Result) string {
	if strings.TrimSpace(res.Detail) != "" {
		return res.Detail
	}
	return "the run's result is " + res.Verdict
}

func refusedKnobs(rs []workload.Refusal) string {
	names := make([]string, 0, len(rs))
	for _, r := range rs {
		names = append(names, r.Knob)
	}
	return strings.Join(names, ", ")
}

func writeWorkloadFile(path string, result any) error {
	if path == "" {
		return nil
	}
	body, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(path, append(body, '\n'), 0o644); err != nil {
		detail := err.Error()
		var failure *os.PathError
		if aferrors.As(err, &failure) {
			detail = failure.Err.Error()
		}
		return aferrors.Wrap(aferrors.ReportedCause(err, detail), aferrors.AFWLD015, "path", path, "detail", detail)
	}
	return nil
}

// writeWorkloadResult prints the result and writes it where a workflow can
// upload it.
//
// The document goes to the file whichever format the terminal is in, because a
// job that renders a human summary still has to hand the control plane
// something to store, and asking somebody to remember two flags to get both is
// how one of them is forgotten.
func writeWorkloadResult(e *Env, res *workload.Result, path string) error {
	if err := writeWorkloadFile(path, res); err != nil {
		return err
	}
	if e.Out.Format == FormatJSON {
		return e.Out.JSON(res)
	}
	renderWorkload(e, res)
	return nil
}

func renderWorkload(e *Env, res *workload.Result) {
	e.Out.Status(symbolForVerdict(res.Verdict), string(res.Kind)+" "+res.Verdict, res.Detail)
	for _, r := range res.Refusals {
		e.Out.Status(e.Out.S(StyleBad, SymbolFail), r.Knob, r.Reason)
	}

	m := res.Measured
	switch {
	case m.Requests != nil:
		e.Out.Printf("  %d requests, %s error rate, p95 %s\n",
			*m.Requests, percentOf(m.ErrorRate), millisOf(m.P95Ms))
	case m.Workflows != nil && *m.Workflows > 0:
		e.Out.Printf("  Workflows: %d passed, %d failed, %d flaky, %d blocked, %d unverified\n",
			deref(m.WorkflowsPassed), deref(m.WorkflowsFailed), deref(m.WorkflowsFlaky),
			deref(m.WorkflowsBlocked), deref(m.WorkflowsUnverified))
	case m.Goals != nil:
		e.Out.Printf("  %d of %d goals reached, %d findings\n",
			deref(m.GoalsReached), deref(m.Goals), deref(m.Findings))
	}
	var passed, failed, other int
	for _, result := range res.Thresholds {
		if result.Measure != "check" {
			continue
		}
		switch result.Value {
		case "pass":
			passed++
		case "fail":
			failed++
		default:
			other++
		}
	}
	if passed+failed+other > 0 {
		e.Out.Printf("  Command checks: %d passed, %d failed, %d unresolved\n", passed, failed, other)
	}
	if len(m.RefusedRoutes) > 0 {
		e.Out.Printf("  refused as unsafe: %s\n", strings.Join(m.RefusedRoutes, ", "))
	}
	if res.Teardown != nil {
		e.Out.Printf("  cleaned up: %d removed, %d left\n",
			res.Teardown.Removed, len(res.Teardown.Pending))
	}

	// The code the process is about to exit with, in the words of the catalog.
	// Without it a person reading the terminal sees a verdict and a number and
	// has to work out which of the two meanings of "not a pass" they have.
	if err := codedOutcome(res); err != nil {
		e.Out.Error(err)
	}

	// Last, and on its own line, because it is the line somebody copies.
	//
	// Not printed for a refused request, and that is the point of the whole
	// package rather than a detail of its rendering: nothing ran, so there is
	// no run to reproduce, and offering a command under the words "reproduce
	// this run" would be offering a different run than the one that was asked
	// for, with the refused knob quietly gone.
	if len(res.Refusals) > 0 {
		return
	}
	e.Out.Println("")
	e.Out.Println("Reproduce this run:")
	e.Out.Printf("  %s\n", res.Reproduce.Command)
}

func symbolForVerdict(v string) string {
	switch v {
	case workload.VerdictPass:
		return SymbolOK
	case workload.VerdictFail:
		return SymbolFail
	}
	return SymbolSkip
}

func deref(v *int) int {
	if v == nil {
		return 0
	}
	return *v
}

func percentOf(v *float64) string {
	if v == nil {
		return "unmeasured"
	}
	return fmt.Sprintf("%.2f percent", *v*100)
}

func millisOf(v *float64) string {
	if v == nil {
		return "unmeasured"
	}
	return fmt.Sprintf("%.0fms", *v)
}

// manifestDigest fingerprints the manifest the run read.
//
// Two runs of the same command line against different manifests are two
// different runs, and the reproducible command cannot say so on its own: the
// safe route list, the thresholds and the declared workflows all live in the
// file rather than on the command line.
func manifestDigest(path string) string {
	body, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(body)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// ---------------------------------------------------------------------------
// af workload teardown
// ---------------------------------------------------------------------------

func newWorkloadTeardownCommand(e *Env) *cobra.Command {
	var branch, result string
	cmd := &cobra.Command{
		Use:   "teardown",
		Short: "Delete the app copy and report what was removed",
		Long: strings.TrimSpace(`
Does the same as 'af down' and writes the result in a form a program can read.
It says how many things were removed and lists anything left, with the reason.
Exits 10 when something is left.`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o, err := orchestrator(e, branch, false)
			if err != nil {
				return err
			}
			e.Out.Section("Removing the environment")
			td, downErr := o.Down(cmd.Context())
			downErr = cleanError(downErr, reasonCleaner(e))
			ack := workload.TearDownResultOf(td, downErr)
			cleanTeardown(ack, reasonCleaner(e))

			if err := writeWorkloadFile(result, ack); err != nil {
				return err
			}
			if e.Out.Format == FormatJSON {
				if jsonErr := e.Out.JSON(ack); jsonErr != nil {
					return jsonErr
				}
			} else {
				e.Out.Printf("  %d removed, %d pending\n", ack.Removed, len(ack.Pending))
				for _, p := range ack.Pending {
					e.Out.Status(e.Out.S(StyleDim, SymbolSkip), p.Kind+" "+p.ID, p.Reason)
				}
			}
			if downErr != nil {
				return downErr
			}
			if len(ack.Pending) > 0 {
				return silent(aferrors.Coded(aferrors.AFRUN030, "count", fmt.Sprint(len(ack.Pending))))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose app copy to delete (default: the current branch)")
	cmd.Flags().StringVar(&result, "result", "", "Also write the result to this file")
	return cmd
}

// ---------------------------------------------------------------------------
// af workload promote
// ---------------------------------------------------------------------------

func newWorkloadPromoteCommand(e *Env) *cobra.Command {
	var name, persona, seed, against string
	cmd := &cobra.Command{
		Use:   "promote [report.json]",
		Short: "Turn an exploration into a task you can run again",
		Long: strings.TrimSpace(`
Reads a report from 'af explore -o json' and turns one exploration into a task
(workflows in antifailure.yaml). An exploration that did not reach its goal is
refused.

The task checks for the goal and does not repeat the exact steps, so it can take a
different path. The output lists what could not be carried over.
`),
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			report, err := readExplorationReport(e, args)
			if err != nil {
				return err
			}
			chosen, err := pickExploration(report, name)
			if err != nil {
				return err
			}
			if against != "" {
				return reportDrift(e, against, *chosen)
			}
			promotion, err := workload.Promote(*chosen, persona, seed)
			if err != nil {
				return err
			}
			if e.Out.Format == FormatJSON {
				return e.Out.JSON(promotion)
			}
			renderPromotion(e, promotion)
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "only", "",
		"Which exploration to use, when the report has more than one")
	cmd.Flags().StringVar(&persona, "persona", "",
		"Test user the task runs as")
	cmd.Flags().StringVar(&seed, "seed", "",
		"Seed for the command that repeats it (default: the exploration's own)")
	cmd.Flags().StringVar(&against, "against", "",
		"An earlier output of this command. Reports whether the path has changed since, and writes no new task")
	return cmd
}

func readExplorationReport(e *Env, args []string) (*explore.Report, error) {
	var body []byte
	var err error
	if len(args) == 1 && args[0] != "-" {
		body, err = os.ReadFile(args[0])
	} else {
		body, err = io.ReadAll(e.Stdin)
	}
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFWLD010,
			"exploration", "(none)", "detail", "the report could not be read: "+err.Error())
	}
	// The report may be an af explore JSON document, which wraps the
	// explorations beside a headline and findings, or the report itself. Both
	// are accepted because both are things a person has in a file, and
	// refusing one of them would send somebody to reshape a document by hand.
	var wrapper struct {
		Explorations []explore.Exploration `json:"explorations"`
	}
	if err := json.Unmarshal(body, &wrapper); err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFWLD010,
			"exploration", "(none)", "detail", "the report is not valid JSON: "+err.Error())
	}
	if len(wrapper.Explorations) == 0 {
		return nil, aferrors.Coded(aferrors.AFWLD010, "exploration", "(none)",
			"detail", "the report holds no explorations")
	}
	return &explore.Report{Explorations: wrapper.Explorations}, nil
}

func pickExploration(report *explore.Report, name string) (*explore.Exploration, error) {
	if name == "" {
		if len(report.Explorations) != 1 {
			names := make([]string, 0, len(report.Explorations))
			for _, x := range report.Explorations {
				names = append(names, x.Name)
			}
			return nil, aferrors.Coded(aferrors.AFWLD010, "exploration", "(ambiguous)",
				"detail", "the report holds "+fmt.Sprint(len(report.Explorations))+
					" explorations; name one with --only: "+strings.Join(names, ", "))
		}
		return &report.Explorations[0], nil
	}
	for i := range report.Explorations {
		if report.Explorations[i].Name == name {
			return &report.Explorations[i], nil
		}
	}
	return nil, aferrors.Coded(aferrors.AFWLD010, "exploration", name,
		"detail", "the report holds no exploration by that name")
}

func reportDrift(e *Env, path string, now explore.Exploration) error {
	body, err := os.ReadFile(path)
	if err != nil {
		return aferrors.Wrap(err, aferrors.AFWLD010, "exploration", now.Name,
			"detail", "the previous promotion could not be read: "+err.Error())
	}
	var previous workload.Promotion
	if err := json.Unmarshal(body, &previous); err != nil {
		return aferrors.Wrap(err, aferrors.AFWLD010, "exploration", now.Name,
			"detail", "the previous promotion is not valid JSON: "+err.Error())
	}
	drift := workload.CompareJourney(previous, now)
	if e.Out.Format == FormatJSON {
		return e.Out.JSON(drift)
	}
	symbol := SymbolOK
	if drift.Moved || !drift.StillReaches || !drift.SameSeed {
		symbol = SymbolSkip
	}
	e.Out.Status(symbol, drift.Exploration, drift.Detail)
	e.Out.Printf("  was %d steps, now %d\n", drift.WasSteps, drift.NowSteps)
	return nil
}

func renderPromotion(e *Env, p *workload.Promotion) {
	e.Out.Section("Promoting " + p.Source.Exploration)
	e.Out.Println("")
	e.Out.Raw(p.Body.ManifestBlock)
	e.Out.Println("")
	e.Out.Println("What this promotion does not carry over:")
	for _, d := range p.Dropped {
		e.Out.Printf("  %s\n", e.Out.Wrap(d, 2))
	}
	if len(p.Notes) > 0 {
		e.Out.Println("")
		e.Out.Println("What the exploration saw and the task will not:")
		for _, n := range p.Notes {
			e.Out.Printf("  %s\n", e.Out.Wrap(n, 2))
		}
	}
	e.Out.Println("")
	e.Out.Printf("Journey digest %s over %d steps.\n", p.Source.JourneyDigest[:12], p.Source.JourneySteps)
	e.Out.Println("Walk it again and compare with: af workload promote --against <this document>")
}

// ---------------------------------------------------------------------------
// af workload compare
// ---------------------------------------------------------------------------

func newWorkloadCompareCommand(e *Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "compare <baseline.json> <candidate.json>",
		Short: "Compare two workload results of the same kind",
		Long: strings.TrimSpace(`
Reads two result files and shows what changed: the totals, each route, and each
limit whose result changed.

The two runs used different app copies, so some differences may not come from
your change. For a stricter comparison, use 'af oracle'. It runs both versions
on the same data.
`),
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			baseline, err := readWorkloadResult(args[0])
			if err != nil {
				return err
			}
			candidate, err := readWorkloadResult(args[1])
			if err != nil {
				return err
			}
			comparison, err := workload.Compare(baseline, candidate)
			if err != nil {
				return err
			}
			if e.Out.Format == FormatJSON {
				return e.Out.JSON(comparison)
			}
			renderComparison(e, comparison)
			return nil
		},
	}
	return cmd
}

func readWorkloadResult(path string) (*workload.Result, error) {
	body, err := os.ReadFile(path)
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFWLD011,
			"detail", path+" could not be read: "+err.Error())
	}
	var res workload.Result
	if err := json.Unmarshal(body, &res); err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFWLD011,
			"detail", path+" is not a workload result: "+err.Error())
	}
	if res.Schema != workload.ResultSchema {
		return nil, aferrors.Coded(aferrors.AFWLD011,
			"detail", path+" carries schema "+quoteOrNone(res.Schema)+
				" rather than "+workload.ResultSchema)
	}
	return &res, nil
}

func quoteOrNone(s string) string {
	if s == "" {
		return "no schema"
	}
	return `"` + s + `"`
}

func renderComparison(e *Env, c *workload.Comparison) {
	e.Out.Section("Comparing " + string(c.Kind))
	e.Out.Printf("  baseline %s on %s\n", c.Baseline.Verdict, orUnknown(c.Baseline.Branch))
	e.Out.Printf("  candidate %s on %s\n", c.Candidate.Verdict, orUnknown(c.Candidate.Branch))

	rows := [][]string{}
	for _, m := range c.Measures {
		rows = append(rows, []string{m.Measure, numberOf(m.Baseline), numberOf(m.Candidate), m.Direction})
	}
	if len(rows) > 0 {
		e.Out.Table([]Column{{Title: "measure"}, {Title: "baseline"},
			{Title: "candidate"}, {Title: "moved"}}, rows)
	}
	// The per route table. It was computed and never printed: routeDifferences
	// fills Comparison.Routes on every call, the JSON form carried it, and the
	// text form a person actually reads dropped it. So a route that doubled in
	// p95, and a route that vanished between the two runs, were both invisible
	// to anybody who did not pipe the output through a JSON parser, and the
	// run wide p95 that WAS printed is exactly the average a single slow route
	// hides inside.
	routes := [][]string{}
	for _, r := range c.Routes {
		routes = append(routes, []string{r.Route, numberOf(r.P95Baseline),
			numberOf(r.P95Candidate), ratioOf(r.P95Ratio), r.Direction})
	}
	if len(routes) > 0 {
		e.Out.Println("")
		e.Out.Table([]Column{{Title: "route"}, {Title: "baseline p95"},
			{Title: "candidate p95"}, {Title: "change"}, {Title: "moved"}}, routes)
	}
	if c.Regressed > 0 {
		e.Out.Printf("\n  %d thresholds that passed on the baseline no longer do.\n", c.Regressed)
	}
	e.Out.Println("")
	e.Out.Println("What this comparison cannot see:")
	for _, n := range c.Notes {
		e.Out.Printf("  %s\n", e.Out.Wrap(n, 2))
	}
}

func orUnknown(s string) string {
	if s == "" {
		return "an unnamed branch"
	}
	return s
}

func numberOf(v *float64) string {
	if v == nil {
		return "none"
	}
	return fmt.Sprintf("%.3g", *v)
}

func repeatTasks(scope string, names []string) string {
	choice := "This change"
	switch {
	case len(names) > 0:
		choice = "Named tasks or checks and enter " + strings.Join(names, ", ")
	case scope == "app":
		choice = "Whole app"
	case strings.HasPrefix(scope, "feature:"):
		choice = "One feature and enter " + strings.TrimPrefix(scope, "feature:")
	}
	if len(choice) > 1024 {
		choice = "the same selection as the original run (too long to list here)"
	}
	return "In Runs, start Tasks on the same app copy. Choose " + choice + "."
}

// Alerts match the workflow name. A narrower pass cannot clear a broader
// failure, and two different lists of named checks are different scopes.
func taskScopeLabel(scope string, names []string) string {
	if len(names) > 0 {
		names = slices.Clone(names)
		slices.Sort(names)
		names = slices.Compact(names)
		scope += ": " + strings.Join(names, ", ")
	}
	if len(scope) > 400 {
		return fmt.Sprintf("selection %x", sha256.Sum256([]byte(scope)))
	}
	return scope
}

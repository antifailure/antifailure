package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/antifailure/antifailure/engine/internal/canaryleak"
	"github.com/antifailure/antifailure/engine/internal/dbsecurity"
	"github.com/antifailure/antifailure/engine/internal/egress"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/load"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/security"
	"github.com/antifailure/antifailure/engine/internal/security/authz"
	"github.com/antifailure/antifailure/engine/internal/security/injection"
	"github.com/antifailure/antifailure/engine/internal/security/sideeffect"
	"github.com/antifailure/antifailure/engine/internal/security/ssrf"
	"github.com/antifailure/antifailure/engine/internal/supply"
	"github.com/antifailure/antifailure/engine/internal/verify"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// af ci is the whole check in one command, because that is how it is used.
//
// A workflow file that calls five commands and threads their output together
// is a workflow file every user copies, edits slightly, and gets subtly wrong.
// One command that brings the environment up, runs the agents, writes the
// comment, and tears down whatever happens is a workflow file nobody has to
// understand.
//
// Teardown is not a later step, because a step that runs after a failing step
// does not run, and an environment that outlives its pull request is the leak
// this product exists to prevent. It is called explicitly before the report is
// written, with a deferred call behind it as the safety net for a panic or an
// interrupt. Deferred alone was the old shape, and it put the teardown after
// the report, which is why a run that could not remove its database reported
// pass.

func newCICommand(e *Env) *cobra.Command {
	var branch, output, jsonOutput, docsBase, runner, baseline, saveBaseline string
	var skipTeardown, withLoad, withLoadDuringAgents, noCache bool
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "ci",
		Short: "Bring an environment up, run everything, write a report, tear it down",
		Long: strings.TrimSpace(`
The whole check in one command, for a pull request.

The agents drive the workflows, the invariants are asked of the data, the
migrations are rehearsed against a throwaway branch of the golden, and what the
environment reached for is summarised. Every finding is ranked by the manifest's
policy block, which decides what fails the check and what is only reported.

Load runs when the manifest enables it. A missing traffic source produces a
read-only smoke from the literal safe routes, not a production benchmark.

With load.during_agents or --load-during-agents, the load phase runs at the same
time as the agents, so latency is measured under agent traffic and the agents
run under load. The database insights then include the queries the load run
made.

A change to code is compared with the commit it is based on, in a second
environment driven the same way. With eight processors free the two run side by
side, and with sixteen the interface is inspected beside them in a third. The
others are gone before load is measured. With fewer free they run one after
another.

Every phase is timed. The run ends with a table of where the time went, the JSON
report carries the same list under phases, and each phase is on the event stream
as phase.started and phase.finished.

Teardown happens whatever the outcome, including a failure and including an
interrupt, because an environment that outlives its pull request is the leak
this product exists to prevent. It happens before the report is written, so a
teardown that left something behind is in the report rather than after it.

A real finding exits non zero, and so does a run that verified nothing, with a
code of its own. One blocked workflow beside one that passed says what was
missing and exits zero, so a gap in the environment does not read as a broken
change.`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			ctx := cmd.Context()
			if timeout > 0 {
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, timeout)
				defer cancel()
			}

			// Before the orchestrator, which is before anything at all.
			// A pull request from a fork the policy does not allow gets a
			// report saying nothing ran and no environment, and the order
			// is the security property: an orchestrator resolves providers
			// and names an environment, so refusing after building one is
			// refusing after doing part of what was refused.
			//
			// The one thing a refused run still does is look for leaked keys. It
			// reads the files git tracks, inside the repository, as bytes: it runs
			// none of them, asks no provider, needs no secret and takes no setting
			// from them, so nothing that was refused has happened.
			if fork := forkGate(e); fork.Refused {
				announceComment(e)
				return refusedRun(ctx, e, forkRun(e, branch, docsBase, fork), branch, output, jsonOutput)
			}
			if why := nothingToCheck(ctx, e); why != "" {
				announceComment(e)
				run := report.Run{Branch: branchName(e, branch), Commit: commitSHA(e), DocsBase: docsBase, NothingToCheck: why}
				return nothingCheckedRun(ctx, e, run, branch, output, jsonOutput)
			}

			o, m, err := orchestratorWithManifest(e, branch)
			var drafted *draft
			if isNoManifest(err) {
				// No manifest is not the end of the check. The repository
				// has the workflow file, which is the one thing that could
				// not be drafted for it, and everything else can be. A
				// draft that cannot be made is a skipped run, which exits as
				// not judged and never as a pass: nothing was learned about
				// the change.
				drafted, err = draftManifest(ctx, e, gitRoot(e.WorkDir))
				if err != nil {
					announceComment(e)
					return refusedRun(ctx, e, undraftableRun(e, branch, docsBase, err), branch, output, jsonOutput)
				}
				o, m, err = orchestratorWithManifest2(e, lifecycleOptions{
					branch: branch, manifest: drafted.Manifest, root: drafted.Root,
				})
			}
			if err != nil {
				announceComment(e)
				return unusableManifest(ctx, e, err, branch, docsBase, output, jsonOutput)
			}
			// A crashed af ci is where the money leaks. The teardown below runs
			// on a return, a panic and an interrupt, but not on a SIGKILL, an
			// OOM kill or the runner being torn out from under the process, and
			// on those paths the environment is left up carrying the manifest's
			// day-long default lifetime. Bounding it to this run's budget means
			// the reaper collects it within the hour instead. The normal path
			// still tears it down at once; this only changes when the BACKSTOP
			// fires. Set before Up, because Up is what stamps the lifetime.
			o.MarkEphemeral(ciRunTTL(timeout, m))
			if noCache {
				o.MarkNoCache()
			}
			o.MarkFreshDatabase()
			o.ReadChange(ctx)
			// github.comment, which nothing read until now. Resolved once
			// here rather than at each of the three places a report is
			// written, so the two exits from this command cannot disagree
			// about whether there is a comment.
			announceComment(e)
			gate := report.Configure(m.Policy)
			run := report.Run{
				Environment: o.EnvID(), Branch: branchName(e, branch),
				Commit: commitSHA(e), DocsBase: docsBase,
				// Read from the manifest here, before anything can fail, so
				// that a run which dies before the workflows still knows how
				// many it was supposed to run. Reading it later would put it
				// behind exactly the failures it exists to describe.
				Declared: declaredWorkflows(m),
				Drafted:  drafted != nil,

				AccessNotTested: accessNotTested(m),
			}
			if drafted != nil {
				e.Out.Section("No antifailure.yaml here, so one was drafted")
				for _, n := range drafted.notes() {
					e.Out.Printf("  %s\n", n)
				}
				run.Notes = append(run.Notes, drafted.notes()...)
			}
			started := e.Clock.Now()
			// rec times each phase of af ci in the order they run. The phases
			// of the commands it calls keep their own events and join this
			// timeline under an "up/" or "agents/" prefix.
			rec := phasetime.New(e.Clock, nil)
			run.Exploration = declaredExploration(m)
			var migration []report.Finding
			// The fault injection findings. The faults run last of all, after
			// everything else has measured an environment nothing broke on
			// purpose, and are appended in finish in one line like the rest.
			var chaosResults []report.Finding
			// What the inspection of the interface found, with its levels.
			var uiResults []report.Finding
			var egressResults []report.Finding
			// The security families' findings, run against the twin while it is
			// up and appended in finish in one line, exactly as migration is.
			var securityResults []report.Finding
			// The static code reviewer's findings. It reads the diff and not the
			// twin, so it is computed below before the environment is brought up
			// and appended in finish in one line, beside the security results.
			var reviewResults []report.Finding
			// The families register HERE, in the cli layer, rather than in
			// security.Default. Default cannot import a family package: a family
			// imports the security spine for the Family contract, so a spine that
			// imported the families back would be an import cycle the compiler
			// refuses. The cli layer already sits above both, so this is where
			// the wiring belongs, one Register line per family as each lands.
			reg := security.Default()
			// The security families register here, in the cli assembly layer
			// rather than in security.Default, because a family package imports
			// the security package and security.Default importing the families
			// back would be a cycle. securityFindings takes the registry as a
			// parameter for exactly this reason, so registration lives with the
			// command that runs them, one Register line per family as each lands.
			//
			// db_security registers so its Keys reach the catalogue the manifest
			// validator and the documentation read; its findings ride the
			// migration path and its Probe is a no-op, but the registry is where
			// its policy keys live.
			reg.Register(authz.New())
			reg.Register(injection.New())
			reg.Register(ssrf.New())
			reg.Register(sideeffect.New())
			reg.Register(dbsecurity.New())
			reg.Register(canaryleak.New())
			// supply_chain reads the dependency diff the collector attaches
			// per run; like the others it registers here, not in
			// security.Default, to avoid the import cycle.
			reg.Register(supply.New())

			// Leaked keys are looked for first, in the files alone, so a run whose
			// environment never starts still reports them. Only here: the family is
			// not in the registry above, which would report each key twice.
			var keyResults []report.Finding
			_ = rec.Run("leaked-keys", func() error {
				keyResults = leakedKeyFindings(ctx, e, gate, &run, branch)
				return nil
			})

			// The static code reviewer runs here, before the environment is
			// brought up, because it reads the diff and not the twin: an
			// off-by-one, a nil dereference or a new code path with no caller is
			// in the change whether or not the environment starts, so the review
			// is worth having even on a run whose environment never comes up. Its
			// findings are advisory by default and folded into the verdict by the
			// same one append line in finish that carries the security results.
			// A nil client means no model key resolved, which the collector
			// records as an honest skip note when there is code to review.
			reviewResults = reviewFindings(ctx, e, o, reviewClient(ctx, e), gate, &run, branch)

			// Teardown runs at most once and it runs BEFORE the report is
			// written, which is the change that makes a failed cleanup mean
			// anything. It used to be a deferred call after the report, so a
			// run that could not remove its database reported pass and exited
			// zero while the branch stayed up.
			tornDown := false
			tearDown := func() {
				if skipTeardown || tornDown {
					return
				}
				tornDown = true
				c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
				defer cancel()
				td, downErr := o.Down(c)
				cl := &report.Cleanup{}
				if td != nil {
					cl.Removed = td.Removed
					for _, p := range td.Pending {
						cl.Pending = append(cl.Pending,
							e.Redactor.String(fmt.Sprintf("%s %s: %s", p.Kind, p.ID, p.Reason)))
					}
				}
				if downErr != nil {
					cl.Error = e.Redactor.String(downErr.Error())
				}
				run.Cleanup = cl
				reportTeardown(e, td, downErr)
			}
			// The safety net, for a panic or an interrupt that never reaches
			// finish below. Idempotent, so the two together tear down once.
			defer tearDown()

			// Idempotent, so a path that reaches it twice writes the report and
			// the phase events once.
			finished := false
			// The concurrent load, once started. It is joined from finish, and
			// from this defer on any path that returns or panics before finish
			// runs, so a started load is never abandoned and its outcome never
			// lost. Zero until startLoad, so a run that never starts it joins
			// nothing. Registered after tearDown's defer, so it runs first.
			var pending pendingLoad
			defer pending.join(e, &run)
			// The base twin, once started. Stopped and torn down on any path that
			// leaves before the security phase reads it.
			var early *earlyBaseline
			defer func() { early.stop() }()
			// The inspection of the interface, once started, on the same terms.
			var earlyUI *earlyInterface
			var inspected interfaceResult
			defer func() { earlyUI.stop() }()
			finish := func() {
				if finished {
					return
				}
				finished = true
				// The load is joined before the report is assembled, so its
				// figures and its verdict are in the run that gets written.
				pending.join(e, &run)
				tearDown()
				addLeftover(e, &run, inspected.leftover)
				attachCoverage(e, m, &run, started, gate)
				// Assembled in one place and in a deliberate order, because
				// findings at the same level are shown in the order they were
				// added: what the change does to the database, what it reached
				// for, what its data looked like, what it cost under load, and
				// what we failed to clean up.
				// A leaked key comes before all of them: it works today, whether or
				// not this change is merged.
				run.Findings = append(run.Findings, keyResults...)
				run.Findings = append(run.Findings, migration...)
				run.Findings = append(run.Findings, egressResults...)
				for _, f := range []*report.Finding{
					workflowsUnverifiedFinding(run, gate),
					unevaluatedFinding(run, gate),
					egressFinding(run.Egress, gate),
					maskingFinding(run.Verification, gate),
					loadFinding(run.Load, gate),
					cleanupFinding(run.Cleanup, gate),
				} {
					if f != nil {
						run.Findings = append(run.Findings, *f)
					}
				}
				// The security families' findings, computed above while the
				// environment was up. One append line, the whole of the spine's
				// wiring into the verdict: from here they ride Verdict, the exit
				// code, the pull request comment and read_security_findings like
				// every other finding.
				run.Findings = append(run.Findings, securityResults...)
				// The static code reviewer's findings, computed above from the
				// diff before the environment came up. One append line, the whole
				// of the reviewer's wiring into the verdict: from here they ride
				// Verdict, the exit code and the pull request comment like every
				// other finding, at the advisory level the policy resolved.
				run.Findings = append(run.Findings, reviewResults...)
				// The fault injection findings, computed above while the twin
				// was still up. One append line, the same wiring as every
				// other family: from here a lost commit rides Verdict, the
				// exit code and the pull request comment.
				run.Findings = append(run.Findings, chaosResults...)
				run.Findings = append(run.Findings, uiResults...)
				run.Findings = append(run.Findings, checkFindings(run, gate)...)
				run.Duration = e.Clock.Since(started).Round(time.Second).String()
				phases := rec.Timings()
				run.Phases = phases
				run.Conclusion = run.Conclude(gate)
				writeReport(e, run, output, jsonOutput)
				// The top level phases go out on the event stream here, batched.
				// The sub phases already went out during their own commands.
				o.ReportPhases(ctx, "af ci", topLevelPhases(phases))
				if e.Out.Format != FormatJSON {
					renderPhases(e, phases)
				}
			}

			// A checks-only project has no environment to bring up, so none is: the
			// checks run on the host and the report is written with nothing to tear
			// down. Set before finish, so the teardown it would otherwise run is a no op.
			if m.ChecksOnly() {
				tornDown = true
				run.Checks = runCIChecks(ctx, e, o, &run)
				finish()
				return ciExit(run)
			}

			e.Out.Section("Bringing up " + o.EnvID())
			var up *env.Result
			upErr := rec.Run("up", func() error {
				offset := rec.Elapsed()
				var err error
				up, err = o.Up(ctx)
				if up != nil {
					mergePhases(rec, offset, "up/", up.Phases)
				}
				return err
			})
			if up != nil {
				run.URL, run.Golden, run.EmptySource = up.URL, up.Golden, up.EmptySource
			}
			if upErr != nil {
				// The environment did not come up, which is not evidence about
				// the change. The report says so and the exit code agrees. It
				// says what stopped it too, scrubbed, because it is posted where
				// anybody who can read the pull request can read it.
				run.Workflows = nil
				run.Stopped = e.Redactor.String(upErr.Error())
				finish()
				return stoppedExit(e, upErr, keyResults)
			}

			// Decided once, here, so the paths below cannot disagree about
			// whether load runs and where it runs.
			concurrentLoad := shouldRunLoad(m, withLoad) && loadDuringAgents(m, withLoadDuringAgents)

			// The environment the security phase compares this one with, brought
			// up and driven while this one is.
			// Read once, before either is started, so the first does not count
			// against the second.
			free := availableCPUs()
			if canOverlapBaseline(free, concurrentLoad) {
				early = startBaseline(ctx, o, reg, env.ChangeOptions{Head: branch, Getenv: e.Getenv},
					baselineOptions(&run, runner, ciRunTTL(timeout, m)),
					func(fn func() error) error { return rec.Run("base-twin", fn) })
			}

			// The interface, in an environment of its own, on a machine that can
			// hold a third one without slowing the pages it is judging.
			if free >= interfaceCPUs && !concurrentLoad {
				earlyUI = startInterface(ctx, o, env.InterfaceTwinOptions{
					Golden: run.Golden, RunnerPath: runner, TTL: ciRunTTL(timeout, m),
				}, func(fn func() error) error { return rec.Run("interface-twin", fn) })
			}

			// Before the workflows, not after. The scan is about what came out
			// of the golden, and an agent that types a plausible email address
			// into a signup form would otherwise be indistinguishable from a
			// masking rule that missed.
			_ = rec.Run("verify-masking", func() error {
				run.Verification = verifyMasking(ctx, e, o, gate, &run)
				return nil
			})

			// Exploration can submit forms. Run it before Test so the final
			// invariants observe those writes instead of blessing earlier data.
			if run.Exploration != nil {
				_ = rec.Run("explore", func() error {
					e.Out.Section("Exploring configured goals")
					exploreConfigured(ctx, o, env.ExploreOptions{RunnerPath: runner}, run.Exploration)
					return nil
				})
			}

			// The access-probe pass, when the manifest declares access
			// fixtures. It reaches each declared object as every persona so the
			// authenticated authorization differential has observations to
			// assess, and it is what turns that differential from a reader with
			// no producer into a live check. Off entirely when no fixtures are
			// declared, which is every manifest that has not opted in.
			if env.HasAccessProbes(m) {
				_ = rec.Run("access-probes", func() error {
					e.Out.Section("Probing declared access objects")
					accessProbeConfigured(ctx, o, env.AccessProbeOptions{RunnerPath: runner}, e.Redactor.String, &run)
					return nil
				})
			}

			e.Out.Section("Running workflows")
			// The concurrent load starts before the agents and is joined after
			// them. Its thresholds are read here and handed over by value, so the
			// goroutine reads nothing af ci writes. Its phase is recorded from
			// inside the goroutine, which is what lets the phase table show the
			// two overlapping.
			if concurrentLoad {
				e.Out.Section("Generating load")
				p95, errorRate := o.Thresholds()
				pending.start(func() loadOutcome {
					var out loadOutcome
					_ = rec.Run("load", func() error {
						out = runLoad(ctx, o, p95, errorRate)
						return nil
					})
					return out
				})
			}
			var test *env.TestReport
			var testErr error
			_ = rec.Run("agents", func() error {
				offset := rec.Elapsed()
				test, testErr = o.Test(ctx, env.TestOptions{
					Attempts: 2, RunnerPath: runner, LoadOverlap: concurrentLoad,
					InterfaceLater: true,
				})
				if test != nil {
					mergePhases(rec, offset, "agents/", test.Phases)
				}
				return testErr
			})
			if testErr != nil {
				e.Out.Printf("  %s %s\n", e.Out.S(StyleWarn, SymbolWarn), testErr.Error())
			}
			if test != nil {
				run.Workflows = append(run.Workflows, reportWorkflows(test.Results)...)
				// What the run noticed that belongs to no single workflow.
				// A synthesized response nobody's window claimed is the case
				// this exists for, and dropping it here would put the run
				// back where it started: the fact reaching the engine and
				// stopping there.
				run.Notes = append(run.Notes, test.Notes...)
				run.Invariants = append(run.Invariants, reportInvariants(test.Invariants)...)
			}
			run.Checks = append(run.Checks, runCIChecks(ctx, e, o, &run)...)

			// Joined here, after the agents have returned and before anything
			// else reads or writes the run. Waiting is unconditional: the load is
			// not cancelled when the agents fail, so it has to be collected even
			// when they did.
			pending.join(e, &run)

			// Everything from here on is timed against a threshold, so the other
			// environments are finished and gone before any of it is measured.
			if earlyUI != nil {
				_ = rec.Run("interface-wait", func() error { earlyUI.wait(); return nil })
			}
			if early != nil {
				_ = rec.Run("base-twin-wait", func() error { early.wait(); return nil })
			}

			// After the workflows, because the query regression and the plan
			// statements come from what this environment actually ran.
			_ = rec.Run("db-insights", func() error {
				migration = readDatabase(ctx, e, o, gate,
					insights.Configure(m.Insights), &run, baseline, saveBaseline)
				return nil
			})

			if shouldRunLoad(m, withLoad) && !concurrentLoad {
				_ = rec.Run("load", func() error {
					e.Out.Section("Generating load")
					p95, errorRate := o.Thresholds()
					applyLoad(e, &run, runLoad(ctx, o, p95, errorRate))
					return nil
				})
			}
			// Read the complete decision stream after load, while the sidecar is
			// still running. A bounded or early snapshot can report a clean run
			// despite outbound behavior that occurred under load.
			_ = rec.Run("security", func() error {
				var decisions []local.Decision
				if ds, dErr := o.Decisions(ctx, -1); dErr != nil {
					egressResults = append(egressResults, report.Finding{
						Rule: "egress_evidence_unverified", Level: gate.EgressSurprise,
						Title:  "Egress evidence could not be inspected",
						Detail: dErr.Error(),
						Fix:    "Restore the sidecar decision log and rerun the check.",
					})
				} else {
					decisions = ds
					if len(ds) > 0 {
						run.Egress = summariseEgress(ds)
						run.Egress.BrowserUnwatched = o.BrowserUnwatched()
					}
				}

				// Security families run here, last of the run and while the twin is
				// still up: the active families drive it and the readers read what
				// the run captured above. Their findings are folded into the verdict
				// by the one append line in finish. Empty registry, empty result.
				var reader changeReader = o
				if early != nil {
					reader = early
				}
				securityResults = securityFindings(ctx, e, reader, reg, gate, &run, m, decisions, branch,
					runner, ciRunTTL(timeout, m))
				return nil
			})

			// The interface, unless it was inspected in an environment of its own.
			// Here it comes after everything that measures an environment nothing
			// broke and before the declared faults. It submits every form and
			// stops the database, and starts it again.
			_ = rec.Run("interface", func() error {
				inspected = earlyUI.result(ctx, o, runner)
				uiResults = inspected.apply(e, &run, m.UI)
				return inspected.err
			})

			// The faults run LAST, after everything else has been measured,
			// and that ordering is the whole of their safety. Every check
			// above ran against an environment nothing had broken on purpose;
			// a fault injected earlier would leave every one of them
			// describing a system this command had damaged, and a workflow
			// that failed because the database was killed under it would be
			// reported as a workflow the change broke.
			_ = rec.Run("chaos", func() error {
				if chaos, cErr := o.RunChaos(ctx, gate); cErr != nil {
					e.Out.Printf("  %s %s\n", e.Out.S(StyleWarn, SymbolWarn), cErr.Error())
					run.Notes = append(run.Notes, "the faults were not injected: "+cErr.Error())
					chaosResults = append(chaosResults, recordChaosFailure(&run, chaos, cErr, gate)...)
				} else if chaos != nil {
					run.Chaos = &chaos.Report
					chaosResults = chaos.Findings
				}
				return nil
			})
			// Active security checks and faults may also generate outbound
			// decisions. The final summary must cover them before teardown.
			// What the interface asked of the network from its own environment is
			// part of the same account.
			ds, dErr := o.Decisions(ctx, -1)
			ds = append(ds, inspected.decisions...)
			if dErr = errors.Join(dErr, inspected.unread); dErr != nil {
				if len(egressResults) == 0 {
					egressResults = append(egressResults, report.Finding{
						Rule: "egress_evidence_unverified", Level: gate.EgressSurprise,
						Title:  "Egress evidence could not be inspected",
						Detail: dErr.Error(),
						Fix:    "Restore the sidecar decision log and rerun the check.",
					})
				}
			} else if unwatched := o.BrowserUnwatched(); len(ds) > 0 || len(unwatched) > 0 {
				run.Egress = summariseEgress(ds)
				run.Egress.BrowserUnwatched = unwatched
			}
			run.Notes = browserNotes(run.Notes, o.BrowserNotes(), o.BrowserUnwatched())

			finish()
			return ciExit(run)
		},
	}
	// --report, not --output.
	//
	// A local --output shadows the persistent one, so on this command alone
	// -o meant "a file to write" while everywhere else it means "text or
	// json". `af ci -o json` wrote the pull request comment to a file called
	// `json`, silently, and af ci had no machine readable output at all,
	// which is notable for the one command written for CI. Renaming it frees
	// -o to mean here what it means everywhere.
	cmd.Flags().StringVar(&output, "report", "", "Write the report here as well as to the terminal")
	// The same report, as JSON, for something that has to read it rather than
	// display it. Not -o json, which is the whole terminal's format: a step
	// that prints progress and captures a machine readable result cannot use
	// one switch for both, and redirecting stdout to a file gives up the
	// progress a person watching the job is there for.
	//
	// It exists because the hosted control plane's pull request check needs
	// the counts and the environment name, and reading them back out of the
	// Markdown would be a parser for prose.
	cmd.Flags().StringVar(&jsonOutput, "report-json", "",
		"Write the same report here as JSON, for a program to read")
	cmd.Flags().BoolVar(&skipTeardown, "keep", false, "Leave the environment up, for debugging a failure")
	cmd.Flags().BoolVar(&noCache, "no-cache", false,
		"Run every check again, even when nothing it reads has changed since its last run")
	cmd.Flags().BoolVar(&withLoad, "load", false,
		"Generate load even when the manifest's load block is off")
	cmd.Flags().BoolVar(&withLoadDuringAgents, "load-during-agents", false,
		"Run the load phase at the same time as the agents, so each is measured under the other's traffic. Applies when load runs")
	cmd.Flags().DurationVar(&timeout, "timeout", 30*time.Minute, "Give up after this long")
	cmd.Flags().StringVar(&docsBase, "docs", "", "Where documentation links point")
	cmd.Flags().StringVar(&runner, "runner", "", "Path to the runner's entry point")
	cmd.Flags().StringVar(&branch, "branch", "", "Branch to check, defaulting to the checked out one")
	cmd.Flags().StringVar(&baseline, "baseline", "",
		"Compare queries and plans against a report saved on the base branch")
	cmd.Flags().StringVar(&saveBaseline, "save-baseline", "",
		"Save this run's queries and plans, to compare a later branch against")
	return cmd
}

// browserNotes adds what the browsers of the whole run have to say, once each. Why
// something was not watched is said with the counts it is missing from.
func browserNotes(notes, said, unwatched []string) []string {
	notes = slices.DeleteFunc(notes, func(n string) bool { return slices.Contains(said, n) || slices.Contains(unwatched, n) })
	return append(notes, said...)
}

func recordChaosFailure(run *report.Run, chaos *env.ChaosRun, err error, gate report.Policy) []report.Finding {
	var findings []report.Finding
	if chaos != nil {
		run.Chaos = &chaos.Report
		findings = append(findings, chaos.Findings...)
	} else {
		run.Chaos = &report.Chaos{Skipped: "Fault injection did not complete: " + err.Error()}
	}
	return append(findings, report.Finding{
		Rule: env.RuleFaultRefused, Level: gate.ChaosUnverified,
		Title:  "Fault injection did not complete",
		Detail: err.Error(),
		Fix:    "Resolve the fault setup error and rerun the check.",
	})
}

// ciRunGrace is how long after a run's budget the environment is left before
// the reaper may take it.
//
// It is not slack in the run. The run is over by its budget or it has crashed;
// this is the window between "the budget passed" and "the reaper's next sweep
// noticed", plus enough margin that a sweep does not race a teardown that is
// still finishing. An hour is comfortably more than any sweep interval and
// still an order of magnitude below the day-long default it replaces. The env
// lock is the real protection against reaping live work, and it holds
// regardless of this value; this only sets how long a CRASHED run's husk sits
// before collection.
const ciRunGrace = time.Hour

// ciFallbackBudget is the run budget assumed when the deadline was switched off
// with --timeout 0. A run with no deadline still gets a bounded environment,
// because the alternative is the day-long default and a day of paying for a
// crash. Generous, because a run that removed its deadline expects to be long,
// and the env lock defers the reaper for as long as the run is actually alive
// no matter how short this is.
const ciFallbackBudget = 2 * time.Hour

// ciRunTTL is the lifetime af ci stamps on its throwaway environment: the run's
// own budget plus a grace, never longer than the environment would ordinarily
// live.
//
// The budget is af ci's own --timeout, which is the hard deadline the run will
// not exceed and so is exactly the right bound. The environment cannot usefully
// outlive the run by more than the grace, and a day-long lifetime on a run that
// is over in thirty minutes is the difference between a reaper that collects a
// crashed run within the hour and one that collects it tomorrow.
//
// Capped at the manifest's ordinary lifetime because the only direction this
// moves is shorter: a repository that already chose a lifetime below
// budget+grace meant it, and a throwaway run has no business living longer than
// a real environment on the same machine.
func ciRunTTL(timeout time.Duration, m *schema.Manifest) time.Duration {
	budget := timeout
	if budget <= 0 {
		budget = ciFallbackBudget
	}
	ttl := budget + ciRunGrace
	if mt := manifestTTL(m); mt > 0 && ttl > mt {
		ttl = mt
	}
	return ttl
}

// manifestTTL is the manifest's own runtime.ttl as a duration, or zero when
// there is no manifest, no runtime block, or an unparseable value. Zero means
// "no ceiling to cap against", which is the safe reading here: it leaves the
// budget-derived lifetime in force rather than lengthening it.
func manifestTTL(m *schema.Manifest) time.Duration {
	if m == nil || m.Runtime == nil {
		return 0
	}
	d, err := manifest.ParseDuration(m.Runtime.TTL)
	if err != nil || d <= 0 {
		return 0
	}
	return d
}

// undraftableRun is the report for a repository with no manifest and nothing
// a manifest could be drafted from.
//
// Skipped, not failed, and the next command is named. The reader is somebody
// who installed the workflow and opened a pull request, and what they need
// is the one command that finishes the setup rather than a code.
func undraftableRun(e *Env, branch, docsBase string, cause error) report.Run {
	// Drafted stays false. The sentence it turns on says a drafted manifest
	// was used, and none was.
	return report.Run{
		Branch: branchName(e, branch), Commit: commitSHA(e), DocsBase: docsBase,
		Skipped: "There is no antifailure.yaml in this repository and one could not be " +
			"drafted from it: " + validationDetail(cause) + " Run `af init` in the repository " +
			"root, answer what it asks, and commit the file.",
	}
}

// explorer is the one method exploreConfigured needs, so the wiring below has
// a test of its own. The defect being repaired was a capability with no caller
// at all, and a call site inside a command body that needs Docker to reach is
// a call site nothing can assert.
type explorer interface {
	Explore(context.Context, env.ExploreOptions) (*explore.Report, error)
}

// declaredExploration is the report field an enabled manifest requires.
//
// Nil when the manifest did not ask for exploration, because an absent field
// and an empty one mean different things: nothing was configured, against a
// configured experiment that produced nothing. Only the second is incomplete.
func declaredExploration(m *schema.Manifest) *report.Exploration {
	if m == nil || m.Explore == nil || !m.Explore.Enabled {
		return nil
	}
	x := &report.Exploration{}
	for _, goal := range m.Explore.Goals {
		x.Declared = append(x.Declared, goal.Name)
	}
	return x
}

// exploreConfigured runs the goals and folds what the browser saw into the
// report. A refusal is recorded rather than returned, because an exploration
// that could not run is an incomplete experiment and not a failed change, and
// whatever it did manage to observe before refusing is still evidence.
func exploreConfigured(
	ctx context.Context, x explorer, opts env.ExploreOptions, into *report.Exploration,
) {
	observed, err := x.Explore(ctx, opts)
	if err != nil {
		into.Unavailable = err.Error()
	}
	if observed != nil {
		into.Results = observed.Explorations
	}
}

// declaredWorkflows is how many workflows a run has to give an answer for. The
// results hold both kinds, so counting only the ones in a browser let a terminal
// result stand in for a missing one.
func declaredWorkflows(m *schema.Manifest) int {
	return len(m.Workflows) + len(m.TerminalWorkflows)
}

// accessProber runs the security access-probe pass. An interface for the same
// reason explorer is: the call site is reachable only through a live
// environment, so the ci wiring is tested against a fake prober rather than only
// through Docker. *env.Orchestrator satisfies it.
type accessProber interface {
	AccessProbe(context.Context, env.AccessProbeOptions) (*explore.Report, error)
}

// accessProbeConfigured runs the access-probe pass and folds the observations it
// made into the run's own access-probe channel, which the security collector
// reads for the authz differential. A refusal is a note rather than a failure,
// exactly as an exploration's is: an access probe that could not run is our
// tooling's gap and not a verdict about the change, and it must never redden a
// build. The observations ride a separate channel from the exploration so they
// are not judged by the exploration's completeness rules; nothing renders this
// channel as an exploration section.
func accessProbeConfigured(
	ctx context.Context, x accessProber, opts env.AccessProbeOptions, clean func(string) string, run *report.Run,
) {
	unfinished := func(reason string) {
		run.Unfinished = append(run.Unfinished, report.Unfinished{
			Check:  "The access probe could not run, so nobody checked whether one account can reach what belongs to another",
			Reason: clean(reason),
		})
	}
	observed, err := x.AccessProbe(ctx, opts)
	if err != nil {
		unfinished(err.Error())
		return
	}
	if observed == nil || len(observed.Explorations) == 0 {
		unfinished("it returned no result")
		return
	}
	run.AccessProbe = &report.Exploration{Results: observed.Explorations}
	for _, r := range observed.Explorations {
		skipped := false
		for _, step := range r.Steps {
			// One account that could not sign in leaves every object untried as
			// that account, and the others still return a result that looks whole.
			if who, ok := strings.CutPrefix(step, accessSkipped); ok {
				skipped = true
				run.Unfinished = append(run.Unfinished, report.Unfinished{
					Check:  "The access probe did not try every account",
					Reason: clean(who),
				})
			}
		}
		if r.Outcome.Verdict != report.VerdictPass && !skipped {
			unfinished(r.Outcome.Detail)
		}
	}
}

// accessSkipped opens the step runner/src/access.ts writes for an account it
// could not sign in as.
const accessSkipped = "Skipped "

// shouldRunLoad honors the manifest and permits an explicit upward override.
// The flag cannot silently disable a check the manifest requires.
func shouldRunLoad(m *schema.Manifest, forced bool) bool {
	return forced || (m != nil && m.Load != nil && m.Load.Enabled)
}

// ciExit turns the verdict into an exit status.
//
// Only fail is non zero. A blocked workflow exits zero and that is deliberate:
// it means the runner or the environment could not carry a workflow through,
// and a gap in the workflow tooling does not by itself fail somebody's build.
// An invariant that could not be evaluated and a check that could not run are
// different. Nobody looked at the data or ran the command, so they are a
// finding at policy.unevaluated, which defaults to fail; only a project that
// sets it to warn or ignore exits zero on them. Warn exits zero because that
// is what warn means. Flaky and unverified exit zero as they always have.
//
// The code names the worst finding, because the exit code is the only part of
// this a pipeline keeps and "1" tells it nothing.
func ciExit(run report.Run) error {
	if run.Verdict() != report.VerdictFail {
		return nil
	}
	if run.InvariantsViolated() > 0 {
		var first string
		for _, i := range run.Invariants {
			if i.Violated() {
				first = i.Name
				break
			}
		}
		return silent(aferrors.Coded(aferrors.AFAGT012,
			"invariant", first, "detail", "the statement returned rows"))
	}
	for _, w := range run.Workflows {
		if w.Verdict == report.VerdictFail {
			return silent(aferrors.Coded(aferrors.AFAGT002, "workflow", w.Name))
		}
	}
	if worst, ok := run.Worst(); ok && worst.Level == report.LevelFail {
		return silent(gateError(worst))
	}
	// Unreachable while Verdict only says fail for these three, and a return
	// rather than a panic because being wrong about that must not crash a
	// check that has already written its report.
	return silent(aferrors.Coded(aferrors.AFAGT002, "workflow", "a workflow"))
}

// verifyMasking reads the environment's own branch back.
//
// It is the branch rather than the golden it came from, because the branch is
// the database the agents used and it is the one somebody is being asked to
// trust. report.Verification existed with zero producers before this, which
// is exactly the shape that reads as a working feature from every angle except
// the one that counts: the field was declared, the renderer handled it, and no
// run ever filled it.
//
// A scan costs a sample of every text column, so policy.masking set to ignore
// skips it entirely rather than running it and discarding the answer.
func verifyMasking(
	ctx context.Context, e *Env, o *env.Orchestrator, gate report.Policy, run *report.Run,
) *report.Verification {
	if gate.Masking == report.LevelIgnore {
		return nil
	}
	e.Out.Section("Reading the branch back")
	rep, err := o.MaskVerify(ctx)
	if err != nil {
		// Not a finding. A scan that could not run is a fact about us, and
		// counting it against the change is the thing blocked exists to
		// prevent.
		return &report.Verification{Unavailable: err.Error()}
	}
	v, note := verificationOf(rep)
	if note != "" {
		// A column nobody could read is not a column that passed.
		run.Notes = append(run.Notes, note)
	}
	if v.Clean {
		e.Out.Status(e.Out.S(StyleGood, SymbolOK), "masking verified",
			fmt.Sprintf("%d columns, %d rows sampled", v.Columns, v.RowsSampled))
	}
	return v
}

// verificationOf turns a scan into what the comment says about it, and the
// note a scan that could not read a column owes the reader.
//
// Split out of verifyMasking, which reads a live environment, so that the one
// step deciding whether a leaked column reaches the comment can be driven by a
// scan of a real database without one. saysno_test.go is the caller that
// exercises it, and the reason it has to exist is the whole subject of that
// file: a check whose refusal path is only ever described is a check nobody
// has watched refuse.
//
// The empty note rather than a slice, because there is at most one and a
// caller that appends a slice of length zero reads as though there could be
// several.
func verificationOf(rep verify.Report) (*report.Verification, string) {
	v := &report.Verification{
		Clean: rep.Clean(), Columns: rep.Columns, RowsSampled: rep.RowsSampled,
	}
	for _, f := range rep.Findings {
		v.Findings = append(v.Findings, f.String())
	}
	if len(rep.Skipped) == 0 {
		return v, ""
	}
	return v, fmt.Sprintf("%d columns could not be read back: %s",
		len(rep.Skipped), strings.Join(rep.Skipped, ", "))
}

// reportWorkflows carries the runner's results into the comment.
//
// Its own function for the same reason as verificationOf: the runner is a
// subprocess with a JSON boundary, so a test can drive the real one and needs
// the real translation afterwards rather than a copy of it written beside the
// assertion. A copy would agree with itself forever.
func reportWorkflows(results []env.WorkflowResult) []report.Workflow {
	out := make([]report.Workflow, 0, len(results))
	for _, r := range results {
		out = append(out, report.Workflow{
			Name: r.Workflow, Verdict: r.Outcome.Verdict, Cause: r.Outcome.Cause, Detail: r.Outcome.Detail,
			Steps: r.Outcome.Reproduction, Trace: r.Evidence.Trace, Watch: r.Watch,
			Visited: r.Visited, Requests: exploreRequests(r.Requests),
		})
	}
	return out
}

// reportInvariants carries what the data said into the comment.
func reportInvariants(in []env.InvariantResult) []report.Invariant {
	out := make([]report.Invariant, 0, len(in))
	for _, i := range in {
		out = append(out, report.Invariant{
			Name: i.Name, Description: i.Description, Held: i.Held,
			Columns: i.Columns, Rows: i.Rows, More: i.More, Error: i.Error, Note: i.Note,
			Attempts: i.Attempts, Waited: i.Waited(), TimedOut: i.TimedOut,
		})
	}
	return out
}

// readDatabase runs the Postgres native checks and turns them into findings.
//
// This is the headline promise reaching the place a customer sees it. The
// package has rehearsed migrations on a throwaway branch, sampled pg_locks and
// diffed query plans since phase 3; af ci never called it, so none of it ever
// reached a pull request and the only way to see a lock finding was to run
// af insights by hand.
//
// It always runs, including on a change with no migrations, and that is a
// deliberate decision rather than an oversight. There is no cheap way to know
// whether migrations are pending: af up applies the branch's migrations to the
// environment's own database, so asking that database what is pending returns
// nothing on exactly the pull requests that have migrations. Knowing costs a
// branch of the golden, which is the same branch the rehearsal needs, so the
// check is run rather than the question asked. A change with nothing pending
// pays for one branch and says so in a line. insights.migration_rehearsal
// turns it off.
//
// A failure here is a note rather than a finding. The database checks not
// running is a fact about us.
func readDatabase(
	ctx context.Context, e *Env, o *env.Orchestrator, gate report.Policy,
	cfg insights.Config, run *report.Run, baselinePath, savePath string,
) []report.Finding {
	if !cfg.Enabled {
		// Said rather than passed over, and said before opening anything. A
		// report that silently omits a check reads exactly like a check that
		// found nothing.
		run.Notes = append(run.Notes,
			"the database checks did not run, because insights.enabled is false")
		return nil
	}
	e.Out.Section("Reading the database")
	opts := env.InsightsOptions{Limit: 20}
	if baselinePath != "" {
		body, rErr := os.ReadFile(baselinePath)
		var prior insights.Baseline
		switch {
		case rErr != nil:
			run.Notes = append(run.Notes,
				"there is no baseline at "+baselinePath+", so queries and plans are not compared")
		case json.Unmarshal(body, &prior) != nil:
			run.Notes = append(run.Notes,
				"the baseline at "+baselinePath+" could not be read, so queries and plans are not compared")
		default:
			opts.Baseline = &prior
		}
	}

	full, err := o.RunInsights(ctx, opts)
	if err != nil {
		run.Notes = append(run.Notes, "the database checks did not run: "+err.Error())
		return nil
	}
	if savePath != "" {
		body, mErr := json.MarshalIndent(
			insights.BaselineOf(full), "", "  ")
		if mErr == nil {
			if wErr := os.WriteFile(savePath, body, 0o644); wErr != nil {
				e.Out.Printf("  could not save the baseline: %v\n", wErr)
			} else {
				e.Out.Printf("  baseline saved to %s\n", savePath)
			}
		}
	}
	if opts.Baseline == nil && gate.QueryRegression != report.LevelIgnore {
		run.Notes = append(run.Notes,
			"no baseline, so query counts are not compared. Save one on the base branch with "+
				"'af ci --save-baseline baseline.json' and pass it here with --baseline")
	}

	// From the same run rather than a second one. The statistics and the
	// migration findings come out of one report, and asking for insights twice
	// would rehearse the migrations `af up` has already applied.
	run.Insights = summariseInsights(full.Stats)

	findings, migration := migrationFindings(full, gate)
	run.Migration = migration
	return findings
}

// summariseInsights reduces the full report to what fits in a comment.
//
// Three facts, because the audience has thirty seconds: which tables the run
// read end to end, what the slowest statement cost, and how many indexes
// nothing touched. Everything else is what `af insights` is for.
func summariseInsights(r insights.Report) *report.Insights {
	out := &report.Insights{Missing: r.Missing}
	for _, s := range r.Scans {
		out.Sequential = append(out.Sequential, report.Scan{
			Table: s.Table, Scans: s.SeqScans, Rows: s.LiveRows,
		})
		if len(out.Sequential) == 3 {
			break
		}
	}
	for _, q := range r.Queries {
		if q.TotalMs > out.SlowestMs {
			out.Slowest, out.SlowestMs = q.Text, q.TotalMs
		}
	}
	for _, i := range r.Unused {
		out.Unused = append(out.Unused, i.Table+"."+i.Name)
	}
	if len(out.Sequential) == 0 && out.Slowest == "" && len(out.Unused) == 0 && len(out.Missing) == 0 {
		// Nothing to say and nothing missing. A section reading "no table
		// read end to end" is still worth printing, because it is the
		// difference between checked and not checked.
		return out
	}
	return out
}

// writeReport prints the comment and writes it where a workflow can post it.
func writeReport(e *Env, run report.Run, output, jsonOutput string) {
	// Before anything is rendered: escaping or cutting a secret hides it from
	// the redactor and not from a reader.
	run = redactedReport(e, run)
	if run.Conclusion == nil {
		// Answered before a manifest was read, so there is no policy to name.
		run.Conclusion = run.Conclude(report.Policy{})
	}
	body := run.Comment()
	if output != "" {
		if err := os.WriteFile(output, []byte(body), 0o644); err != nil {
			e.Out.Printf("  could not write the report to %s: %v\n", output, err)
		}
	}
	if jsonOutput != "" {
		// Marshalled and then written, rather than encoded into the file. A
		// failed marshal that had already truncated the file would leave
		// whatever reads this looking at half a report, which is worse than
		// looking at none: half a report decodes, and the counts it carries
		// are wrong rather than absent.
		if encoded, err := json.MarshalIndent(run, "", "  "); err != nil {
			e.Out.Printf("  could not encode the report as JSON: %v\n", err)
		} else if err := os.WriteFile(jsonOutput, append(encoded, '\n'), 0o644); err != nil {
			e.Out.Printf("  could not write the report to %s: %v\n", jsonOutput, err)
		}
	}
	// Also appended to the job summary when there is one, so a run shows its
	// result without anybody opening the log.
	if summary := e.Getenv("GITHUB_STEP_SUMMARY"); summary != "" {
		if f, err := os.OpenFile(summary, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644); err == nil {
			_, _ = f.WriteString(run.Markdown())
			_ = f.Close()
		}
	}
	if e.Out.Format == FormatJSON {
		_ = e.Out.JSON(run)
		return
	}
	e.Out.Println("")
	e.Out.Raw(run.Markdown())
}

// summariseEgress delegates to the shared reader.
func summariseEgress(decisions []local.Decision) *report.Egress {
	return egress.Summarise(decisions)
}

func branchName(e *Env, override string) string {
	if override != "" {
		return override
	}
	// The head ref in a pull request, because HEAD is a detached merge commit
	// there and reporting that helps nobody.
	if ref := e.Getenv("GITHUB_HEAD_REF"); ref != "" {
		return ref
	}
	return currentBranch(e.WorkDir)
}

func commitSHA(e *Env) string {
	if head := pullRequestHead(e); head != "" {
		return head
	}
	if sha := e.Getenv("GITHUB_SHA"); sha != "" {
		return sha
	}
	out, err := exec.Command("git", "-C", e.WorkDir, "rev-parse", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// reportTeardown says what the deferred teardown did, including when it did
// nothing.
//
// This used to be one line inside the defer, guarded by `if downErr == nil`, so
// the two outcomes that matter were both silent. A teardown that could not
// reach the daemon printed nothing whatsoever, which on a green run is
// indistinguishable from --keep. A teardown that ran and left containers behind
// printed only how many it removed, and never that anything stayed. Either way
// a pull request went green with an environment still on the runner, which is
// the leak this command exists to prevent, reported as a success.
//
// It does not change the exit code, and that is a decision rather than an
// oversight. af ci's exit code is the verdict on the change under test; a
// container the daemon refused to remove is a fact about the runner, and
// failing somebody's correct pull request for it sends them to read their own
// diff. The leak check that does gate is G10, which counts what is left after
// the suites rather than trusting any one command's report. What this owes the
// reader is the sentence, and the sentence was missing.
func reportTeardown(e *Env, td *env.Teardown, err error) {
	if err != nil {
		// Named with the same next step the error catalog gives for AF-RUN-030,
		// because the situation is the same one and somebody reading a CI log
		// needs the command, not the diagnosis.
		e.Out.Printf("  %s teardown did not run: %v\n", e.Out.S(StyleBad, SymbolFail), err)
		e.Out.Printf("    The environment is still up. Run 'af down' where this ran.\n")
		return
	}
	if td == nil {
		return
	}
	e.Out.Printf("  torn down, %d resources removed\n", td.Removed)
	if len(td.Pending) == 0 {
		return
	}
	e.Out.Printf("  %s %d resources are still there. Run 'af down' where this ran; the journal remembers what is left.\n",
		e.Out.S(StyleBad, SymbolFail), len(td.Pending))
	for _, p := range td.Pending {
		e.Out.Printf("    %s/%s: %s\n", p.Kind, p.ID, p.Reason)
	}
}

// loadReport turns a load result into the report's section, against BOTH
// thresholds the manifest sets.
//
// The error rate threshold used to be thrown away here. The call was
// `p95, _ := o.Thresholds()` and then `res.Breaches(p95, 0)`, and Breaches
// short circuits on `errorRate > 0`, so a zero limit builds no error rate
// breach at all. A change that failed every request under load produced an
// empty Regressed list, never reached policy.load_regression, and merged
// green, while `af load run` on the same manifest and the same result exited
// non zero. Two commands, one manifest, opposite answers.
//
// It was invisible for a specific reason worth recording. `p95_increase` is
// refused under the `access_log` and `none` sources, so those projects passed
// (0, 0) and got nil back from a function that had nothing to compare. This
// repository's OWN manifest is `source: none` with `error_rate: 0.02`, so the
// dogfooding that would have caught it could not.
//
// The inert case is reported rather than passed over, which is the same
// argument `af load run` already makes: a threshold that was in force and
// measured nothing is not a threshold that held, and a report that omits it
// reads exactly like one that checked.
// The `refused` return was the third defect in that block and it was DISCARDED
// at the call site, so `af ci --load` said the same thing whether the safe list
// let through every route or one out of forty. `af load run` has always
// reported it. Found by `loadgolden`, which had the other half of this block.
func incompleteLoadReport(res *load.Result, refused []load.Route, cause error) *report.Load {
	if res == nil {
		res = &load.Result{}
	}
	var run report.Run
	l := loadReport(res, refused, 0, 0, &run)
	l.Unavailable = cause.Error()
	return l
}

func loadReport(
	res *load.Result, refused []load.Route, p95Increase, errorRate float64, run *report.Run,
) *report.Load {
	l := &report.Load{
		Sent: res.Sent, Rate: res.Rate,
		ErrorRate: res.ErrorRate, P95Ms: res.Overall.P95Ms,
		Refused: refusedRoutes(refused),
		Source:  res.Source,
	}
	for _, route := range res.Routes {
		l.Routes = append(l.Routes, report.LoadRoute{Route: route.Route, Sent: route.Sent, Errors: route.Errors})
	}
	if res.Sent == 0 {
		l.Unavailable = "the load run completed without sending any requests"
	}
	for _, b := range res.Breaches(p95Increase, errorRate) {
		l.Regressed = append(l.Regressed, b.What)
	}
	if res.InertP95(p95Increase) {
		l.Unavailable = "no route had a baseline for the configured p95 threshold"
		run.Notes = append(run.Notes,
			"load.thresholds sets p95_increase and no route had a baseline to compare against, "+
				"so nothing was measured against it")
	}
	return l
}

// refusedRoutes names the routes the generator would not send.
//
// nil for an empty list rather than an empty slice, so the report's line drops
// out entirely instead of printing a heading over nothing. A section saying
// "0 routes were not sent" is a line the reader pays for and learns nothing
// from.
func refusedRoutes(refused []load.Route) []string {
	if len(refused) == 0 {
		return nil
	}
	out := make([]string, 0, len(refused))
	for _, r := range refused {
		out = append(out, r.String())
	}
	sort.Strings(out)
	return out
}

// mergePhases adds the timings of a command that ran inside one of af ci's
// phases to rec. Each name gets prefix, so "up/database" says which command
// it came from, and each start is moved by offset, which is where that
// command began on af ci's own timeline. The timings are added without events,
// because the command already reported them while it ran.
func mergePhases(rec *phasetime.Recorder, offset float64, prefix string, ts []phasetime.Timing) {
	if len(ts) == 0 {
		return
	}
	out := make([]phasetime.Timing, len(ts))
	for i, t := range ts {
		t.Phase = prefix + t.Phase
		out[i] = t
	}
	rec.Add(offset, out)
}

// topLevelPhases keeps the phases af ci measured itself. A name with a slash
// was merged in from a command that ran inside a phase, and that command has
// already reported it on the event stream.
func topLevelPhases(ts []phasetime.Timing) []phasetime.Timing {
	var out []phasetime.Timing
	for _, t := range ts {
		if !strings.Contains(t.Phase, "/") {
			out = append(out, t)
		}
	}
	return out
}

package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// checksVerdict is what a run's checks mean for the exit status. It returns the
// error that fails the command, or nil, and a warning to print when a failing
// check is recorded but does not fail.
//
// A failing check fails the command only when the policy's check_failed level is
// fail, and it is judged by the same finding the gate builds for af ci, so the
// two commands cannot disagree about one check. A warn exits zero, because that
// is what warn means. A blocked check is judged by policy.unevaluated, through
// unevaluatedVerdict, and not here.
func checksVerdict(m *schema.Manifest, results []check.Result, now time.Time) (warning string, failure error) {
	gate := report.Configure(m.Policy)
	run := report.Run{Checks: reportChecks(results, now)}
	f := checkFailedFinding(run, gate)
	switch {
	case f == nil:
		return "", nil
	case f.Level == report.LevelWarn:
		return "A failing check is recorded as a warning, because policy.check_failed is warn.", nil
	default:
		return "", silent(gateError(*f))
	}
}

// unevaluatedVerdict is what the invariants and checks that could not be
// evaluated mean for af test. It is the finding af ci builds from the same
// results, so af test and af ci cannot disagree about a blocked check or a
// blocked invariant. At fail it returns the error that fails the command. At
// warn it returns the finding's title as the warning and exits zero. A blocked
// workflow is not here: it has its own rule, as it always has.
func unevaluatedVerdict(
	m *schema.Manifest, invariants []env.InvariantResult, results []check.Result, now time.Time,
) (warning string, failure error) {
	run := report.Run{Invariants: reportInvariants(invariants), Checks: reportChecks(results, now)}
	f := unevaluatedFinding(run, report.Configure(m.Policy))
	switch {
	case f == nil:
		return "", nil
	case f.Level == report.LevelWarn:
		return f.Title + " policy.unevaluated is warn, so this is recorded and does not fail the command.", nil
	default:
		return "", silent(gateError(*f))
	}
}

// reportChecks turns the runner's results into the report's shape, which is what
// the verdict, the pull request comment and the JSON report all read.
func reportChecks(results []check.Result, now time.Time) []report.Check {
	out := make([]report.Check, 0, len(results))
	for _, r := range results {
		c := report.Check{
			Name: r.Name, Verdict: r.Verdict, Detail: checkDetailText(r), Command: r.Command,
			Service: r.Service, DurationMs: r.Duration.Milliseconds(), ExitCode: r.ExitCode,
			Cached: r.Cached, CachedSHA: r.CachedSHA,
		}
		if r.Cached {
			c.CachedAgo = checkAgo(now.Sub(r.CachedAt))
		}
		out = append(out, c)
	}
	return out
}

// checkDetailText is what a person reads under a check that did not pass: the
// engine's reason, and for a failure that exited with a status, the failing
// tests the command named, or the last lines it printed when it named none. A
// suite ends with a stack trace or the tests that passed, so its last lines
// alone often do not say which test broke. The check package keeps that output in Output and
// out of Detail, because Detail also reaches MCP clients. The tail is added here,
// for the terminal and the af ci report, so both read as they did before.
//
// Only a command that ended by itself or was killed has a detail that starts
// "exited ". A timeout prints its reason, and the tests that had failed by then.
// A blocked check prints its reason alone.
func checkDetailText(r check.Result) string {
	if r.Verdict != check.VerdictFail || (r.Failures == "" && !strings.HasPrefix(r.Detail, "exited ")) {
		return r.Detail
	}
	tail := r.Failures
	if tail == "" {
		tail = check.OutputTail(r.Output, check.OutputTailLines)
	}
	if tail == "" {
		return r.Detail
	}
	return r.Detail + ":\n" + tail
}

// checkAgo says how long ago a cached result was recorded, in words a report
// reads. The cache is what reads it; the wording lives here with the report.
func checkAgo(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "under a minute ago"
	case d < time.Hour:
		n := int(d / time.Minute)
		return fmt.Sprintf("%s ago", plural(n, "minute", "minutes"))
	default:
		n := int(d / time.Hour)
		return fmt.Sprintf("%s ago", plural(n, "hour", "hours"))
	}
}

// shortAgo is checkAgo in the form a terminal row takes: "12m ago", "3h ago",
// "2 days ago". It is the form the cached row reads, so a row that says it ran
// "3h ago" is the one the documentation shows.
func shortAgo(d time.Duration) string {
	switch {
	case d < time.Minute:
		return "under a minute ago"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d/time.Minute))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh ago", int(d/time.Hour))
	default:
		return fmt.Sprintf("%s ago", plural(int(d/(24*time.Hour)), "day", "days"))
	}
}

// cachedText is the row for a check answered from the cache. It says when the
// recorded pass ran, the commit it ran at when one is known, and that the inputs
// are unchanged, which is why the command did not run again.
func cachedText(word string, r check.Result, now time.Time) string {
	ran := "ran " + shortAgo(now.Sub(r.CachedAt))
	if r.CachedSHA != "" {
		ran += " on " + shortSHA(r.CachedSHA)
	}
	return fmt.Sprintf("%s (cached: %s, inputs unchanged)", word, ran)
}

// shortSHA is the seven character form of a commit, the one a person reads.
func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// printCheckRows writes one row per check under a heading the caller prints. A
// failure or a block shows its detail beneath it, indented as the workflows'
// detail is, so the output that explains the verdict is the output that reads
// under it.
func printCheckRows(e *Env, results []check.Result, now time.Time) {
	for _, r := range results {
		symbol, word := verdictStyle(e, r.Verdict)
		text := word
		if r.Verdict == check.VerdictPass || r.Verdict == check.VerdictFail {
			text = fmt.Sprintf("%s in %s", word, r.Duration.Round(time.Millisecond))
		}
		if r.Cached {
			text = cachedText(word, r, now)
		}
		e.Out.Status(symbol, r.Name, text)
		if r.Verdict != check.VerdictPass && r.Detail != "" {
			e.Out.Printf("      %s\n", e.Out.Wrap(checkDetailText(r), 6))
		}
		if r.Note != "" {
			e.Out.Printf("      %s\n", e.Out.S(StyleDim, e.Out.Wrap(r.Note, 6)))
		}
		if r.CacheNote != "" {
			e.Out.Printf("      %s\n", e.Out.S(StyleDim, e.Out.Wrap(r.CacheNote, 6)))
		}
	}
}

// printChecksSummary is the count line for checks, in the shape of the workflow
// count line, so a run with checks reads the same at its foot either way.
func printChecksSummary(e *Env, results []check.Result) {
	var passed, failed, blocked int
	var took time.Duration
	for _, r := range results {
		took += r.Duration
		switch r.Verdict {
		case check.VerdictPass:
			passed++
		case check.VerdictFail:
			failed++
		default:
			blocked++
		}
	}
	e.Out.Printf("  %s passed, %s failed, %s blocked, in %s\n",
		plural(passed, "check", "checks"), plural(failed, "check", "checks"),
		plural(blocked, "check", "checks"), took.Round(time.Second))
	if blocked > 0 {
		e.Out.Println(e.Out.Wrap(
			"  A blocked check could not be started, so it says nothing about the change. "+
				"policy.unevaluated decides whether that fails the run.", 2))
	}
}

// runCIChecks runs the manifest's checks inside af ci and returns them in the
// report's shape. It runs after the workflows, because a check that names a
// service needs the environment as the workflows left it. A run that could not
// start the checks at all is noted on the run, not silently dropped. early is
// the checks already begun beside the environment, or nil.
func runCIChecks(
	ctx context.Context, e *Env, o checksRunner, m *schema.Manifest, early *earlyChecks, run *report.Run,
) []report.Check {
	results, err := early.collect(ctx, o, m)
	if err != nil {
		run.Unfinished = append(run.Unfinished, report.Unfinished{Check: "The checks did not run", Reason: err.Error()})
		e.Out.Printf("  %s %s\n", e.Out.S(StyleWarn, SymbolWarn), err.Error())
		return nil
	}
	if len(results) == 0 {
		return nil
	}
	now := e.Clock.Now()
	e.Out.Section("Running checks")
	printCheckRows(e, results, now)
	for _, r := range results {
		if r.Note != "" {
			run.Notes = append(run.Notes, fmt.Sprintf("the check %s %s", r.Name, r.Note))
		}
	}
	return reportChecks(results, now)
}

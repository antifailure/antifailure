package cli

import (
	"context"
	"fmt"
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
// is what warn means. A blocked check never fails the command on its own: it is a
// gap in the machine that ran it, and says nothing about the change.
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

// reportChecks turns the runner's results into the report's shape, which is what
// the verdict, the pull request comment and the JSON report all read.
func reportChecks(results []check.Result, now time.Time) []report.Check {
	out := make([]report.Check, 0, len(results))
	for _, r := range results {
		c := report.Check{
			Name: r.Name, Verdict: r.Verdict, Detail: r.Detail, Command: r.Command,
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

// checkAgo says how long ago a cached result was recorded, in the words a report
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
			text = fmt.Sprintf("%s (cached, recorded %s)", word, checkAgo(now.Sub(r.CachedAt)))
		}
		e.Out.Status(symbol, r.Name, text)
		if r.Verdict != check.VerdictPass && r.Detail != "" {
			e.Out.Printf("      %s\n", e.Out.Wrap(r.Detail, 6))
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
			"  A blocked check could not be started, so it says nothing about the change "+
				"and counts against nothing.", 2))
	}
}

// runCIChecks runs the manifest's checks inside af ci and returns them in the
// report's shape. It runs after the workflows, because a check that names a
// service needs the environment as the workflows left it. A run that could not
// start the checks at all is noted on the run, not silently dropped.
func runCIChecks(ctx context.Context, e *Env, o *env.Orchestrator, run *report.Run) []report.Check {
	results, err := o.RunChecks(ctx, nil)
	if err != nil {
		run.Notes = append(run.Notes, "the checks did not run: "+err.Error())
		e.Out.Printf("  %s %s\n", e.Out.S(StyleWarn, SymbolWarn), err.Error())
		return nil
	}
	if len(results) == 0 {
		return nil
	}
	now := e.Clock.Now()
	e.Out.Section("Running checks")
	printCheckRows(e, results, now)
	return reportChecks(results, now)
}

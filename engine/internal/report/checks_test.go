package report_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
)

func passing(name string) report.Check {
	return report.Check{Name: name, Verdict: report.VerdictPass, Command: "go test ./...", DurationMs: 1200}
}

func failing(name string, detail string) report.Check {
	return report.Check{Name: name, Verdict: report.VerdictFail, Command: "npm run lint", Detail: detail, ExitCode: 1}
}

func blocked(name string) report.Check {
	return report.Check{Name: name, Verdict: report.VerdictBlocked, Command: "tsc", Detail: "the command is not on PATH"}
}

// checkFinding is the finding the gate builds for a failing check, at the level
// the policy gives it. The report package is tested with the finding in hand
// rather than through the gate, so the arithmetic is what is under test.
func checkFinding(level report.Level) report.Finding {
	return report.Finding{Rule: "check_failed", Level: level, Title: "1 check failed.", Detail: "The check \"lint\" failed."}
}

// The arithmetic table. Each row is one situation a run with checks can be in,
// and each asserts what the run reports as its verdict, whether it verified
// anything, and what it says in its first line. Rows are named for the case so
// a failure names the situation rather than an index.
func TestChecks_VerdictArithmetic(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name           string
		run            report.Run
		wantVerdict    string
		wantUnverified bool
		wantHeadline   string
	}{
		{
			name:           "no workflows, one check passed",
			run:            report.Run{Checks: []report.Check{passing("unit")}},
			wantVerdict:    report.VerdictPass,
			wantUnverified: false,
			wantHeadline:   "The check passed.",
		},
		{
			name:           "no workflows, two checks passed",
			run:            report.Run{Checks: []report.Check{passing("unit"), passing("types")}},
			wantVerdict:    report.VerdictPass,
			wantUnverified: false,
			wantHeadline:   "All 2 checks passed.",
		},
		{
			name: "no workflows, one check failed at warn",
			run: report.Run{
				Checks:   []report.Check{passing("unit"), failing("lint", "3 errors")},
				Findings: []report.Finding{checkFinding(report.LevelWarn)},
			},
			wantVerdict:    report.VerdictWarn,
			wantUnverified: false,
			wantHeadline:   "1 check failed, which policy.check_failed allows.",
		},
		{
			name: "no workflows, one check failed at fail",
			run: report.Run{
				Checks:   []report.Check{passing("unit"), failing("lint", "3 errors")},
				Findings: []report.Finding{checkFinding(report.LevelFail)},
			},
			wantVerdict:    report.VerdictFail,
			wantUnverified: false,
			wantHeadline:   "1 check failed.",
		},
		{
			name: "no workflows, one check failed at ignore, so no finding",
			run: report.Run{
				Checks: []report.Check{passing("unit"), failing("lint", "3 errors")},
			},
			wantVerdict:    report.VerdictPass,
			wantUnverified: false,
			wantHeadline:   "1 check passed, and 1 check failed, which policy.check_failed allows.",
		},
		{
			name:           "no workflows, one check blocked",
			run:            report.Run{Checks: []report.Check{blocked("types")}},
			wantVerdict:    report.VerdictBlocked,
			wantUnverified: true,
			wantHeadline:   "1 check could not be run. Nothing here counts against the change.",
		},
		{
			name:           "no workflows, one passed and one blocked",
			run:            report.Run{Checks: []report.Check{passing("unit"), blocked("types")}},
			wantVerdict:    report.VerdictBlocked,
			wantUnverified: false,
			wantHeadline:   "1 check passed, and 1 check could not be run. Nothing here counts against the change.",
		},
		{
			name: "workflows blocked and a check passed, declared workflows stay unverified",
			run: report.Run{
				Declared:  1,
				Workflows: []report.Workflow{{Name: "sign-in", Verdict: report.VerdictBlocked}},
				Checks:    []report.Check{passing("unit")},
			},
			wantVerdict:    report.VerdictBlocked,
			wantUnverified: true,
			wantHeadline:   "1 task could not finish. Nothing here counts against the change.",
		},
		{
			name: "declared workflows never ran, a check passed: a dead environment is not hidden",
			run: report.Run{
				Declared: 2,
				Checks:   []report.Check{passing("unit")},
			},
			wantVerdict:    report.VerdictBlocked,
			wantUnverified: true,
			wantHeadline:   "Nothing ran.",
		},
		{
			name: "workflows pass and checks pass",
			run: report.Run{
				Declared:  2,
				Workflows: []report.Workflow{{Name: "sign-in", Verdict: report.VerdictPass}, {Name: "order", Verdict: report.VerdictPass}},
				Checks:    []report.Check{passing("unit"), passing("types")},
			},
			wantVerdict:    report.VerdictPass,
			wantUnverified: false,
			wantHeadline:   "All 2 tasks passed, and 2 checks passed.",
		},
		{
			name: "workflows pass, checks pass and invariants held",
			run: report.Run{
				Declared:   1,
				Workflows:  []report.Workflow{{Name: "sign-in", Verdict: report.VerdictPass}, {Name: "order", Verdict: report.VerdictPass}},
				Checks:     []report.Check{passing("unit")},
				Invariants: []report.Invariant{{Name: "no-orphans", Held: true}},
			},
			wantVerdict:    report.VerdictPass,
			wantUnverified: false,
			wantHeadline:   "All 2 tasks passed, 1 check passed, and 1 data rule held.",
		},
		{
			name: "workflows pass and a check failed at warn",
			run: report.Run{
				Declared:  1,
				Workflows: []report.Workflow{{Name: "sign-in", Verdict: report.VerdictPass}},
				Checks:    []report.Check{failing("lint", "3 errors")},
				Findings:  []report.Finding{checkFinding(report.LevelWarn)},
			},
			wantVerdict:    report.VerdictWarn,
			wantUnverified: false,
			wantHeadline:   "1 check failed, which policy.check_failed allows.",
		},
		{
			name: "a workflow that did not run is still a gap when a check passed",
			run: report.Run{
				Declared:  1,
				Workflows: []report.Workflow{{Name: "sign-in", Verdict: report.VerdictUnverified}},
				Checks:    []report.Check{passing("unit")},
			},
			wantVerdict:    report.VerdictUnverified,
			wantUnverified: true,
			wantHeadline:   "1 task ran without proving anything either way.",
		},
		{
			name:           "no workflows and no checks is still blocked",
			run:            report.Run{},
			wantVerdict:    report.VerdictBlocked,
			wantUnverified: true,
			wantHeadline:   "Nothing ran.",
		},
		{
			name:           "a cached pass is a pass",
			run:            report.Run{Checks: []report.Check{{Name: "unit", Verdict: report.VerdictPass, Cached: true, CachedAgo: "2 hours ago", CachedSHA: "abc1234def"}}},
			wantVerdict:    report.VerdictPass,
			wantUnverified: false,
			wantHeadline:   "The check passed.",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, c.wantVerdict, c.run.Verdict(), "verdict")
			require.Equal(t, c.wantUnverified, c.run.NothingVerified(), "nothing verified")
			require.Equal(t, c.wantHeadline, c.run.Headline(), "headline")
		})
	}
}

// A declared workflow that never ran must stay a gap however many checks
// passed, and a run with no declared workflows and checks that passed must not
// be called nothing verified. These are the two halves of the Declared gate, so
// each is asserted on its own rather than only through the table above.
func TestChecks_DeclaredIsTheGate(t *testing.T) {
	t.Parallel()
	withChecks := report.Run{Declared: 0, Checks: []report.Check{passing("unit")}}
	require.False(t, withChecks.NothingVerified(), "checks with no declared workflows verified the change")

	deadEnv := report.Run{Declared: 3, Checks: []report.Check{passing("unit")}}
	require.True(t, deadEnv.NothingVerified(), "declared workflows that never ran verified nothing, whatever the checks said")
}

// The markdown carries one row per check, the symbol that says what happened,
// the duration or the reuse, and for a failure its output in a fence.
func TestChecks_MarkdownShowsEachCheck(t *testing.T) {
	t.Parallel()
	r := report.Run{
		Checks: []report.Check{
			passing("unit"),
			{Name: "lint", Verdict: report.VerdictPass, Cached: true, CachedAgo: "2 hours ago", CachedSHA: "abc1234def"},
			failing("types", "src/a.ts(3,1): error TS2322: Type 'string' is not assignable."),
		},
		Findings: []report.Finding{checkFinding(report.LevelFail)},
	}
	md := r.Markdown()
	require.Contains(t, md, "| Check | Result | Duration |")
	require.Contains(t, md, "| `unit` | passed | 1.2s |")
	require.Contains(t, md, "| `lint` | cached | reused from 2 hours ago at abc1234 |")
	require.Contains(t, md, "| `types` | FAILED | ")
	require.Contains(t, md, "**Check `types` failed.** Ran `npm run lint`.")
	require.Contains(t, md, "src/a.ts(3,1): error TS2322: Type 'string' is not assignable.")
	require.NotContains(t, md, "Check `unit`", "a check that passed has no output section")
}

// A passing run with no checks renders exactly what it did before. A checks
// section that appears for a manifest with none would change every existing
// comment.
func TestChecks_NoChecksNoSection(t *testing.T) {
	t.Parallel()
	r := run(report.Workflow{Name: "checkout", Verdict: "pass"})
	require.NotContains(t, r.Markdown(), "| Check |")
}

// The checks section sits after the workflow table and before the invariants,
// so a reader sees what ran before what the data said.
func TestChecks_SectionOrder(t *testing.T) {
	t.Parallel()
	r := report.Run{
		Declared:   1,
		Workflows:  []report.Workflow{{Name: "checkout", Verdict: report.VerdictPass}},
		Checks:     []report.Check{passing("unit")},
		Invariants: []report.Invariant{{Name: "no-orphans", Held: true}},
	}
	md := r.Markdown()
	workflowAt := indexOf(md, "| `checkout` |")
	checkAt := indexOf(md, "| `unit` |")
	invariantAt := indexOf(md, "Data rule")
	require.NotEqual(t, -1, workflowAt)
	require.NotEqual(t, -1, checkAt)
	require.NotEqual(t, -1, invariantAt)
	require.Less(t, workflowAt, checkAt, "the workflow table comes first")
	require.Less(t, checkAt, invariantAt, "the checks come before the invariants")
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

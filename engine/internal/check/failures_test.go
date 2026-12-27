//go:build !windows

package check

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// printed is what a real test runner printed. Each file in testdata/output was
// recorded from a run of that runner with one or more broken tests, and the
// files ending in -none from a run that matched no test.
func printed(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "output", name+".txt"))
	require.NoError(t, err)
	return string(b)
}

// Every failing test is named with its own message, for each runner.
func TestFailures_NameTheTestAndItsMessage(t *testing.T) {
	for name, want := range map[string][]string{
		"spec": {
			"FAILED the first broken thing\n  AssertionError [ERR_ASSERTION]: first message",
			"FAILED a list keeps its order\n  AssertionError [ERR_ASSERTION]: Expected values",
			"FAILED the last broken thing\n  Error: last message",
		},
		"tap": {
			"FAILED the first broken thing\n  first message",
			"FAILED a list keeps its order\n  Expected values",
			"FAILED the last broken thing\n  last message",
		},
		"go":     {"FAILED TestTotal/with_tax\n  a_test.go:3: total is 2, want 3"},
		"jest":   {"FAILED cart › keeps the total\n  expect(received).toEqual(expected)"},
		"vitest": {"FAILED v/sum.vtest.ts > adds two numbers\n  AssertionError: expected 2 to be 3"},
		"pytest": {"FAILED test_cart.py::test_total - assert (1 + 1) == 3"},
		"cargo":  {"FAILED adds\n", "assertion `left == right` failed: the sum is wrong"},
	} {
		t.Run(name, func(t *testing.T) {
			got := failuresIn(printed(t, name))
			for _, w := range want {
				require.Contains(t, got, w)
			}
			require.NotContains(t, got, "FAILED ok")
			require.NotContains(t, got, "one passes")
			require.NotContains(t, got, "Console")
			require.NotContains(t, got, "node:internal", "a stack trace is not the message")
			require.LessOrEqual(t, len(got), failuresMaxBytes+20)
		})
	}
}

// Output that names no failing test gives nothing, so the reader gets the end of
// the output. ESLint's closing line looks like Node's and is the case to refuse.
func TestFailures_OtherToolsAreLeftToTheTail(t *testing.T) {
	for _, out := range []string{
		"",
		"/work/a.js\n  1:1  error  Unexpected var  no-var\n\n✖ 3 problems (3 errors, 0 warnings)\n",
		"src/a.ts(3,1): error TS2322: Type 'string' is not assignable to type 'number'.\n",
		"PASS j/cart.test.js\n  ● Console\n\n    console.log\n      noise\n",
		"not ok 4 - later # todo not written\n",
	} {
		require.Empty(t, failuresIn(out), "%q", out)
	}
}

// Several failures with long messages all keep their names. The messages give
// way first.
func TestFailures_SeveralKeepEveryName(t *testing.T) {
	var b strings.Builder
	for i := range 20 {
		fmt.Fprintf(&b, "--- FAIL: TestSeveral%02d (0.00s)\n%s", i, strings.Repeat("    a_test.go:1: a long line of the message\n", 30))
	}
	got := failuresIn(b.String())
	require.LessOrEqual(t, len(got), failuresMaxBytes)
	for i := range 20 {
		require.Contains(t, got, fmt.Sprintf("FAILED TestSeveral%02d\n  a_test.go:1:", i))
	}
	require.NotContains(t, got, "not shown")
}

// Names that do not fit even alone are counted.
func TestFailures_ManyAreCountedNotDropped(t *testing.T) {
	var b strings.Builder
	for i := range 200 {
		fmt.Fprintf(&b, "--- FAIL: Test%03d (0.00s)\n    a_test.go:1: broken\n", i)
	}
	got := failuresIn(b.String())
	require.LessOrEqual(t, len(got), failuresMaxBytes+50)
	shown := strings.Count(got, "FAILED ")
	require.Greater(t, shown, 100, "the names come before the messages")
	require.True(t, strings.HasSuffix(got, fmt.Sprintf("\n%d more failing tests are not shown", 200-shown)), got)
}

// The exact name is what the planted bugs are looked up by, so nothing that a
// runner adds or escapes may stay in it.
func TestFailures_TheNameIsExact(t *testing.T) {
	for out, want := range map[string]string{
		"✖ a (b) of c (12.5ms)\n":                                               "FAILED a (b) of c",
		`not ok 1 - issue \#12 and C:\\temp` + "\n":                             `FAILED issue #12 and C:\temp`,
		"        --- FAIL: TestA/b_c/d#01 (1.20s)\n":                            "FAILED TestA/b_c/d#01",
		"--- FAIL: TestP (0.00s)\npanic: boom\n\nx\n":                           "FAILED TestP\n  panic: boom",
		"panic: test timed out after 1s\n\trunning tests:\n\t\tTestHang (1s)\n": "FAILED TestHang",
	} {
		require.Equal(t, want, failuresIn(out), "%q", out)
	}
}

// Output past the bound of the capture may have named more tests, so the reader
// is told the list may not be whole.
func TestFailures_ATruncatedCaptureSaysSo(t *testing.T) {
	var o Output
	_, _ = o.Write([]byte("--- FAIL: TestEarly (0.00s)\n"))
	_, _ = o.Write([]byte(strings.Repeat("a line of log\n", 500_000)))
	got := failuresIn(o.String())
	require.Contains(t, got, "FAILED TestEarly")
	require.Contains(t, got, "more tests may have failed")
}

// A suite that dies before it names a test fails, and the report says that no
// test was named rather than leaving the reader to search for one.
func TestCheck_ASuiteThatDiesBeforeNamingATestSaysSo(t *testing.T) {
	crash := one(t, runner(t), shellSpec("unit-tests", "echo starting; exit 7", 0, time.Minute))
	require.Equal(t, VerdictFail, crash.Verdict)
	require.Equal(t, "exited 7, expected 0, and its output names no failing test", crash.Detail)

	killed := one(t, runner(t), shellSpec("unit-tests", "echo starting; kill -9 $$", 0, time.Minute))
	require.Equal(t, VerdictFail, killed.Verdict)
	require.Equal(t, "exited on a signal (killed) before it finished, and its output names no failing test", killed.Detail)

	// The status of a killed process is -1, which must not match anything.
	odd := one(t, runner(t), shellSpec("unit-tests", "kill -9 $$", -1, time.Minute))
	require.Equal(t, VerdictFail, odd.Verdict)

	lint := one(t, runner(t), shellSpec("lint", "exit 1", 0, time.Minute))
	require.Equal(t, "exited 1, expected 0", lint.Detail, "a linter has no tests to name")
}

// A suite that hangs after a failure still names it.
func TestCheck_ATimeoutNamesWhatHadFailed(t *testing.T) {
	res := one(t, runner(t), shellSpec("unit-tests", "echo '✖ adds (1ms)'; sleep 30", 0, time.Second))
	require.Equal(t, VerdictFail, res.Verdict)
	require.Contains(t, res.Detail, "timed out after 1s")
	require.Equal(t, "FAILED adds", res.Failures)
}

// One message longer than the whole room is cut and still carries its name.
func TestFailures_AHugeMessageKeepsItsName(t *testing.T) {
	got := failuresIn("--- FAIL: TestBig (0.00s)\n    a_test.go:1: " + strings.Repeat("é", 4000) + "\n")
	require.True(t, strings.HasPrefix(got, "FAILED TestBig\n  a_test.go:1: é"), got[:40])
	require.LessOrEqual(t, len(got), failuresMaxBytes)
}

// A go test run names the broken test long before its last lines. The excerpt
// drops the middle, so the names are read from the whole capture.
func TestCheck_AFailureInTheMiddleOfTheOutputIsNamed(t *testing.T) {
	script := `printf -- '--- FAIL: TestMiddle (0.00s)\n    a_test.go:9: token SECRET-VALUE-123 is wrong\n'
i=0; while [ $i -lt 2000 ]; do echo "ok  	x/pkg$i	0.1s"; i=$((i+1)); done; exit 1`
	r := runner(t)
	r.Redact = func(s string) string { return strings.ReplaceAll(s, "SECRET-VALUE-123", "[redacted]") }
	res := one(t, r, shellSpec("unit", "head -c 2000 /dev/zero | tr '\\0' x; echo; "+script, 0, time.Minute))
	require.Equal(t, VerdictFail, res.Verdict)
	require.NotContains(t, res.Output, "TestMiddle", "the excerpt is meant not to reach it")
	require.Equal(t, "FAILED TestMiddle\n  a_test.go:9: token [redacted] is wrong", res.Failures)
	require.Equal(t, "exited 1, expected 0", res.Detail, "the command's own text stays out of the detail")
}

// A runner that exits zero having run nothing has proven nothing.
func TestCheck_ASuiteThatRanNothingIsBlocked(t *testing.T) {
	for _, name := range []string{"spec-none", "tap-none", "go-none", "jest-none", "vitest-none", "cargo-none"} {
		t.Run(name, func(t *testing.T) {
			file, err := filepath.Abs(filepath.Join("testdata", "output", name+".txt"))
			require.NoError(t, err)
			res := one(t, runner(t), shellSpec("unit", "cat '"+file+"'", 0, time.Minute))
			require.Equal(t, VerdictBlocked, res.Verdict)
			require.Contains(t, res.Detail, "no test ran")
		})
	}
}

// One empty package beside one that ran tests is an ordinary passing run, and
// so is a command that prints no summary.
func TestCheck_ASuiteThatRanSomethingStillPasses(t *testing.T) {
	for _, out := range []string{
		"",
		"2 files checked\n",
		"ok  \tx/a\t0.1s\n?   \tx/b\t[no test files]\n",
		"# tests 0\n# skipped 0\n# tests 4\n# skipped 1\n",
		"ℹ tests 5\nℹ skipped 4\n",
		"test result: ok. 3 passed; 0 failed\ntest result: ok. 0 passed; 0 failed\n",
		"✔ helpers.test.ts (9ms)\n✔ adds (1ms)\nℹ tests 2\nℹ skipped 0\n",
	} {
		require.False(t, ranNoTests(out), "%q", out)
	}
	require.False(t, ranNoTests("========= 1 passed, 3 skipped in 0.02s =========\n"))
	require.False(t, ranNoTests("compiled 3 files in 0.2s\n"), "a build is not a test run")
	require.True(t, ranNoTests("============ 3 skipped in 0.01s ============\n"), "pytest with every test skipped")
	require.True(t, ranNoTests("2 skipped, 1 warning in 0.01s\n"), "pytest -q")
	require.True(t, ranNoTests("ℹ tests 5\nℹ skipped 5\n"), "every test skipped is nothing run")
}

// When the part of the output that was dropped cut a secret in two, neither half
// is recognised, so nothing of the output is shown, the failing tests included.
func TestCheck_FailuresAreWithheldWithTheRestOfTheOutput(t *testing.T) {
	r := runner(t)
	r.Redact = func(s string) string { return strings.ReplaceAll(s, "SECRET-VALUE", "[redacted]") }
	o := outcome{exitCode: 1, output: "--- FAIL: TestX (0.00s)\n    a_test.go:1: VALUE\n"}
	require.Contains(t, r.finish(Spec{Name: "unit"}, o, r.now()).Failures, "TestX")
	o.seam = "SECRET-VALUE"
	res := r.finish(Spec{Name: "unit"}, o, r.now())
	require.Empty(t, res.Failures)
	require.Contains(t, res.Output, "withheld")
}

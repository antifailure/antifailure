//go:build !windows

package check

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// sentinel is printed by the command under test. It must reach Output and must
// never reach Detail, because Detail is what MCP clients are handed.
const sentinel = "PRINTED-SENTINEL-12345"

// shellSpec runs a shell snippet as a host check. The snippet is the repository's
// own command text, so these tests stand in for a check that prints what it likes.
func shellSpec(name, script string, expect int, timeout time.Duration) Spec {
	return Spec{
		Name:       name,
		Command:    "sh",
		Args:       []string{"-c", script},
		Timeout:    timeout,
		ExpectExit: expect,
	}
}

// A failing check's Detail is the engine's reason and nothing the command
// printed. The output is kept, whole, in Output.
func TestDetail_FailingCheckDetailHoldsNoPrintedOutput(t *testing.T) {
	res := one(t, runner(t), shellSpec("unit", "echo "+sentinel+"; exit 3", 0, time.Minute))
	require.Equal(t, VerdictFail, res.Verdict)
	require.Equal(t, 3, res.ExitCode)
	require.Equal(t, "exited 3, expected 0", res.Detail)
	require.NotContains(t, res.Detail, sentinel)
	require.Contains(t, res.Output, sentinel)
}

// A timed out check says the command was stopped and carries no output, even
// when the command printed before it hung.
func TestDetail_TimeoutDetailHoldsNoPrintedOutput(t *testing.T) {
	res := one(t, runner(t), shellSpec("slow", "echo "+sentinel+"; sleep 30", 0, time.Second))
	require.Equal(t, VerdictFail, res.Verdict)
	require.Equal(t, "timed out after 1s; the command and everything it started were stopped", res.Detail)
	require.NotContains(t, res.Detail, sentinel)
	require.Contains(t, res.Output, sentinel)
}

// A check that could not start is blocked, and its reason is the whole Detail.
func TestDetail_BlockedDetailIsTheReasonOnly(t *testing.T) {
	spec := Spec{Name: "missing", Command: "af-no-such-binary-anywhere", Timeout: time.Minute}
	res := one(t, runner(t), spec)
	require.Equal(t, VerdictBlocked, res.Verdict)
	require.NotEmpty(t, res.Detail)
	require.NotContains(t, res.Detail, sentinel)
	require.False(t, strings.Contains(res.Detail, "\n"), "a blocked reason is one line")
}

// A passing check has neither Detail nor a reason, and its output is in Output.
func TestDetail_PassingCheckHasNoDetail(t *testing.T) {
	res := one(t, runner(t), shellSpec("ok", "echo "+sentinel, 0, time.Minute))
	require.Equal(t, VerdictPass, res.Verdict)
	require.Empty(t, res.Detail)
	require.Contains(t, res.Output, sentinel)
}

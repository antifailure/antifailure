package check

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The value is built here, so that no file of this repository holds it whole.
var madeUp = strings.Join([]string{"tok", "7f3a", "9c1e"}, "#")

func hidingRunner() *Runner {
	return &Runner{Redact: func(s string) string { return strings.ReplaceAll(s, madeUp, "[hidden]") }}
}

func finished(r *Runner, o outcome) Result {
	o.exitCode = 1
	return r.finish(Spec{Name: "tests", Command: "npm", Args: []string{"test"}}, o, time.Now())
}

// A value with something invisible inside was not recognised, and was whole
// again in the report once the invisible part was taken out.
func TestAValueSplitByWhatATerminalReadsIsRedacted(t *testing.T) {
	half := len(madeUp) / 2
	for name, inside := range map[string]string{
		"a colour":        "\x1b[31m",
		"another control": "\x1b[2K",
		"a link":          "\x1b]8;;https://example.test\x07",
		"a backspace":     "\x08",
		"a zero byte":     "\x00",
	} {
		t.Run(name, func(t *testing.T) {
			split := madeUp[:half] + inside + madeUp[half:]
			res := finished(hidingRunner(), outcome{output: "✖ signs in (1.2ms)\n  got " + split + "\n"})
			require.Contains(t, res.Failures, "FAILED signs in")
			require.Contains(t, res.Failures, "[hidden]")
			for _, shown := range []string{res.Failures, res.Output, res.Detail} {
				require.NotContains(t, plain(shown), madeUp)
			}
		})
	}
}

// TAP writes # as \#, so the value is not in the output, and is in the name.
func TestAValueInAnEscapedTestNameIsRedacted(t *testing.T) {
	name := strings.ReplaceAll(madeUp, "#", `\#`)
	res := finished(hidingRunner(), outcome{output: "not ok 1 - signs in with " + name + "\n"})
	require.Contains(t, res.Failures, "FAILED signs in with [hidden]")
	require.NotContains(t, res.Failures, madeUp)
}

// The middle of a long output is dropped, and a value can lie across the cut.
func TestAValueAcrossTheCutIsWithheldWithAColourInside(t *testing.T) {
	half := len(madeUp) / 2
	o := outcome{
		output: "✖ signs in (1.2ms)\n  got " + madeUp[:half] + "\n[... 9 bytes not kept ...]\n",
		seam:   madeUp[:half] + "\x1b[0m" + madeUp[half:],
	}
	res := finished(hidingRunner(), o)
	require.Empty(t, res.Failures)
	require.NotContains(t, res.Output, madeUp[:half])
}

// Lines are never joined, so a value printed over two of them stays apart.
func TestLinesOfAMessageAreNotJoined(t *testing.T) {
	half := len(madeUp) / 2
	res := finished(hidingRunner(), outcome{output: "✖ signs in (1.2ms)\n  got " + madeUp[:half] + "\n  " + madeUp[half:] + "\n"})
	require.NotContains(t, strings.ReplaceAll(res.Failures, "\n", ""), madeUp)
}

package report_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
)

// A check's output is whatever its command printed, and the report is posted as
// a pull request comment. Output that contains a fence, a link, a mention or an
// HTML tag must stay as text inside one fence that no line of the output can
// close, so none of it becomes Markdown in the comment.

const hostileOutput = "```\n[click](https://evil.example)\n@octocat\n<img src=x onerror=1>\n```"

// The output sits between an opening fence and a closing fence that are both
// longer than any backtick run in the output, and the output is the only thing
// between them.
func TestChecksFence_OutputSitsInsideOneLongerFence(t *testing.T) {
	t.Parallel()
	r := report.Run{
		Checks:   []report.Check{failing("lint", hostileOutput)},
		Findings: []report.Finding{checkFinding(report.LevelFail)},
	}
	md := r.Markdown()
	require.Contains(t, md, "````\n"+hostileOutput+"\n````\n",
		"the whole output is one block fenced with four backticks, one longer than the three inside it")

	// Every line of the output must fall between the two fence lines, so none of
	// them can be read as Markdown outside the block.
	start := strings.Index(md, "````\n"+hostileOutput)
	require.GreaterOrEqual(t, start, 0)
	inside := md[start+len("````\n") : start+len("````\n")+len(hostileOutput)]
	require.Equal(t, hostileOutput, inside)
	require.Equal(t, "````", md[start+len("````\n")+len(hostileOutput)+1:start+len("````\n")+len(hostileOutput)+1+4])
}

// Output with no backticks keeps the three-backtick fence it always had, so an
// ordinary comment does not change shape.
func TestChecksFence_PlainOutputKeepsTheThreeBacktickFence(t *testing.T) {
	t.Parallel()
	r := report.Run{
		Checks:   []report.Check{failing("types", "src/a.ts(3,1): error TS2322")},
		Findings: []report.Finding{checkFinding(report.LevelFail)},
	}
	require.Contains(t, r.Markdown(), "```\nsrc/a.ts(3,1): error TS2322\n```\n")
}

// A check name that holds backticks is a code span one backtick longer than the
// longest run, so the name cannot end the span early.
func TestChecksFence_ANameWithBackticksStaysInItsCodeSpan(t *testing.T) {
	t.Parallel()
	c := failing("lint`x`", "boom")
	r := report.Run{Checks: []report.Check{passing("unit"), c}, Findings: []report.Finding{checkFinding(report.LevelFail)}}
	md := r.Markdown()
	require.Contains(t, md, "| `` lint`x` `` | FAILED |", "the table cell is a span two backticks long around the name, padded because the name ends with a backtick")
	require.Contains(t, md, "**Check `` lint`x` `` failed.**")
}

// A name that starts with a backtick is padded inside its span, or the edge
// backtick would join the delimiter into a run that closes nothing.
func TestChecksFence_ANameStartingWithABacktickIsPadded(t *testing.T) {
	t.Parallel()
	c := failing("`tool", "boom")
	r := report.Run{Checks: []report.Check{c}, Findings: []report.Finding{checkFinding(report.LevelFail)}}
	require.Contains(t, r.Markdown(), "| `` `tool `` | FAILED |")
}

// The command is quoted the same way, so a backtick in the command cannot end
// the span and bring the text after it into the comment.
func TestChecksFence_ACommandWithBackticksCannotEscapeItsSpan(t *testing.T) {
	t.Parallel()
	c := failing("lint", "boom")
	c.Command = "echo `[click](https://evil.example)`"
	r := report.Run{Checks: []report.Check{c}, Findings: []report.Finding{checkFinding(report.LevelFail)}}
	md := r.Markdown()
	require.Contains(t, md, "Ran `` echo `[click](https://evil.example)` ``.",
		"the command is inside a two-backtick span, padded because it ends with a backtick")
	require.NotContains(t, md, "Ran `echo `", "a single-backtick span would have closed at the inner backtick")
}

// A check whose output is capped still fences the text that is printed, so the
// fence is sized from what the reader sees and not from what was cut away.
func TestChecksFence_TheFenceIsSizedFromTheCappedOutput(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("x", 2500) + "\n````\n" + strings.Repeat("y", 10)
	r := report.Run{Checks: []report.Check{failing("lint", long)}, Findings: []report.Finding{checkFinding(report.LevelFail)}}
	md := r.Markdown()
	// The cut lands before the four-backtick line, so the output has no run of
	// backticks at all and the fence stays at three.
	require.Contains(t, md, "```\n"+strings.Repeat("x", 1999)+"…\n```\n")
	require.NotContains(t, md, "````")
}

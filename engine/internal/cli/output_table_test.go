package cli

import (
	"bytes"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const tableReason = "Stripe credential: environment calls to it are blocked, so the application gets no key"

func renderTable(width int, cols []Column, rows [][]string) string {
	var buf bytes.Buffer
	o := &Output{Out: &buf, Format: FormatText, Width: width}
	o.Table(cols, rows)
	return buf.String()
}

// A Prose cell too wide for the terminal carries on under itself, inside its
// own column, with every word kept, and the next row still starts in the first
// column with its other cells where the heading says they are.
func TestTable_AProseCellWrapsInsideItsColumnAndKeepsEveryWord(t *testing.T) {
	t.Parallel()
	got := renderTable(80, []Column{Col("NAME"), Col("WHAT"), Prose("WHY")}, [][]string{
		{"STRIPE_SECRET_KEY", "left unset", tableReason},
		{"DATABASE_URL", "supplied by the environment", "the database block supplies it"},
	})
	lines := strings.Split(strings.TrimRight(got, "\n"), "\n")
	header := lines[0]
	whatAt, whyAt := strings.Index(header, "WHAT"), strings.Index(header, "WHY")

	require.NotContains(t, got, "...", "a Prose cell was cut short:\n%s", got)
	var why []string
	next := -1
	for i, line := range lines[1:] {
		require.LessOrEqual(t, cells(line), 80, "a line overran the width:\n%s", got)
		if i > 0 && strings.TrimSpace(line[:whyAt]) != "" {
			next = i + 1
			break
		}
		why = append(why, line[whyAt:])
		if i > 0 {
			require.Equal(t, strings.Repeat(" ", whyAt), line[:whyAt],
				"a continuation line is not indented to its column:\n%s", got)
		}
	}
	require.Greater(t, len(why), 1, "the reason did not wrap at eighty columns:\n%s", got)
	require.Equal(t, tableReason, strings.Join(why, " "), "the reason lost words:\n%s", got)

	require.Positive(t, next, "the second row is missing:\n%s", got)
	require.True(t, strings.HasPrefix(lines[next], "  DATABASE_URL "), "the second row does not start in the first column:\n%s", got)
	require.Equal(t, "supplied by the environment", strings.TrimSpace(lines[next][whatAt:whyAt]),
		"the second row's WHAT is not under its heading:\n%s", got)
	require.Equal(t, "the database block supplies it", lines[next][whyAt:],
		"the second row's WHY is not under its heading:\n%s", got)
}

// Wide enough, a Prose cell is one line, exactly as before.
func TestTable_AProseCellThatFitsIsOneLine(t *testing.T) {
	t.Parallel()
	got := renderTable(200, []Column{Col("NAME"), Prose("WHY")}, [][]string{{"STRIPE_SECRET_KEY", tableReason}})
	require.Equal(t, "  NAME               WHY\n  STRIPE_SECRET_KEY  "+tableReason+"\n", got)
}

// No word is broken or pushed into the next column: a Prose column is never
// narrower than its widest word.
func TestTable_AProseColumnIsNeverNarrowerThanItsWidestWord(t *testing.T) {
	t.Parallel()
	url := "https://antifailure.dev/docs/reference/egress-modes"
	got := renderTable(80, []Column{Col("NAME"), Prose("WHY"), Col("MODE")}, [][]string{
		{"STRIPE_SECRET_KEY", "the rule is explained at " + url + " in full", "block"},
	})
	require.Contains(t, got, url, "the address was broken:\n%s", got)
	header := strings.Split(got, "\n")[0]
	modeAt := strings.Index(header, "MODE")
	for _, line := range strings.Split(strings.TrimRight(got, "\n"), "\n")[1:] {
		if len(line) > modeAt {
			require.Equal(t, byte(' '), line[modeAt-1], "a word ran into the MODE column:\n%s", got)
		}
	}
}

// A Flex column still loses its tail, for the hash or command a Prose column
// is not for.
func TestTable_AFlexCellIsStillCutShort(t *testing.T) {
	t.Parallel()
	got := renderTable(40, []Column{Col("NAME"), Flex("COMMAND")}, [][]string{
		{"app", "/usr/local/bin/api --listen 0.0.0.0:3000 --workers 4"},
	})
	require.Contains(t, got, "...", "a Flex cell was not truncated:\n%s", got)
	require.Len(t, strings.Split(strings.TrimRight(got, "\n"), "\n"), 2, "a Flex cell wrapped:\n%s", got)
}

// When even the Prose floor leaves no room, the rows stack as labelled
// blocks, the same fallback every table has.
func TestTable_AProseColumnThatCannotFitStacks(t *testing.T) {
	t.Parallel()
	got := renderTable(40, []Column{Col("NAME"), Col("WHAT"), Prose("WHY")}, [][]string{
		{"STRIPE_SECRET_KEY", "supplied by the environment", tableReason},
	})
	require.True(t, strings.HasPrefix(got, "  STRIPE_SECRET_KEY\n"), "the row did not stack:\n%s", got)
	require.Contains(t, strings.Join(strings.Fields(got), " "), "WHY "+tableReason,
		"the stacked reason lost words:\n%s", got)
}

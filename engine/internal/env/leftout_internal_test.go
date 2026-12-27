package env

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func aRunWith(notes []string) string {
	return report.Run{Workflows: []report.Workflow{{Name: "x", Verdict: report.VerdictPass}}, Declared: 1, Notes: notes}.Markdown()
}

// Each is said on one line and leaves a healthy change ready.
func TestWhatIsLeftOutOnPurposeIsSaidAndHoldsNothing(t *testing.T) {
	r := redact.New()
	r.Register("hunter2-hunter2")
	o := &Orchestrator{opts: Options{Redactor: r}}
	require.Nil(t, o.LeftOutNotes(), "nobody has read a change")
	o.change = &extent{}
	require.Nil(t, o.LeftOutNotes())
	o.change = &extent{
		leftOut:  []string{"a_test.go", "hunter2-hunter2_test.go", "c_test.go", "d_test.go", "e_test.go", "f_test.go", "g_test.go"},
		links:    []string{"bin/run.sh to server/app.py"},
		accepted: []string{"vendor/part"},
	}
	notes := o.LeftOutNotes()
	require.Len(t, notes, 3)
	require.Contains(t, aRunWith(nil), "eady to merge", "the control")
	got := aRunWith(notes)
	require.NotContains(t, got, "Could not tell")
	require.NotContains(t, got, "hunter2")
	for _, name := range []string{"a_test.go", "c_test.go", "d_test.go", "e_test.go", "f_test.go", "g_test.go"} {
		require.Contains(t, notes[0], name)
	}
	require.Contains(t, notes[1], "bin/run.sh to server/app.py")
	require.Contains(t, notes[2], "vendor/part")
}

// A secret that begins in one name and ends in another would take the names
// between them out of the line.
func TestANameCannotTakeAnotherOutOfTheLine(t *testing.T) {
	o := &Orchestrator{opts: Options{Redactor: redact.New()}, change: &extent{leftOut: []string{
		"-----BEGIN PRIVATE KEY-----_test.go", "between_test.go", "-----END PRIVATE KEY-----_test.go"}}}
	require.Contains(t, o.LeftOutNotes()[0], "between_test.go")
}

// So many that a comment on GitHub has no room for them are not named, and what
// has no name holds the change.
func TestMoreFilesThanTheReportNamesHoldTheChange(t *testing.T) {
	names := make([]string, change.MaxNames+1)
	for i := range names {
		names[i] = fmt.Sprintf("web/data%03d/in/a/folder/with/a/long/name/that/fills/the/line.x", i)
	}
	for name, of := range map[string]func([]string) extent{
		"tests":      func(n []string) extent { return extent{leftOut: n} },
		"links":      func(n []string) extent { return extent{links: n} },
		"submodules": func(n []string) extent { return extent{accepted: n} },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			o := &Orchestrator{opts: Options{Redactor: redact.New()}}
			e := of(names[:change.MaxNames])
			o.change = &e
			notes := o.LeftOutNotes()
			require.Len(t, notes, 1)
			got := aRunWith(notes)
			require.Equal(t, 200, strings.Count(got, "web/data"), "the report itself names each")
			require.Contains(t, got, names[change.MaxNames-1])
			require.NotContains(t, got, "Could not tell")

			e = of(names)
			notes = o.LeftOutNotes()
			require.Len(t, notes, 1)
			got = aRunWith(notes)
			require.Equal(t, 200, strings.Count(got, "web/data"))
			require.Contains(t, got, "and 1 more")
			require.Contains(t, got, "Could not tell")
		})
	}
}

// What could not be read is held however it is said, so the lines may end.
func TestTheFilesThatCouldNotBeReadAreCountedPastAHundred(t *testing.T) {
	files := make([]UnreadFile, maxUnread+2)
	for i := range files {
		files[i] = UnreadFile{Path: fmt.Sprintf("web/data%03d.x", i), Why: "why"}
	}
	same := func(s string) string { return s }
	require.Len(t, Unfinished(same, files[:maxUnread]), maxUnread)
	got := Unfinished(same, files)
	require.Len(t, got, maxUnread+1)
	require.Equal(t, report.Unfinished{Check: "What this change does in 2 more files was not read by any check"}, got[maxUnread])
}

// A review without a report says the same, and a change nobody could read is not
// one of which everything was read.
func TestTheLinesForAReviewWithoutAReport(t *testing.T) {
	c := based(t, nil)
	c.write("run.sh", "one\x00\n")
	c.write("x_test.go", "package x\n")
	c.commit()
	o := c.orchestrator()
	notes, err := o.NotReadNotes(context.Background(), "")
	require.NoError(t, err)
	require.Equal(t, []string{
		"What this change does in run.sh was not read by any check: " + notText,
		"not read by the code review, because the name says test: x_test.go",
	}, notes)

	o = &Orchestrator{opts: Options{Root: t.TempDir(), Manifest: &schema.Manifest{}, Redactor: redact.New(), Getenv: func(string) string { return "" }}}
	_, err = o.NotReadNotes(context.Background(), "")
	require.Error(t, err)
}

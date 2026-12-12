package cli

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/phasetime"
)

// af up exits 0 with a finished environment, and a script reading its JSON
// should find the phases there every time. The field is always an array, the
// same promise the degraded list makes, so a run where no phase ran still
// carries "phases":[] rather than null or nothing at all.
func TestUpJSONAlwaysCarriesThePhases(t *testing.T) {
	out, err := json.Marshal(UpJSON{EnvID: "e", Phases: phasesOrEmpty(nil)})
	require.NoError(t, err)
	require.Contains(t, string(out), `"phases":[]`)

	out, err = json.Marshal(UpJSON{EnvID: "e", Phases: phasesOrEmpty([]phasetime.Timing{
		{Phase: "policy", Start: 0, Seconds: 0.2},
		{Phase: "build", Start: 0.2, Seconds: 3.1, Detail: "2 built, 1 cached"},
	})})
	require.NoError(t, err)
	require.Contains(t, string(out), `"phases":[{"phase":"policy","start":0,"seconds":0.2},`+
		`{"phase":"build","start":0.2,"seconds":3.1,"detail":"2 built, 1 cached"}]`)
}

// The text form names the section and indents every table line by two spaces,
// so it sits with the services table above it. The table itself is checked
// against phasetime.Table so this test does not restate column widths.
func TestRenderPhasesPrintsTheLabelAndIndentedTable(t *testing.T) {
	phases := []phasetime.Timing{
		{Phase: "secrets", Start: 0, Seconds: 0.4},
		{Phase: "start", Start: 0.4, Seconds: 9.6, Failed: true},
	}

	var buf bytes.Buffer
	e := &Env{Out: &Output{Out: &buf, Format: FormatText, Width: 100}}
	renderPhases(e, phases)

	want := "\n  Where the time went\n"
	for _, line := range strings.Split(strings.TrimRight(phasetime.Table(phases), "\n"), "\n") {
		want += "  " + line + "\n"
	}
	require.Equal(t, want, buf.String())
	require.Contains(t, buf.String(), "start (failed)")
}

// Nothing is printed for a run that recorded no phases, so the text form does
// not gain an empty heading when there is nothing to show.
func TestRenderPhasesPrintsNothingWithoutPhases(t *testing.T) {
	var buf bytes.Buffer
	e := &Env{Out: &Output{Out: &buf, Format: FormatText, Width: 100}}
	renderPhases(e, nil)
	require.Empty(t, buf.String())
}

// Machine output stays machine output: in JSON mode the table is suppressed by
// the output layer, so a failed run piped into jq never gets prose in it.
func TestRenderPhasesIsSilentInJSONMode(t *testing.T) {
	var buf bytes.Buffer
	e := &Env{Out: &Output{Out: &buf, Format: FormatJSON, Width: 100}}
	renderPhases(e, []phasetime.Timing{{Phase: "policy", Seconds: 0.1, Failed: true}})
	require.Empty(t, buf.String())
}

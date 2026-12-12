package cli

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// mergePhases places a sub command's phases on af ci's timeline. The prefix
// says which command a phase came from, and the offset is where that command
// began, so the sub phase starts at offset plus its own start.
func TestMergePhasesPrefixesAndMovesEachStart(t *testing.T) {
	rec := phasetime.New(clock.NewFake(time.Unix(0, 0)), nil)
	mergePhases(rec, 10, "up/", []phasetime.Timing{
		{Phase: "database", Start: 1.5, Seconds: 2},
		{Phase: "build", Start: 0, Seconds: 3.25, Failed: true, Detail: "3 built"},
	})

	require.Equal(t, []phasetime.Timing{
		{Phase: "up/build", Start: 10, Seconds: 3.25, Failed: true, Detail: "3 built"},
		{Phase: "up/database", Start: 11.5, Seconds: 2},
	}, rec.Timings())
}

// Merging is bookkeeping only. The command already reported these phases while
// it ran, so merging must not put a second copy on the event stream.
func TestMergePhasesEmitsNothing(t *testing.T) {
	emitted := 0
	rec := phasetime.New(clock.NewFake(time.Unix(0, 0)), func(phasetime.Event) { emitted++ })
	mergePhases(rec, 4, "agents/", []phasetime.Timing{{Phase: "status", Seconds: 1}})
	require.Equal(t, 0, emitted)
}

func TestMergePhasesWithNoPhasesIsANoop(t *testing.T) {
	rec := phasetime.New(clock.NewFake(time.Unix(0, 0)), nil)
	mergePhases(rec, 4, "up/", nil)
	require.Empty(t, rec.Timings())
}

// Only af ci's own phases are reported as its own. A name with a slash came
// from a command and is already on the stream.
func TestTopLevelPhasesDropsMergedSubPhases(t *testing.T) {
	got := topLevelPhases([]phasetime.Timing{
		{Phase: "up", Start: 0, Seconds: 5},
		{Phase: "up/policy", Start: 0, Seconds: 1},
		{Phase: "agents", Start: 5, Seconds: 9},
		{Phase: "agents/status", Start: 5, Seconds: 1},
	})
	require.Equal(t, []phasetime.Timing{
		{Phase: "up", Start: 0, Seconds: 5},
		{Phase: "agents", Start: 5, Seconds: 9},
	}, got)
}

// The phases key is always present on the test command's JSON, as an array,
// so a consumer never has to tell an absent key from an empty run.
func TestTestJSONMarshalsEmptyPhasesAsArray(t *testing.T) {
	body, err := json.Marshal(TestJSON{Phases: phasesOrEmpty(nil)})
	require.NoError(t, err)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(body, &decoded))
	require.Equal(t, []any{}, decoded["phases"])
}

// The ci report carries its phases under "phases" when there are some, and
// leaves the key out when there are none, the same as every other optional
// list in the report.
func TestReportJSONCarriesPhasesWhenPresent(t *testing.T) {
	withPhases := writeJSONReport(t, report.Run{
		Phases: []phasetime.Timing{{Phase: "up", Seconds: 4.2, Failed: true}},
	})
	phases, ok := withPhases["phases"].([]any)
	require.True(t, ok, "phases is not a list: %#v", withPhases["phases"])
	require.Len(t, phases, 1)
	first := phases[0].(map[string]any)
	require.Equal(t, "up", first["phase"])
	require.Equal(t, true, first["failed"])

	none := writeJSONReport(t, report.Run{Environment: "af-empty"})
	require.NotContains(t, none, "phases")
}

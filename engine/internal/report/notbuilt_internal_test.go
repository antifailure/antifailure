package report

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
)

// Nobody looked at a change to a service that runs a published image, so a
// report that says so does not say ready to merge.
func TestAServiceNotBuiltFromTheChangeStopsReady(t *testing.T) {
	t.Parallel()
	const said = "not checked, because these services run a published image that this repository makes or may make: "
	src, err := os.ReadFile("../env/notbuilt.go")
	require.NoError(t, err)
	require.Contains(t, string(src), said, "this is no longer what the engine writes")

	run := Run{Declared: 1, Workflows: []Workflow{{Name: "login", Verdict: VerdictPass}}}
	require.Equal(t, ready, run.readiness(), "the run is good without the note, or this proves nothing")
	run.Notes = []string{said + "mail (acme/mail:1)"}
	require.Equal(t, couldNotTell, run.readiness())
}

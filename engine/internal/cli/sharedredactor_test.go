package cli

import (
	"io"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The orchestrator is where a secret becomes known and the command is where the
// report is written. They had a redactor each, so what one learned the other
// never removed.
func TestTheOrchestratorAndTheReportShareOneRedactor(t *testing.T) {
	e := withRedactor()
	e.Out = &Output{Out: io.Discard, Err: io.Discard, Format: FormatText}
	o, _, err := orchestratorWithManifest2(e, lifecycleOptions{
		branch: "feature/x", root: t.TempDir(), manifest: &schema.Manifest{Name: "app"},
	})
	require.NoError(t, err)

	held := reflect.ValueOf(o).Elem().FieldByName("opts").FieldByName("Redactor")
	require.Equal(t, reflect.ValueOf(e.Redactor).Pointer(), held.Pointer(),
		"a secret the environment resolves has to be one the report removes")

	e.Redactor = nil
	_, _, err = orchestratorWithManifest2(e, lifecycleOptions{
		branch: "feature/x", root: t.TempDir(), manifest: &schema.Manifest{Name: "app"},
	})
	require.NoError(t, err)
}

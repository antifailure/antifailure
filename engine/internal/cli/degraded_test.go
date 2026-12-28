package cli

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// af up exits 0 when the personas cannot be made, so the machine readable form
// has to say it: the field is always an array, never null, never absent.
func TestUpJSONAlwaysCarriesTheDegradedList(t *testing.T) {
	out, err := json.Marshal(UpJSON{EnvID: "e", Degraded: degradedOrEmpty(testEnv(), nil)})
	require.NoError(t, err)
	require.Contains(t, string(out), `"degraded":[]`)

	out, err = json.Marshal(UpJSON{EnvID: "e", Degraded: degradedOrEmpty(testEnv(), []string{"the personas could not be created"})})
	require.NoError(t, err)
	require.Contains(t, string(out), `"degraded":["the personas could not be created"]`)
}

// A database that others can open stays open when af up fails later on.
func TestAFailedUpSaysWhatElseIsWrong(t *testing.T) {
	const open = "the database is open"
	var text bytes.Buffer
	failed := aferrors.Coded(aferrors.AFDB002, "host", "db")
	err := withDegraded(checkEnv(t, &text), []string{open}, failed)
	require.Contains(t, text.String(), "Degraded "+open)
	doc := ErrorDocument(err)
	require.Equal(t, []string{open}, doc.Degraded)
	require.Equal(t, "AF-DB-002", doc.Code)
	require.Equal(t, aferrors.ExitCodeOf(failed), aferrors.ExitCodeOf(err))
	require.Same(t, failed, withDegraded(checkEnv(t, &text), nil, failed))
}

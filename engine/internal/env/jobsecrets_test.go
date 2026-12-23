package env

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

// The runner keeps these values out of what it sends to a model, and it can
// only do that for values it is told.
func TestRunnerDocument_CarriesTheValuesThatAreKeptBack(t *testing.T) {
	const secret = "made-up-registered-value"
	red := redact.New()
	require.True(t, red.Register(secret))
	o := &Orchestrator{opts: Options{Redactor: red}}

	read := func(job jobDocument) []string {
		body, err := o.runnerDocument(job)
		require.NoError(t, err)
		var doc struct {
			Secrets []string `json:"secrets"`
		}
		require.NoError(t, json.Unmarshal(body, &doc))
		return doc.Secrets
	}
	require.Contains(t, read(jobDocument{Workflows: []workflowDoc{{Name: "w"}}}), secret)
	require.Contains(t, read(jobDocument{Terminal: []terminalDoc{{Name: "t"}}}), secret)
	require.Empty(t, read(jobDocument{Goals: []goalDoc{{Name: "g"}}}),
		"an exploration asks no model, so it is not handed the values")
}

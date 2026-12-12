package env_test

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/invariant"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

// The translation from what the statements said into what the report and the
// JSON output carry. Pure, so it runs without Docker.

func TestInvariantResults_CarriesThePollingFactsAcrossTheBoundary(t *testing.T) {
	out := env.InvariantResults(invariant.Summary{Results: []invariant.Result{{
		Name: "jobs-finish", Held: true, Attempts: 3, Waited: 2430 * time.Millisecond,
	}, {
		Name: "stuck", Rows: [][]string{{"7"}}, Attempts: 31, Waited: 30 * time.Second, TimedOut: true,
	}}}, nil)

	require.Len(t, out, 2)
	require.Equal(t, 3, out[0].Attempts)
	require.Equal(t, int64(2430), out[0].WaitedMs)
	require.False(t, out[0].TimedOut)
	require.Equal(t, 2430*time.Millisecond, out[0].Waited())

	require.Equal(t, 31, out[1].Attempts)
	require.Equal(t, int64(30000), out[1].WaitedMs)
	require.True(t, out[1].TimedOut)
	require.True(t, out[1].Violated())
}

// An invariant that was never polled serializes exactly as it did before the
// polling fields existed: none of the three keys appears in the JSON.
func TestInvariantResults_AnUnpolledInvariantSerializesWithNoPollingKeys(t *testing.T) {
	out := env.InvariantResults(invariant.Summary{Results: []invariant.Result{{
		Name: "no-orphan-orders", Held: true, Duration: 12 * time.Millisecond,
	}}}, nil)

	raw, err := json.Marshal(out[0])
	require.NoError(t, err)
	require.JSONEq(t, `{"name":"no-orphan-orders","held":true,"durationMs":12}`, string(raw))
}

// A polled invariant that could not be checked keeps its error and says how
// many checks it made, so the JSON reader can tell a single failed look from a
// check that was retried for the whole timeout.
func TestInvariantResults_APolledErrorKeepsItsErrorAndItsChecks(t *testing.T) {
	out := env.InvariantResults(invariant.Summary{Results: []invariant.Result{{
		Name: "jobs-finish", Err: errors.New("the database went away"), Attempts: 4,
	}}}, redact.New())

	require.Equal(t, 4, out[0].Attempts)
	require.Equal(t, "the database went away", out[0].Error)
	require.False(t, out[0].Violated())
}

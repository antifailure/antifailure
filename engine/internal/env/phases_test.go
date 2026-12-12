package env_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/pkg/extension"
)

// TestPhases_RefusalEmitsPhaseEvents verifies that a policy refusal produces
// phase.started and phase.finished events for the "policy" phase, with the
// finished event carrying failed=true and the command field set to "af up".
// The started event must precede the finished event by sequence number.
func TestPhases_RefusalEmitsPhaseEvents(t *testing.T) {
	registry := extension.NewRegistry()
	registry.AddPolicy(&refusingHook{err: errors.New("refused by the test")})

	o := newOrchestrator(t, registry)
	sink := events.NewMemorySink(64)
	o.AddSink(sink)

	_, err := o.Up(context.Background())
	require.Error(t, err)

	// Find phase.started and phase.finished for "policy"
	var started, finished events.Event
	for _, e := range sink.Events() {
		if e.Type == events.PhaseStarted && e.Data["phase"] == "policy" {
			started = e
		}
		if e.Type == events.PhaseFinished && e.Data["phase"] == "policy" {
			finished = e
		}
	}

	require.NotEqual(t, events.Event{}, started, "phase.started for policy should be emitted")
	require.NotEqual(t, events.Event{}, finished, "phase.finished for policy should be emitted")

	// Check fields on started
	require.Equal(t, "af up", started.Data["command"])
	require.Equal(t, "policy", started.Data["phase"])
	require.Contains(t, started.Data, "start")
	require.NotZero(t, started.Seq, "started should have a sequence number")

	// Check fields on finished
	require.Equal(t, "af up", finished.Data["command"])
	require.Equal(t, "policy", finished.Data["phase"])
	require.Equal(t, true, finished.Data["failed"], "finished should have failed=true")
	require.Contains(t, finished.Data, "seconds")
	require.NotContains(t, finished.Data, "detail", "detail should not be present when empty")

	// Started precedes finished by seq
	require.Less(t, started.Seq, finished.Seq, "phase.started must precede phase.finished by seq")
}

// TestPhases_ResultContainsFailedPolicyPhase verifies that when Up fails due
// to a refusing policy hook, the returned Result (which is non-nil on failure
// after the session opens) contains exactly one timing named "policy" with
// Failed=true, and no phase named "database" because nothing after the
// refusal ran.
func TestPhases_ResultContainsFailedPolicyPhase(t *testing.T) {
	registry := extension.NewRegistry()
	registry.AddPolicy(&refusingHook{err: errors.New("refused by the test")})

	o := newOrchestrator(t, registry)
	res, err := o.Up(context.Background())
	require.Error(t, err)
	require.NotNil(t, res, "result should be non-nil after session opens")

	// Check phases in result
	require.Len(t, res.Phases, 1, "only the policy phase should have run")
	require.Equal(t, "policy", res.Phases[0].Phase)
	require.True(t, res.Phases[0].Failed, "policy phase should be marked failed")
	require.Equal(t, "", res.Phases[0].Detail)

	// No database phase should exist
	for _, tmg := range res.Phases {
		require.NotEqual(t, "database", tmg.Phase, "database phase should not exist when policy refused")
	}
}

// TestPhases_AllPhaseEventsCarryEnvID verifies that every phase.* event
// carries the environment identifier (Env field equals o.EnvID()).
func TestPhases_AllPhaseEventsCarryEnvID(t *testing.T) {
	registry := extension.NewRegistry()
	registry.AddPolicy(&refusingHook{err: errors.New("refused by the test")})

	o := newOrchestrator(t, registry)
	sink := events.NewMemorySink(64)
	o.AddSink(sink)

	_, _ = o.Up(context.Background())

	envID := o.EnvID()
	for _, e := range sink.Events() {
		if e.Type == events.PhaseStarted || e.Type == events.PhaseFinished {
			require.Equal(t, envID, e.Env, "phase event %s should carry env=%s", e.Type, envID)
		}
	}
}

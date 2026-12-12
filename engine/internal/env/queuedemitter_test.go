package env

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/phasetime"
)

// TestQueuedEmitter pins the three orderings a phase sink can meet. Phases
// begin before the reporting session exists, so their events are held; once
// the session opens they must reach it in the order they happened. Events
// after the open pass straight through. A session that cannot open is opened
// with a nil target, and the events must be dropped without a panic.
func TestQueuedEmitter(t *testing.T) {
	cases := []struct {
		name      string
		before    []string
		nilTarget bool
		after     []string
		want      []string
	}{
		{
			name:   "held events flush in order when the session opens",
			before: []string{"status", "personas"},
			after:  []string{"agents"},
			want:   []string{"status", "personas", "agents"},
		},
		{
			name:  "events after the open pass straight through",
			after: []string{"evidence"},
			want:  []string{"evidence"},
		},
		{
			name:      "a nil target drops the held and the later events",
			before:    []string{"status"},
			nilTarget: true,
			after:     []string{"agents"},
			want:      nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var q queuedEmitter
			for _, p := range tc.before {
				q.emit(phasetime.Event{Kind: "started", Phase: p})
			}

			var got []string
			var target func(phasetime.Event)
			if !tc.nilTarget {
				target = func(e phasetime.Event) { got = append(got, e.Phase) }
			}
			require.NotPanics(t, func() { q.setTarget(target) })

			for _, p := range tc.after {
				q.emit(phasetime.Event{Kind: "started", Phase: p})
			}
			require.Equal(t, tc.want, got)
		})
	}
}

// The held events are delivered once. A second open must not replay them,
// because a replay would show the dashboard the same phases twice.
func TestQueuedEmitterDoesNotReplayOnSecondOpen(t *testing.T) {
	var q queuedEmitter
	q.emit(phasetime.Event{Kind: "started", Phase: "status"})

	var first, second []string
	q.setTarget(func(e phasetime.Event) { first = append(first, e.Phase) })
	q.setTarget(func(e phasetime.Event) { second = append(second, e.Phase) })
	q.emit(phasetime.Event{Kind: "started", Phase: "agents"})

	require.Equal(t, []string{"status"}, first)
	require.Equal(t, []string{"agents"}, second)
}

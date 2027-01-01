package check

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFollowOutbox(t *testing.T) {
	for _, tc := range []struct {
		name, verdict string
		states        []Outbox
		commands      int
	}{
		{"already delivered", VerdictPass, []Outbox{{37, 0, 1}}, 0},
		{"waiting", VerdictPass, []Outbox{{37, 1, 0}, {37, 0, 1}}, 1},
		{"duplicate after retry", VerdictFail, []Outbox{{37, 2, 0}, {37, 1, 1}, {37, 0, 2}}, 2},
		{"idempotent", VerdictPass, []Outbox{{37, 2, 0}, {37, 1, 1}, {37, 0, 1}}, 2},
		{"different order", VerdictFail, []Outbox{{37, 1, 0}, {38, 0, 1}}, 1},
		{"stalled", VerdictBlocked, []Outbox{{37, 1, 0}, {37, 1, 0}}, 1},
		{"unavailable", VerdictBlocked, []Outbox{{}}, 0},
		{"lost", VerdictFail, []Outbox{{37, 0, 0}}, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &recordingService{}
			states := tc.states
			r := Runner{Service: service, ReadOutbox: func(context.Context) (Outbox, error) {
				current := states[0]
				states = states[1:]
				return current, nil
			}}
			s := Spec{Name: "notifications", Service: "web", Command: "worker", Args: []string{"--af-follow-outbox", "--af-journey-v1"}, Timeout: time.Minute}
			got := r.Run(t.Context(), []Spec{s})[0]
			require.Equal(t, tc.verdict, got.Verdict)
			require.Len(t, service.argv, tc.commands)
			for _, args := range service.argv {
				require.Equal(t, []string{"worker", "deliver", "37"}, args)
			}
			require.NotContains(t, got.Detail, "slot=37")
		})
	}
}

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
		{"already delivered", VerdictPass, []Outbox{{Slot: 37, Pending: 0, Delivered: 1}}, 0},
		{"waiting", VerdictPass, []Outbox{{Slot: 37, Pending: 1, Delivered: 0}, {Slot: 37, Pending: 0, Delivered: 1}}, 1},
		{"duplicate after retry", VerdictFail, []Outbox{{Slot: 37, Pending: 2, Delivered: 0}, {Slot: 37, Pending: 1, Delivered: 1}, {Slot: 37, Pending: 0, Delivered: 2}}, 2},
		{"idempotent", VerdictPass, []Outbox{{Slot: 37, Pending: 2, Delivered: 0}, {Slot: 37, Pending: 1, Delivered: 1}, {Slot: 37, Pending: 0, Delivered: 1}}, 2},
		{"different order", VerdictFail, []Outbox{{Slot: 37, Pending: 1, Delivered: 0}, {Slot: 38, Pending: 0, Delivered: 1}}, 1},
		{"stalled", VerdictBlocked, []Outbox{{Slot: 37, Pending: 1, Delivered: 0}, {Slot: 37, Pending: 1, Delivered: 0}}, 1},
		{"changed view", VerdictBlocked, []Outbox{{Slot: 37, Pending: 1}, {Slot: 37, Delivered: 1, Definition: [32]byte{1}}}, 1},
		{"unavailable", VerdictBlocked, []Outbox{{}}, 0},
		{"lost", VerdictFail, []Outbox{{Slot: 37, Pending: 0, Delivered: 0}}, 0},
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

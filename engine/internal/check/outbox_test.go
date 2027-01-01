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
			if tc.commands == 0 {
				require.Equal(t, -1, got.ExitCode)
			} else {
				require.Zero(t, got.ExitCode)
			}
			for _, args := range service.argv {
				require.Equal(t, []string{"worker", "deliver", "37"}, args)
			}
			require.NotContains(t, got.Detail, "slot=37")
		})
	}
}

func TestDeliveryWorkerFailure(t *testing.T) {
	for _, result := range []ExecResult{{ExitCode: 17}, {TimedOut: true}} {
		r := Runner{Service: &fakeService{result: result}, ReadOutbox: func(context.Context) (Outbox, error) { return Outbox{Slot: 1, Pending: 1}, nil }}
		got := r.followOutbox(t.Context(), Spec{Service: "worker", Args: []string{"--af-follow-outbox", "--af-journey-v1"}, Timeout: time.Minute})
		require.Equal(t, VerdictFail, got.Verdict)
		if result.TimedOut {
			require.Equal(t, -1, got.ExitCode)
		} else {
			require.Equal(t, result.ExitCode, got.ExitCode)
		}
	}
}

func TestMissingDeliveryInputBlocksBeforeReadingQueue(t *testing.T) {
	r := Runner{Root: t.TempDir(), ReadOutbox: func(context.Context) (Outbox, error) { t.Fatal("read without the input"); return Outbox{}, nil }}
	got := r.followOutbox(t.Context(), Spec{Service: "worker", Inputs: []string{"absent/*.sql"}, Timeout: time.Minute})
	require.Equal(t, VerdictBlocked, got.Verdict)
}

func TestWorkerCommitBeforeError(t *testing.T) {
	for _, tc := range []struct {
		after  Outbox
		counts string
	}{
		{Outbox{Slot: 1, Pending: 1}, "pending=1 delivered=0"},
		{Outbox{Slot: 1, Delivered: 1}, "pending=0 delivered=1"},
		{Outbox{}, "comparable delivery counts unavailable"},
	} {
		states := []Outbox{{Slot: 1, Pending: 1}, tc.after}
		r := Runner{Service: &fakeService{result: ExecResult{ExitCode: 17}}, ReadOutbox: func(context.Context) (Outbox, error) {
			state := states[0]
			states = states[1:]
			return state, nil
		}}
		got := r.followOutbox(t.Context(), Spec{Service: "worker", Args: []string{"--af-follow-outbox", "--af-journey-v1"}, Timeout: time.Minute})
		require.Equal(t, VerdictFail, got.Verdict)
		require.Len(t, got.Timeline, 2)
		require.Contains(t, got.Timeline[1].Why, tc.counts)
		require.Contains(t, got.Timeline[1].Why, "status 17")
	}
}

func TestUnstartedOutboxWorkerHasNoExitStatus(t *testing.T) {
	r := Runner{Service: &fakeService{err: ErrWorkerNotStarted}, ReadOutbox: func(context.Context) (Outbox, error) {
		return Outbox{Slot: 1, Pending: 1}, nil
	}}
	got := r.followOutbox(t.Context(), Spec{Service: "worker", Args: []string{"--af-follow-outbox", "--af-journey-v1"}, Timeout: time.Minute})
	require.Equal(t, VerdictBlocked, got.Verdict)
	require.Equal(t, -1, got.ExitCode)
	require.Contains(t, got.Detail, "did not start")
}

func TestNotificationRequiresStoredOrderAndRecipient(t *testing.T) {
	const key = "private-source"
	for _, tc := range []struct {
		label, verdict string
		row            *Notification
	}{
		{"matched", VerdictPass, &Notification{key, key, new(int64(37)), 1}},
		{"wrong order", VerdictFail, &Notification{key, key, new(int64(88)), 1}},
		{"wrong order", VerdictFail, &Notification{key, key, new(int64(0)), 1}},
		{"wrong order", VerdictFail, &Notification{key, key, new(int64(-1)), 1}},
		{"wrong order", VerdictFail, &Notification{key, key, new(int64(65536)), 1}},
		{"unverified", VerdictBlocked, &Notification{key, key, nil, 1}},
		{"wrong recipient", VerdictFail, &Notification{key, "private-other", new(int64(37)), 1}},
		{"changed target", VerdictFail, &Notification{"private-other", "private-other", new(int64(37)), 1}},
		{"missing delivery", VerdictFail, &Notification{Intended: key}},
		{"duplicate delivery", VerdictFail, &Notification{key, key, new(int64(37)), 2}},
		{"unverified", VerdictBlocked, nil},
		{"unverified", VerdictBlocked, &Notification{key, "", new(int64(37)), 1}},
	} {
		t.Run(tc.label, func(t *testing.T) {
			service := &recordingService{}
			states := []Outbox{{Slot: 37, Pending: 1, Notification: &Notification{Intended: key}}, {Slot: 37, Delivered: 1, Notification: tc.row}}
			r := Runner{Service: service, ReadNotification: func(context.Context) (Outbox, error) {
				state := states[0]
				states = states[1:]
				return state, nil
			}}
			spec := Spec{Service: "web", Command: "worker", Args: []string{"--af-follow-notification", "--af-journey-v1"}, Timeout: time.Minute}
			got := r.Run(t.Context(), []Spec{spec})[0]
			require.Equal(t, tc.verdict, got.Verdict)
			require.Contains(t, got.Detail, "notification="+tc.label)
			require.NotContains(t, got.Detail, "private-")
			for _, step := range got.Timeline {
				require.NotContains(t, step.Why, "private-")
			}
			require.Equal(t, [][]string{{"worker", "deliver", "37"}}, service.argv)
		})
	}
}

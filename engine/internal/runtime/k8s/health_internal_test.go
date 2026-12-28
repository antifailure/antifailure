package k8s

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/antifailure/antifailure/engine/pkg/provider"
)

func TestInstanceOf(t *testing.T) {
	began := metav1.NewTime(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	done := metav1.NewTime(began.Add(5 * time.Second))
	pod := func(service string, cs corev1.ContainerStatus) corev1.Pod {
		if cs.Name == "" {
			cs.Name = "app"
		}
		return corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: "p", UID: "u", Labels: map[string]string{LabelService: service, LabelServiceKind: "worker"}},
			Status:     corev1.PodStatus{ContainerStatuses: []corev1.ContainerStatus{cs}},
		}
	}
	end := &corev1.ContainerStateTerminated{ExitCode: 137, Reason: "OOMKilled", StartedAt: began, FinishedAt: done}
	run := corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: done}}

	in, ok := instanceOf(pod("s", corev1.ContainerStatus{State: run, RestartCount: 2,
		LastTerminationState: corev1.ContainerState{Terminated: end}}))
	require.True(t, ok)
	require.True(t, in.Running)
	require.Equal(t, 2, in.Restarts)
	require.Equal(t, 137, in.Ended.ExitCode)
	require.True(t, in.Ended.OutOfMemory)
	require.Equal(t, done.Time, in.StartedAt, "the run it is in now")
	require.Equal(t, began.Time, in.Ended.StartedAt, "and the run that ended")

	in, ok = instanceOf(pod("s", corev1.ContainerStatus{
		State:                corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "CrashLoopBackOff"}},
		LastTerminationState: corev1.ContainerState{Terminated: end}}))
	require.True(t, ok)
	require.False(t, in.Running)
	require.NotNil(t, in.Ended)

	in, ok = instanceOf(pod("s", corev1.ContainerStatus{State: run}))
	require.True(t, ok)
	require.Nil(t, in.Ended)

	// The run that ended is the current one until the pod is started again, and
	// the previous one after that, whatever it was when it was listed.
	end.ContainerID = "first"
	inPlace := func(p corev1.Pod, want place) {
		t.Helper()
		got, err := placeIn(p, "first")
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
	ended := pod("s", corev1.ContainerStatus{State: corev1.ContainerState{Terminated: end}})
	inPlace(ended, leaving)
	ended.Status.Phase = corev1.PodFailed
	inPlace(ended, resting)
	ended.Status.Phase = corev1.PodSucceeded
	inPlace(ended, resting)
	now := pod("s", corev1.ContainerStatus{ContainerID: "second", State: run, LastTerminationState: corev1.ContainerState{Terminated: end}})
	inPlace(now, previous)
	in, _ = instanceOf(now)
	require.Equal(t, "second", in.RunID)
	require.Equal(t, "first", in.Ended.RunID)
	_, err := placeIn(now, "one before that")
	require.ErrorIs(t, err, provider.ErrRunGone)

	for name, p := range map[string]corev1.Pod{
		"a migration":     pod("s-migrate", corev1.ContainerStatus{State: run}),
		"no service":      pod("", corev1.ContainerStatus{State: run}),
		"never started":   pod("s", corev1.ContainerStatus{}),
		"another program": pod("s", corev1.ContainerStatus{Name: "sidecar", State: run}),
	} {
		_, ok := instanceOf(p)
		require.False(t, ok, name)
	}
}

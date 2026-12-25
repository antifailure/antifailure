package k8s

import (
	"context"
	"io"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/runtime/logline"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

var _ provider.ServiceWatcher = (*Runtime)(nil)

// ServiceInstances lists every pod that runs a service. A Deployment starts a
// container again when it ends, so an end is usually found in the state before
// the current one, beside a count of restarts.
func (r *Runtime) ServiceInstances(ctx context.Context, envID string) ([]provider.ServiceInstance, error) {
	pods, err := r.cli.CoreV1().Pods(r.namespace(envID)).List(ctx, metav1.ListOptions{
		LabelSelector: LabelManaged + "=true," + LabelComponent + "=" + ComponentService,
	})
	if apierrors.IsNotFound(err) {
		return nil, nil
	}
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFRUN002, "endpoint", r.rest.Host)
	}
	var out []provider.ServiceInstance
	for _, pod := range pods.Items {
		if in, ok := instanceOf(pod); ok {
			out = append(out, in)
		}
	}
	return out, nil
}

func instanceOf(pod corev1.Pod) (provider.ServiceInstance, bool) {
	name := pod.Labels[LabelService]
	if name == "" || strings.HasSuffix(name, "-migrate") || strings.HasSuffix(name, provider.StanceJobSuffix) {
		return provider.ServiceInstance{}, false
	}
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.Name != "app" {
			continue
		}
		in := provider.ServiceInstance{
			Service: name, Kind: pod.Labels[LabelServiceKind], ID: string(pod.UID), Name: pod.Name,
			Running: cs.State.Running != nil, Restarts: int(cs.RestartCount),
		}
		ended := cs.State.Terminated
		if ended == nil {
			ended = cs.LastTerminationState.Terminated
		}
		if ended != nil {
			in.StartedAt = ended.StartedAt.Time
			in.Ended = &provider.ServiceEnd{
				RunID: ended.ContainerID, ExitCode: int(ended.ExitCode), OutOfMemory: ended.Reason == "OOMKilled",
				StartedAt: ended.StartedAt.Time, At: ended.FinishedAt.Time,
			}
		}
		if cs.State.Running != nil {
			in.StartedAt = cs.State.Running.StartedAt.Time
		}
		return in, in.Running || in.Ended != nil
	}
	return provider.ServiceInstance{}, false
}

// ServiceLog streams the log of one run of a pod. The cluster keeps the run that
// is going and the one before it, and no older one.
func (r *Runtime) ServiceLog(
	ctx context.Context, envID string, in provider.ServiceInstance, ended bool,
	from provider.LogPosition, line func(at time.Time, text string) error,
) (provider.LogPosition, error) {
	opts := &corev1.PodLogOptions{Container: "app", Timestamps: true}
	if ended && in.Ended != nil {
		// Asked now and not taken from in. The pod may have been started again
		// since it was listed, and then its log is already that of the new run.
		pod, err := r.cli.CoreV1().Pods(r.namespace(envID)).Get(ctx, in.Name, metav1.GetOptions{})
		if err != nil {
			return from, err
		}
		if opts.Previous, err = isPrevious(*pod, in.Ended.RunID); err != nil {
			return from, err
		}
	}
	if !from.Out.IsZero() {
		t := metav1.NewTime(from.Out)
		opts.SinceTime = &t
	}
	rc, err := r.cli.CoreV1().Pods(r.namespace(envID)).GetLogs(in.Name, opts).Stream(ctx)
	if err != nil {
		return from, err
	}
	defer func() { _ = rc.Close() }()
	lines := &logline.Splitter{After: from.Out, Line: line}
	_, err = io.Copy(lines, rc)
	if err == nil {
		err = lines.End(ended)
	}
	return provider.LogPosition{Out: lines.After}, err
}

// isPrevious says whether a run is the one before the last restart, and refuses
// one that the cluster no longer has.
func isPrevious(pod corev1.Pod, runID string) (bool, error) {
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.Name != "app" {
			continue
		}
		if t := cs.State.Terminated; t != nil && t.ContainerID == runID {
			return false, nil
		}
		if t := cs.LastTerminationState.Terminated; t != nil && t.ContainerID == runID {
			return true, nil
		}
	}
	return false, provider.ErrRunGone
}

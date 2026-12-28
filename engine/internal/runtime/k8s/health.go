package k8s

import (
	"bufio"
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
			in.RunID, in.StartedAt = cs.ContainerID, cs.State.Running.StartedAt.Time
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
	run, began := in.RunID, in.StartedAt
	if ended && in.Ended != nil {
		run, began = in.Ended.RunID, in.Ended.StartedAt
	}
	rc, over, err := r.openRun(ctx, r.namespace(envID), in.Name, run, began, from)
	if err != nil {
		return from, err
	}
	defer func() { _ = rc.Close() }()
	lines := &logline.Splitter{After: from.Out, Line: line}
	_, err = io.Copy(lines, rc)
	if err == nil {
		err = lines.End(over)
	}
	if lines.After.After(from.Out) {
		from = provider.LogPosition{Out: lines.After, Run: run}
	}
	return from, err
}

const (
	// apiBehind is the time the API gets to say what the kubelet has already done.
	apiBehind   = 2 * time.Second
	restartPoll = 100 * time.Millisecond
)

// place is where the cluster has the log of one run of a pod.
type place int

const (
	// going is the run that the pod is in.
	going place = iota
	// resting is a run that has ended in a pod that is not started again.
	resting
	// leaving is a run that has ended and is to be followed by the next, at once or
	// after the time that the cluster lets pass between two failures.
	leaving
	// previous is the run before the last restart.
	previous
)

// openRun opens the log of one run, and says whether that run is over.
//
// A log is asked for as the current or the previous one, and never by its run. The
// pod can be started again between the question which of the two it is and the
// opening, and then it is the log of another run. An opened log stays with its run.
//
// Three things say whose log it is, and the first that does is enough:
//   - It is asked for from the second of the last line that was read. If that line
//     comes again, this is the run that wrote it.
//   - The run before the one that is going has a log too. As long as that is not the
//     log of this run, no later run has been started.
//   - The run is in the same place afterwards. The kubelet starts a service again
//     before the API says so, so the API gets the time to say it, and half of the
//     time that the caller has at most.
func (r *Runtime) openRun(
	ctx context.Context, ns, pod, run string, began time.Time, from provider.LogPosition,
) (io.ReadCloser, bool, error) {
	opts := &corev1.PodLogOptions{Container: "app", Timestamps: true}
	if !from.Out.IsZero() {
		t := metav1.NewTime(from.Out)
		opts.SinceTime = &t
	}
	for {
		at, err := r.placeOf(ctx, ns, pod, run)
		if err != nil {
			return nil, false, err
		}
		opts.Previous = at == previous
		rc, openErr := r.cli.CoreV1().Pods(ns).GetLogs(pod, opts).Stream(ctx)
		opened := r.clock.Now()
		hold := time.Duration(0)
		if openErr != nil && at == leaving {
			// The next run can be so new that it has no log yet.
			hold = apiBehind
		}
		if openErr == nil {
			begins, whole := beginning(rc)
			rc = whole
			if from.Run == run && !begins.IsZero() && !begins.After(from.Out) {
				return rc, at != going, nil
			}
			// A run that goes on and has written nothing gives no line to be wrong about.
			if at != previous && (at == leaving || !begins.IsZero()) {
				if r.isLatest(ctx, ns, pod, began) {
					return rc, at != going, nil
				}
				if at != resting {
					hold = apiBehind
				}
			}
		}
		if until, ok := ctx.Deadline(); ok {
			// Many services can have ended at once, and each log has its share of the look.
			hold = min(hold, until.Sub(opened)/2)
		}
		now, err := r.placeOf(ctx, ns, pod, run)
		for err == nil && now == at && r.clock.Since(opened) < hold {
			if err = r.clock.Sleep(ctx, restartPoll); err == nil {
				now, err = r.placeOf(ctx, ns, pod, run)
			}
		}
		if err == nil && now == at {
			return rc, at != going, openErr
		}
		if openErr == nil {
			_ = rc.Close()
		}
		if err != nil {
			return nil, false, err
		}
		// A run only ever goes on to the next place, so this comes to an end.
	}
}

// isLatest says whether the cluster has not started another run after the one that
// began at that time. It answers false when it cannot tell.
func (r *Runtime) isLatest(ctx context.Context, ns, pod string, began time.Time) bool {
	enough := int64(len(time.RFC3339Nano) + 1)
	rc, err := r.cli.CoreV1().Pods(ns).GetLogs(pod, &corev1.PodLogOptions{
		Container: "app", Timestamps: true, Previous: true, LimitBytes: &enough,
	}).Stream(ctx)
	if err != nil {
		// The kubelet's words for a service that was never started again.
		return apierrors.IsBadRequest(err) && strings.Contains(err.Error(), "previous terminated container")
	}
	defer func() { _ = rc.Close() }()
	begins, _ := beginning(rc)
	// The cluster gives the start of a run in whole seconds, rounded down.
	return !begins.IsZero() && begins.Before(began)
}

// beginning is the time of the first line of a log, or none, and the whole log.
func beginning(log io.ReadCloser) (time.Time, io.ReadCloser) {
	whole := bufio.NewReader(log)
	// What is there is enough. An error comes again when the log is read.
	first, _ := whole.Peek(len(time.RFC3339Nano) + 1)
	stamp, _, _ := strings.Cut(string(first), " ")
	at, err := time.Parse(time.RFC3339Nano, stamp)
	if err != nil {
		at = time.Time{}
	}
	return at, struct {
		io.Reader
		io.Closer
	}{whole, log}
}

func (r *Runtime) placeOf(ctx context.Context, ns, pod, run string) (place, error) {
	p, err := r.cli.CoreV1().Pods(ns).Get(ctx, pod, metav1.GetOptions{})
	if err != nil {
		return 0, err
	}
	return placeIn(*p, run)
}

// placeIn refuses a run that the cluster no longer has.
func placeIn(pod corev1.Pod, run string) (place, error) {
	for _, cs := range pod.Status.ContainerStatuses {
		if cs.Name != "app" {
			continue
		}
		if cs.State.Running != nil && cs.ContainerID == run {
			return going, nil
		}
		if t := cs.State.Terminated; t != nil && t.ContainerID == run {
			// A pod that is being removed, or has failed as a whole, stays as it is.
			if pod.Spec.RestartPolicy == corev1.RestartPolicyNever || pod.DeletionTimestamp != nil ||
				pod.Status.Phase == corev1.PodFailed || pod.Status.Phase == corev1.PodSucceeded {
				return resting, nil
			}
			return leaving, nil
		}
		if t := cs.LastTerminationState.Terminated; t != nil && t.ContainerID == run {
			return previous, nil
		}
	}
	return 0, provider.ErrRunGone
}

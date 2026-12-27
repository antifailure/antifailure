package k8s

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/servicehealth"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// The states a pod goes through when its service fails twice. The runs are a, b
// and c, and each writes that it started and why it failed.
const (
	aRuns = iota
	aEnded
	bRuns
	bEnded
	cRuns
)

var healthEpoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// scripted is a cluster that is in the state the test says at each question. The
// API can be behind the kubelet, and it is the kubelet that opens a log.
type scripted struct {
	policy  corev1.RestartPolicy
	removed bool
	// mute says that b has not written anything yet.
	mute bool
	// quick says that each run begins 1.2 seconds after the one before it, and so in
	// the second in which that one wrote its first line.
	quick bool
	// broken says that no node gives the log of the run before the last restart.
	broken bool
	// early says that b is so new that it has no log yet.
	early bool
	// lists, gets and opens are the states at the first question of each kind, the
	// second, and so on. The last one stays.
	lists, gets, opens []int
	// opened is which log was asked for, and closed how many were closed again.
	opened []string
	closed atomic.Int32
	served atomic.Int32
}

func next(states *[]int) int {
	now := (*states)[0]
	if len(*states) > 1 {
		*states = (*states)[1:]
	}
	return now
}

func (s *scripted) apart() time.Duration {
	if s.quick {
		return 1200 * time.Millisecond
	}
	return time.Minute
}

func (s *scripted) ranFrom(run string) time.Time {
	return healthEpoch.Add(time.Duration(run[0]-'a') * s.apart())
}

func (s *scripted) pod(state int) corev1.Pod {
	runs := func(run string) corev1.ContainerState {
		return corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(s.ranFrom(run).Truncate(time.Second))}}
	}
	ended := func(run string) corev1.ContainerState {
		return corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ContainerID: run, ExitCode: 5,
			StartedAt: metav1.NewTime(s.ranFrom(run).Truncate(time.Second)), FinishedAt: metav1.NewTime(s.ranFrom(run).Add(30 * time.Second))}}
	}
	app := corev1.ContainerStatus{Name: "app"}
	switch state {
	case aRuns:
		app.ContainerID, app.State = "a", runs("a")
	case aEnded:
		app.ContainerID, app.State = "a", ended("a")
	case bRuns:
		app.ContainerID, app.State, app.LastTerminationState, app.RestartCount = "b", runs("b"), ended("a"), 1
	case bEnded:
		app.ContainerID, app.State, app.LastTerminationState, app.RestartCount = "b", ended("b"), ended("a"), 1
	case cRuns:
		app.ContainerID, app.State, app.LastTerminationState, app.RestartCount = "c", runs("c"), ended("b"), 2
	}
	p := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "p", UID: "u", Labels: map[string]string{LabelService: "s", LabelServiceKind: "worker"}},
		Spec:       corev1.PodSpec{RestartPolicy: s.policy},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{app}},
	}
	if s.removed {
		now := metav1.NewTime(healthEpoch)
		p.DeletionTimestamp = &now
	}
	return p
}

func (s *scripted) log(w http.ResponseWriter, previous, proof bool) {
	if previous && s.broken {
		http.Error(w, "the node is away", http.StatusBadGateway)
		return
	}
	state := next(&s.opens)
	run := []string{"a", "a", "b", "b", "c"}[state]
	ended := state == aEnded || state == bEnded
	if previous {
		if state < bRuns {
			// The answer of a cluster, word for word.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","metadata":{},"status":"Failure",`+
				`"message":"previous terminated container \"app\" in pod \"p\" not found","reason":"BadRequest","code":400}`)
			return
		}
		run, ended = string(run[0]-1), true
	}
	if !proof {
		s.opened = append(s.opened, fmt.Sprintf("%s, previous %t", run, previous))
	}
	if s.early && run == "b" {
		http.Error(w, "no such file", http.StatusInternalServerError)
		return
	}
	if s.mute && run == "b" {
		return
	}
	from := s.ranFrom(run)
	line := func(after time.Duration, text string) string {
		return from.Add(after).Format(time.RFC3339Nano) + " " + text
	}
	_, _ = fmt.Fprintln(w, line(time.Second, "started "+run))
	if ended {
		_, _ = fmt.Fprintln(w, line(29*time.Second, "TypeError: "+run))
	}
	_, _ = fmt.Fprint(w, line(30*time.Second, "unfinished "+run))
}

func (s *scripted) serve(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasSuffix(req.URL.Path, "/log") {
			s.log(w, req.URL.Query().Get("previous") == "true", req.URL.Query().Has("limitBytes"))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(req.URL.Path, "/pods") {
			_ = json.NewEncoder(w).Encode(corev1.PodList{Items: []corev1.Pod{s.pod(next(&s.lists))}})
			return
		}
		_ = json.NewEncoder(w).Encode(s.pod(next(&s.gets)))
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// closing counts the logs that were closed again.
type closing struct {
	io.ReadCloser
	once   sync.Once
	closed *atomic.Int32
}

func (c *closing) Close() error {
	c.once.Do(func() { c.closed.Add(1) })
	return c.ReadCloser.Close()
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func (s *scripted) runtime(t *testing.T) *Runtime {
	t.Helper()
	config := &rest.Config{Host: s.serve(t), QPS: -1, ContentConfig: rest.ContentConfig{ContentType: "application/json", AcceptContentTypes: "application/json"}}
	config.Wrap(func(next http.RoundTripper) http.RoundTripper {
		return transport(func(req *http.Request) (*http.Response, error) {
			resp, err := next.RoundTrip(req)
			if err == nil && strings.HasSuffix(req.URL.Path, "/log") {
				resp.Body = &closing{ReadCloser: resp.Body, closed: &s.closed}
				s.served.Add(1)
			}
			return resp, err
		})
	})
	client, err := kubernetes.NewForConfig(config)
	require.NoError(t, err)
	return &Runtime{cli: client, rest: config, clock: hurried{clock.NewFake(healthEpoch)}}
}

// hurried is a clock on which waiting takes no time.
type hurried struct{ *clock.Fake }

func (h hurried) Sleep(ctx context.Context, d time.Duration) error {
	h.Advance(d)
	return ctx.Err()
}

// A service is started again at any moment, also between two questions about it.
// Whatever the order is, the lines are those of the run that was asked for, or
// there are none and the answer says why.
func TestServiceLogIsOfTheRunThatWasAskedFor(t *testing.T) {
	always, never := corev1.RestartPolicyAlways, corev1.RestartPolicyNever
	going := []string{"started a"}
	whole := []string{"started a", "TypeError: a", "unfinished a"}
	for name, c := range map[string]struct {
		*scripted
		listed int
		lines  []string
		fails  string
		opened []string
	}{
		"ended, restarted before the question": {&scripted{policy: always, gets: []int{bRuns}, opens: []int{bRuns}},
			aEnded, whole, "", []string{"a, previous true"}},
		"ended, restarted between the question and the log": {&scripted{policy: always, gets: []int{aEnded, bRuns}, opens: []int{bRuns}},
			aEnded, whole, "", []string{"b, previous false", "a, previous true"}},
		"ended, restarted, and the API is behind": {&scripted{policy: always, gets: []int{aEnded, aEnded, aEnded, bRuns}, opens: []int{bRuns}},
			aEnded, whole, "", []string{"b, previous false", "a, previous true"}},
		"ended, and the next run ends too": {&scripted{policy: always, gets: []int{bRuns, bEnded}, opens: []int{bEnded}},
			aEnded, whole, "", []string{"a, previous true"}},
		"ended, restarted, and the next run has no log yet": {&scripted{policy: always, early: true,
			gets: []int{aEnded, aEnded, aEnded, bRuns}, opens: []int{bRuns}},
			aEnded, whole, "", []string{"b, previous false", "a, previous true"}},
		"ended, restarted, and the API falls back": {&scripted{policy: always, gets: []int{aEnded, aEnded, bRuns}, opens: []int{bRuns}},
			bRuns, whole, "", []string{"b, previous false", "a, previous true"}},
		"ended, restarted twice around the log": {&scripted{policy: always, gets: []int{bRuns, cRuns}, opens: []int{cRuns}},
			aEnded, nil, provider.ErrRunGone.Error(), []string{"b, previous true"}},
		"ended, restarted twice before the question": {&scripted{policy: always, gets: []int{cRuns}, opens: []int{cRuns}},
			aEnded, nil, provider.ErrRunGone.Error(), nil},
		"ended, and never started again": {&scripted{policy: never, gets: []int{aEnded}, opens: []int{aEnded}},
			aEnded, whole, "", []string{"a, previous false"}},
		"ended, and the pod is being removed": {&scripted{policy: always, removed: true, broken: true, gets: []int{aEnded}, opens: []int{aEnded}},
			aEnded, whole, "", []string{"a, previous false"}},
		"ended, restarted after the log was opened": {&scripted{policy: always, gets: []int{aEnded, aEnded, bRuns}, opens: []int{aEnded, bRuns}},
			aEnded, whole, "", []string{"a, previous false", "a, previous true"}},
		"ended, and the restart is a long time off": {&scripted{policy: always, gets: []int{aEnded}, opens: []int{aEnded}},
			aEnded, whole, "", []string{"a, previous false"}},
		"ended, and the API says nothing of the restart for a while": {&scripted{policy: always,
			gets: []int{aEnded, aEnded, aEnded, aEnded, aEnded, aEnded, aEnded, bRuns}, opens: []int{bRuns}},
			aEnded, whole, "", []string{"b, previous false", "a, previous true"}},
		"ended, restarted, and the next run has written nothing yet": {&scripted{policy: always, mute: true,
			gets: []int{aEnded, aEnded, aEnded, bRuns}, opens: []int{bRuns}},
			aEnded, whole, "", []string{"b, previous false", "a, previous true"}},
		"runs, restarted, and the API says neither for a while": {&scripted{policy: always,
			gets: []int{aRuns, aRuns, aRuns, aRuns, aRuns, aRuns, aRuns, bRuns}, opens: []int{bRuns}},
			aRuns, whole, "", []string{"b, previous false", "a, previous true"}},
		"runs": {&scripted{policy: always, gets: []int{aRuns}, opens: []int{aRuns}},
			aRuns, going, "", []string{"a, previous false"}},
		"runs, restarted before the question": {&scripted{policy: always, gets: []int{bRuns}, opens: []int{bRuns}},
			aRuns, whole, "", []string{"a, previous true"}},
		"runs, restarted between the question and the log": {&scripted{policy: always, gets: []int{aRuns, bRuns}, opens: []int{bRuns}},
			aRuns, whole, "", []string{"b, previous false", "a, previous true"}},
		"runs, restarted, and the API has only seen the end": {&scripted{policy: always, gets: []int{aRuns, aEnded, bRuns}, opens: []int{bRuns}},
			aRuns, whole, "", []string{"b, previous false", "a, previous true"}},
		"runs, restarted twice": {&scripted{policy: always, gets: []int{aRuns, cRuns}, opens: []int{cRuns}},
			aRuns, nil, provider.ErrRunGone.Error(), []string{"c, previous false"}},
	} {
		t.Run(name, func(t *testing.T) {
			in, ok := instanceOf(c.pod(c.listed))
			require.True(t, ok)
			var lines []string
			r := c.runtime(t)
			at, err := r.ServiceLog(t.Context(), "e", in, c.listed != aRuns, provider.LogPosition{},
				func(_ time.Time, text string) error { lines = append(lines, text); return nil })
			require.Equal(t, c.lines, lines)
			require.Equal(t, c.opened, c.scripted.opened)
			require.Equal(t, c.served.Load(), c.closed.Load(), "a log was left open")
			most := 2 * time.Second
			if c.policy == never || c.removed {
				most = 0
			}
			require.LessOrEqual(t, r.clock.Since(healthEpoch), most, "how long it waited")
			if c.fails != "" {
				require.ErrorContains(t, err, c.fails)
				require.True(t, at.Out.IsZero(), "the next read has to begin where this one did")
				return
			}
			require.NoError(t, err)
		})
	}
}

// A log is held only when nothing proves whose it is.
func TestALogIsHeldOnlyWhenNothingProvesWhoseItIs(t *testing.T) {
	line := func(run string, after time.Duration) provider.LogPosition {
		return provider.LogPosition{Out: healthEpoch.Add(after), Run: run}
	}
	none := provider.LogPosition{}
	for name, c := range map[string]struct {
		*scripted
		state int
		from  provider.LogPosition
		held  time.Duration
		asked int32
		lines int
	}{
		"goes on, and the last line comes again":            {&scripted{}, aRuns, line("a", time.Second), 0, 1, 0},
		"ended, and the last line comes again":              {&scripted{}, aEnded, line("a", time.Second), 0, 1, 2},
		"goes on, and was never started again":              {&scripted{}, aRuns, none, 0, 2, 1},
		"ended, and was never started again":                {&scripted{}, aEnded, none, 0, 2, 3},
		"goes on, and the run before it is an earlier one":  {&scripted{}, bRuns, none, 0, 2, 1},
		"ended, and the run before it is an earlier one":    {&scripted{}, bEnded, none, 0, 2, 3},
		"the last line is gone":                             {&scripted{broken: true}, aRuns, line("a", 0), 2 * time.Second, 2, 1},
		"the line that was read is of another run":          {&scripted{broken: true}, aRuns, line("z", time.Second), 2 * time.Second, 2, 0},
		"the run before it cannot be read":                  {&scripted{broken: true}, aRuns, none, 2 * time.Second, 2, 1},
		"the run before it wrote in the same second":        {&scripted{quick: true}, bRuns, none, 2 * time.Second, 2, 1},
		"the run before it wrote nothing":                   {&scripted{mute: true}, cRuns, none, 2 * time.Second, 2, 1},
		"goes on, and has written nothing":                  {&scripted{mute: true}, bRuns, none, 0, 1, 0},
		"ended, has written nothing, never started again":   {&scripted{mute: true, policy: corev1.RestartPolicyNever}, bEnded, none, 0, 1, 0},
		"ended, never started again, and nothing proves it": {&scripted{broken: true, policy: corev1.RestartPolicyNever}, aEnded, none, 0, 2, 3},
	} {
		t.Run(name, func(t *testing.T) {
			s := c.scripted
			if s.policy == "" {
				s.policy = corev1.RestartPolicyAlways
			}
			s.gets, s.opens = []int{c.state}, []int{c.state}
			r := s.runtime(t)
			in, _ := instanceOf(s.pod(c.state))
			lines := 0
			at, err := r.ServiceLog(t.Context(), "e", in, c.state == aEnded || c.state == bEnded, c.from,
				func(time.Time, string) error { lines++; return nil })
			require.NoError(t, err)
			require.Equal(t, c.held, r.clock.Since(healthEpoch))
			require.Equal(t, c.asked, s.served.Load())
			require.Equal(t, c.lines, lines)
			if lines > 0 {
				require.Equal(t, in.Service+map[int]string{aRuns: "a", aEnded: "a", bRuns: "b", bEnded: "b", cRuns: "c"}[c.state], "s"+at.Run)
			}
		})
	}
}

// The time between two questions is time in which a service can be started again.
func TestLogsAreNotReadAtFiveRequestsASecond(t *testing.T) {
	s := &scripted{policy: corev1.RestartPolicyAlways, gets: []int{aRuns}, opens: []int{aRuns}}
	path := filepath.Join(t.TempDir(), "kubeconfig")
	require.NoError(t, clientcmd.WriteToFile(clientcmdapi.Config{
		Clusters:       map[string]*clientcmdapi.Cluster{"c": {Server: s.serve(t)}},
		Contexts:       map[string]*clientcmdapi.Context{"c": {Cluster: "c"}},
		CurrentContext: "c",
	}, path))
	r, err := New(Options{Kubeconfig: path})
	require.NoError(t, err)
	in, _ := instanceOf(s.pod(aRuns))
	from := time.Now()
	for range 10 {
		_, err := r.ServiceLog(t.Context(), "e", in, false, provider.LogPosition{}, func(time.Time, string) error { return nil })
		require.NoError(t, err)
	}
	require.Less(t, time.Since(from), 3*time.Second, "it takes 4 seconds at the limit the client has by itself")
}

// A log is held for less when the caller has less time, and not at all when the
// caller has gone.
func TestServiceLogDoesNotOutwaitItsCaller(t *testing.T) {
	read := func(ctx context.Context) (*scripted, []string, error) {
		c := &scripted{policy: corev1.RestartPolicyAlways, broken: true, gets: []int{aEnded}, opens: []int{aEnded}}
		r := c.runtime(t)
		r.clock = clock.New()
		in, _ := instanceOf(c.pod(aEnded))
		var lines []string
		_, err := r.ServiceLog(ctx, "e", in, true, provider.LogPosition{},
			func(_ time.Time, text string) error { lines = append(lines, text); return nil })
		return c, lines, err
	}
	short, cancel := context.WithTimeout(t.Context(), 1500*time.Millisecond)
	defer cancel()
	_, lines, err := read(short)
	require.NoError(t, err)
	require.Len(t, lines, 3)

	gone, cancel := context.WithCancel(t.Context())
	time.AfterFunc(300*time.Millisecond, cancel)
	c, lines, err := read(gone)
	require.ErrorIs(t, err, context.Canceled)
	require.Empty(t, lines)
	require.Len(t, c.opened, 1)
	require.Equal(t, c.served.Load(), c.closed.Load(), "a log was left open")
}

// What a reader of the report gets: the reason of the run that failed, also when
// the service was started again while somebody looked.
func TestACrashIsToldWithItsOwnLines(t *testing.T) {
	all := func(state int) *scripted {
		return &scripted{lists: []int{state}, gets: []int{state}, opens: []int{state}}
	}
	for name, second := range map[string]*scripted{
		"restarted after it was listed as ended":  {lists: []int{aEnded}, gets: []int{aEnded, bRuns}, opens: []int{bRuns}},
		"restarted after it was listed as going":  {lists: []int{aRuns}, gets: []int{aRuns, bRuns}, opens: []int{bRuns}},
		"restarted, and the API still says going": {lists: []int{aRuns}, gets: []int{aRuns, aRuns, aRuns, aRuns, bRuns}, opens: []int{bRuns}},
	} {
		t.Run(name, func(t *testing.T) {
			c := &scripted{policy: corev1.RestartPolicyAlways}
			w := servicehealth.Watch(c.runtime(t), "e", time.Now, func(s string) string { return s })
			for _, now := range []*scripted{all(aRuns), second, all(bRuns)} {
				c.lists, c.gets, c.opens = now.lists, now.gets, now.opens
				w.Look(t.Context(), servicehealth.Repeated)
			}
			r := w.Reading()
			require.Empty(t, r.Unread)
			require.Len(t, r.Events, 1)
			require.Equal(t, []string{"TypeError: a", "started a", "unfinished a"}, r.Events[0].Lines)
			require.False(t, r.Events[0].Unexplained)
		})
	}
}

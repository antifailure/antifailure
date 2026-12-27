// Package healthtest holds the one test that both runtimes run against real
// containers: a service that fails in each way, beside two that must not be
// blamed.
package healthtest

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/servicehealth"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const (
	secret  = "hunter2-not-a-real-one"
	keyBody = "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7VJTUt9Us8cKj"
)

var threeLines = []string{"first-line-of-it-4711", "second-line-of-it-0815", "third-line-of-it-2323"}

// Run brings the services up on rt, lets them fail and requires each to be
// told apart. after is how long they behave first, which has to be longer than
// the runtime takes to call them ready. restarts says that rt starts a service
// again when it ends. hungryIs answers the rule for the service that was ended at
// its memory limit, for a runtime that does not always name that. Without it the
// rule is out of memory.
func Run(t *testing.T, rt provider.Runtime, envID, image string, after time.Duration, restarts bool, hungryIs func() string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	src, ok := rt.(provider.ServiceWatcher)
	require.True(t, ok, "the runtime cannot say how a service ended")

	service := func(name, then string) provider.ServiceSpec { return worker(name, image, after, then) }
	dies := service("dies", "echo lost the queue >&2; exit 3")
	// It ends with 0 in a container that carries the service's own labels.
	dies.Migrate = "echo '[FATAL] said by the migration'"
	// Once it has ended it ends again as soon as it is started, so a look can
	// find that the log of the run it asks for is gone. Only for a runtime that
	// restarts: the moment is a time of day, because nothing in a container
	// outlives a restart, and it has to be well after the last service is ready.
	loops := service("loops", "")
	loops.Command = fmt.Sprintf("left=$((%d - $(date +%%s))); [ $left -le 0 ] || sleep $left; echo Error: again; exit 6",
		time.Now().Add(2*after).Unix())
	if !restarts {
		loops.Command = service("loops", "exit 6").Command
	}
	red := redact.New()
	require.True(t, red.Register(secret))
	require.True(t, red.Register(strings.Join(threeLines, "\n")))
	_, err := rt.Up(ctx, provider.EnvSpec{
		EnvID: envID, Egress: &schema.Egress{Default: schema.ModeBlock},
		Services: []provider.ServiceSpec{
			dies, Hungry(image, after), loops,
			service("finishes", "exit 0"),
			service("loud", "printf 'panic: no map\\n\\ngoroutine 1 [running]:\\n'; sleep 900"),
			service("asked", "exit 143"),
			service("coloured", "printf 'token hunter2-\\033[31mnot-a-real-one\\n-----BEGIN PRIVATE KEY-----\\n"+keyBody+
				"\\n-----END PRIVATE KEY-----\\nTypeError: first\\n'; exit 4"),
			service("wordy", "printf '"+strings.Join(threeLines, "\\n")+"\\nTypeError: second\\n'; exit 5"),
			service("quiet", "echo no panic, 0 errors; sleep 900"),
		},
	})
	require.NoError(t, err)

	w := servicehealth.Watch(src, envID, time.Now, red.String)
	w.Look(ctx, servicehealth.Repeated)
	require.Empty(t, w.Reading().Events, "the services failed before the first look")

	if hungryIs == nil {
		hungryIs = func() string { return servicehealth.RuleOutOfMemory }
	}
	want := func(hungry string) []string {
		// Told to stop from outside, and nothing starts it again.
		asked := []string{"asked " + servicehealth.RuleStopped}
		if restarts {
			asked = nil
		}
		return append(asked,
			"coloured "+servicehealth.RuleCrashed, "dies "+servicehealth.RuleCrashed, "finishes "+servicehealth.RuleStopped,
			"hungry "+hungry, "loops "+servicehealth.RuleCrashed, "loud "+servicehealth.RuleLogged,
			"wordy "+servicehealth.RuleCrashed)
	}
	var got []string
	for stop := time.Now().Add(2*after + 90*time.Second); time.Now().Before(stop) && len(got) < len(want("")); {
		time.Sleep(time.Second)
		w.Look(ctx, servicehealth.Repeated)
		got = distinct(w.Reading())
	}
	// Time for a service that must not be blamed to be blamed all the same.
	time.Sleep(3 * time.Second)
	hungry := lookBeside(ctx, w, hungryIs)
	r := w.Reading()
	require.Equal(t, want(hungry), distinct(r))
	require.Empty(t, r.Unread)
	for _, e := range r.Events {
		all := strings.Join(e.Lines, "\n") + e.Signature
		for _, never := range append([]string{"hunter2", "not-a-real-one", keyBody}, threeLines...) {
			require.NotContains(t, all, never, e.Service)
		}
		switch e.Service {
		case "dies":
			require.Equal(t, 3, e.ExitCode)
			require.Contains(t, e.Lines, "lost the queue")
			require.NotContains(t, e.Lines, "[FATAL] said by the migration")
			require.GreaterOrEqual(t, e.After, after-time.Second)
			require.Equal(t, restarts, e.Restarts > 0)
		case "coloured":
			require.Contains(t, e.Lines, "TypeError: first")
			require.Contains(t, e.Lines, redact.KeyMarker)
			require.Contains(t, e.Lines, "token "+redact.Marker)
		case "wordy":
			require.Contains(t, e.Lines, "TypeError: second")
			require.Contains(t, e.Lines, redact.Marker)
		case "loud":
			require.Equal(t, []string{"panic: no map"}, e.Lines)
		}
	}
}

// Alone brings one service up, lets end end it, and requires it to be told as is
// says and as nothing else. A nil end is a service that ends by itself.
func Alone(t *testing.T, rt provider.Runtime, envID string, spec provider.ServiceSpec, end func(), is func() string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	src, ok := rt.(provider.ServiceWatcher)
	require.True(t, ok, "the runtime cannot say how a service ended")
	_, err := rt.Up(ctx, provider.EnvSpec{
		EnvID: envID, Egress: &schema.Egress{Default: schema.ModeBlock}, Services: []provider.ServiceSpec{spec},
	})
	require.NoError(t, err)
	w := servicehealth.Watch(src, envID, time.Now, redact.New().String)
	w.Look(ctx, servicehealth.Repeated)
	require.Empty(t, w.Reading().Events, "the service ended before the first look")
	if end != nil {
		end()
	}
	for stop := time.Now().Add(2 * time.Minute); time.Now().Before(stop) && len(w.Reading().Events) == 0; {
		time.Sleep(time.Second)
		w.Look(ctx, servicehealth.Repeated)
	}
	time.Sleep(3 * time.Second)
	rule := lookBeside(ctx, w, is)
	require.Equal(t, []string{spec.Name + " " + rule}, distinct(w.Reading()))
	require.Empty(t, w.Reading().Unread)
}

// Hungry is a service that is ended at its memory limit after it behaved for a while.
func Hungry(image string, after time.Duration) provider.ServiceSpec {
	s := worker("hungry", image, after, "exec tail /dev/zero")
	s.MemoryBytes = 64 << 20
	return s
}

func worker(name, image string, after time.Duration, then string) provider.ServiceSpec {
	return provider.ServiceSpec{Name: name, Kind: "worker", Image: image,
		Command: fmt.Sprintf("echo started; sleep %d; %s", int(after.Seconds()), then)}
}

// lookBeside looks once more and answers what is says. It is asked before and after
// the look, so that an answer that changed in between is not held against the look.
func lookBeside(ctx context.Context, w *servicehealth.Watcher, is func() string) string {
	for {
		before := is()
		w.Look(ctx, servicehealth.Repeated)
		if is() == before {
			return before
		}
	}
}

func distinct(r servicehealth.Reading) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, e := range r.Events {
		if k := e.Service + " " + e.Rule; !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

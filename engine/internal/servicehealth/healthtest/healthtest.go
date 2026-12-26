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
// again when it ends.
func Run(t *testing.T, rt provider.Runtime, envID, image string, after time.Duration, restarts bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	src, ok := rt.(provider.ServiceWatcher)
	require.True(t, ok, "the runtime cannot say how a service ended")

	service := func(name, then string) provider.ServiceSpec {
		return provider.ServiceSpec{Name: name, Kind: "worker", Image: image,
			Command: fmt.Sprintf("echo started; sleep %d; %s", int(after.Seconds()), then)}
	}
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
	hungry := service("hungry", "exec tail /dev/zero")
	hungry.MemoryBytes = 64 << 20
	red := redact.New()
	require.True(t, red.Register(secret))
	require.True(t, red.Register(strings.Join(threeLines, "\n")))
	_, err := rt.Up(ctx, provider.EnvSpec{
		EnvID: envID, Egress: &schema.Egress{Default: schema.ModeBlock},
		Services: []provider.ServiceSpec{
			dies, hungry, loops,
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

	want := []string{
		"coloured " + servicehealth.RuleCrashed, "dies " + servicehealth.RuleCrashed, "finishes " + servicehealth.RuleStopped,
		"hungry " + servicehealth.RuleOutOfMemory, "loops " + servicehealth.RuleCrashed, "loud " + servicehealth.RuleLogged,
		"wordy " + servicehealth.RuleCrashed,
	}
	if !restarts {
		// Told to stop from outside, and nothing starts it again.
		want = append([]string{"asked " + servicehealth.RuleStopped}, want...)
	}
	var got []string
	for stop := time.Now().Add(2*after + 90*time.Second); time.Now().Before(stop) && len(got) < len(want); {
		time.Sleep(time.Second)
		w.Look(ctx, servicehealth.Repeated)
		got = distinct(w.Reading())
	}
	// Time for a service that must not be blamed to be blamed all the same.
	time.Sleep(3 * time.Second)
	w.Look(ctx, servicehealth.Repeated)
	r := w.Reading()
	require.Equal(t, want, distinct(r))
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

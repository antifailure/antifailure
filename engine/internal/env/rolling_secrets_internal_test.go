package env

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// talkingRuntime starts services that say something as they stop.
type talkingRuntime struct {
	provider.Runtime
	says func(provider.EnvSpec) string
	err  func(string) error
}

func (r talkingRuntime) Up(ctx context.Context, spec provider.EnvSpec) (provider.Env, error) {
	env, err := r.Runtime.Up(ctx, spec)
	if err != nil {
		return env, err
	}
	said := r.says(spec)
	for i := range env.Services {
		env.Services[i].Ready, env.Services[i].Detail = false, said
	}
	return env, r.err(said)
}

// The redactor refuses a value of fewer than twelve characters, so each release has a
// list of its own of the short ones. The previous one used to start with an empty list.
func TestPreviousReleaseDoesNotRepeatAShortSecret(t *testing.T) {
	const code = "zq7-41k"
	body := strings.Replace(builtManifest, "      - name: SUPABASE_SERVICE_ROLE_KEY\n",
		"      - name: SUPABASE_SERVICE_ROLE_KEY\n      - name: DOOR_CODE\n", 1)
	require.Contains(t, body, "DOOR_CODE")
	for name, fail := range map[string]func(string) error{
		"a service that is not ready": func(string) error { return nil },
		"a service that stopped": func(said string) error {
			return aferrors.Coded(aferrors.AFRUN005, "service", "web", "code", "1\n"+said)
		},
		"another error": func(string) error { return errors.New("the copy did not start") },
	} {
		t.Run(name, func(t *testing.T) {
			env := orderFixtureWith(t, &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{}}, body)
			values := map[string]string{"DOOR_CODE": code}
			for k, v := range productionSecrets {
				values[k] = v
			}
			env.o.opts.Secrets = secrets.NewChain(secrets.NewProvidedSource("production", values))
			s, err := env.o.open(t.Context(), "test")
			require.NoError(t, err)
			t.Cleanup(s.close)
			reached := false
			s.runtime = talkingRuntime{Runtime: s.runtime, err: fail, says: func(spec provider.EnvSpec) string {
				reached = true
				return "Error: the door refused " + code + " today"
			}}
			specs, err := env.o.buildPreviousRelease(t.Context(), s, env.o.opts.Root, env.o.opts.Manifest, nil)
			require.NoError(t, err)
			_, release, err := env.o.bringUpPreviousRelease(t.Context(), s, previousRelease{
				envID: env.o.envID + rollingControlSuffix, tree: env.o.opts.Root, manifest: env.o.opts.Manifest, specs: specs,
				applyFn: func(context.Context, provider.Branch) error { return nil },
			})
			if release != nil {
				t.Cleanup(release)
			}
			require.True(t, reached)
			require.ErrorContains(t, err, "the door refused", "the reason still helps")
			require.NotContains(t, err.Error(), code)
		})
	}
}

// Before it starts, only this run knows them, so it hands them on.
func TestPreviousReleaseKnowsWhatThisRunLearned(t *testing.T) {
	env := orderFixture(t, &orderDB{fakeDB: newFakeDB("acmedb"), log: &orderLog{}})
	env.o.short, env.o.unreadSecrets = []string{"zq7-41k"}, []string{"DOOR_CODE"}
	prev := env.o.previousOrchestrator("previous", env.o.opts.Root, env.o.opts.Manifest)
	require.NotContains(t, prev.hide("refused zq7-41k today"), "zq7-41k")
	require.Contains(t, prev.withheld(), "DOOR_CODE")
	prev.short[0] = "other"
	require.Equal(t, []string{"zq7-41k"}, env.o.short, "each has a list of its own")
}

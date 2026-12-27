package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func firstDraft(t *testing.T, files map[string]string) (*Env, *initOutcome) {
	t.Helper()
	e, _ := askEnv("")
	e.WorkDir = t.TempDir()
	e.Clock = clock.New()
	e.Credentials = storeForTest(t)
	e.Ring = noRing{}
	e.Getenv = func(string) string { return "" }
	for file, body := range files {
		p := filepath.Join(e.WorkDir, file)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0700))
		require.NoError(t, os.WriteFile(p, []byte(body), 0600))
	}
	out := new(initOutcome)
	require.NoError(t, runInit(t.Context(), e, initOptions{nonInteractive: true, outcome: out, quiet: true}))
	return e, out
}

func TestFirstStartKey(t *testing.T) {
	e, _ := firstDraft(t, map[string]string{
		"package.json": `{"name":"shop","scripts":{"start":"node app.js"},"dependencies":{"express":"5","stripe":"17"}}`,
		"app.js":       "const key = process.env.STRIPE_SECRET_KEY",
	})
	e.Getenv = func(key string) string {
		if key == "STRIPE_SECRET_KEY" {
			return "test-only"
		}
		return ""
	}
	_, configured, err := orchestratorWithManifest(e, "test-supplied")
	require.NoError(t, err)
	for _, rule := range configured.Egress.Rules {
		if rule.Host == "api.stripe.com" {
			require.Equal(t, schema.ModeSandbox, rule.Mode)
		}
	}
	e.Getenv = func(string) string { return "" }
	_, m, err := orchestratorWithManifest(e, "test-optional")
	require.NoError(t, err)
	for _, r := range m.Egress.Rules {
		if r.Host == "api.stripe.com" {
			require.Equal(t, schema.ModeBlock, r.Mode)
			require.Contains(t, r.Note, "not tested")
			return
		}
	}
	t.Fatal("missing rule")
}

func TestFirstStartBudget(t *testing.T) {
	e, out := askEnv("2\n2\n2\n2\n")
	res := &detect.Result{Draft: &schema.Manifest{}}
	for _, name := range []string{"a", "b", "c", "d"} {
		res.Draft.Services = append(res.Draft.Services, schema.Service{Name: name})
		res.Questions = append(res.Questions, detect.Question{ID: "service." + name + ".port", Prompt: "Which port?", Options: []string{"8000", "9000"}, Default: "8000"})
	}
	require.NoError(t, resolveQuestions(e, res, initOptions{}, map[string]string{}))
	require.Equal(t, 3, strings.Count(out.String(), "Which port?"))
}

func TestFirstStartDependencyWithoutVariable(t *testing.T) {
	e, _ := firstDraft(t, map[string]string{
		"package.json": `{"name":"shop","scripts":{"start":"node app.js"},"dependencies":{"express":"5","stripe":"17"}}`,
	})
	e.Ring = noRing{}
	o, _, err := orchestratorWithManifest(e, "test-no-key")
	require.NoError(t, err)
	missing, err := o.MissingSecrets(t.Context())
	require.NoError(t, err)
	for _, item := range missing {
		require.NotEqual(t, "STRIPE_SECRET_KEY", item.Name)
	}
}

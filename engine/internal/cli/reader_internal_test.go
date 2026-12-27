package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

func TestReaderExisting(t *testing.T) {
	e, _ := askEnv("")
	e.Getenv = func(string) string { return "" }
	e.Ring = &ringForTest{items: map[string]string{secrets.DefaultKeyringService + "/SECRET_KEY": "test-only"}}
	made, err := makeSecrets(e, t.TempDir(), []detect.EnvDecision{{Name: "SECRET_KEY", Class: detect.EnvClassGenerated}})
	require.NoError(t, err)
	require.Empty(t, made)
}

func TestReaderState(t *testing.T) {
	d := t.TempDir()
	require.NoError(t, writeStateReadme(d))
	b, err := os.ReadFile(filepath.Join(d, ".antifailure", "README.md"))
	require.NoError(t, err)
	require.Contains(t, string(b), "generated.env")
}

func TestReaderProvider(t *testing.T) {
	_, out := firstDraft(t, map[string]string{"package.json": `{"name":"shop","scripts":{"start":"node app.js"},"dependencies":{"express":"5","stripe":"17"}}`, "app.js": "console.log(process.env.APP_REGION)"})
	require.NotEmpty(t, untestedProviders(out.Res.Draft))
}

func TestReliableMissingKey(t *testing.T) {
	_, out := firstDraft(t, map[string]string{"package.json": `{"name":"shop","scripts":{"start":"node app.js"},"dependencies":{"express":"5","stripe":"17"}}`})
	require.Contains(t, strings.Join(untestedProviders(out.Res.Draft), " "), "api.stripe.com")
}

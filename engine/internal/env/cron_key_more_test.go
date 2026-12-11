package env

import (
	"crypto/rand"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

func TestCronSecretFor_ShortKeyFileNamesThePathAndLeavesTheFile(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, StateDir), 0o700))
	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(key)
	require.NoError(t, os.WriteFile(filepath.Join(root, StateDir, cronKeyName), []byte(encoded), 0o600))
	path := filepath.Join(root, StateDir, cronKeyName)
	_, err := CronSecretFor(root, "e")
	require.Error(t, err)
	require.Contains(t, err.Error(), path)
	require.NotContains(t, err.Error(), encoded)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, encoded, string(data), "a bad key file must be left untouched")
}

func TestInjectCronSecret_ShortKeyFileFailsAndLeavesEnvUntouched(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "antifailure.yaml"), []byte(strings.TrimSpace(cronManifest)+"\n"), 0o644))
	m, err := manifest.Load(filepath.Join(root, "antifailure.yaml"))
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Join(root, StateDir), 0o700))
	key := make([]byte, 16)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	encoded := base64.StdEncoding.EncodeToString(key)
	require.NoError(t, os.WriteFile(filepath.Join(root, StateDir, cronKeyName), []byte(encoded), 0o600))
	o, err := New(Options{
		Root: root, Manifest: m, Branch: "feature/cron",
		Clock: clock.New(), Redactor: redact.New(), Progress: func(string) {}, Getenv: nil,
	})
	require.NoError(t, err)
	spec := provider.EnvSpec{Services: []provider.ServiceSpec{{Name: "web"}}}
	err = o.injectCronSecret(&spec)
	require.Error(t, err)
	require.Nil(t, spec.Services[0].Env, "a bad key must not touch the service's environment")
}

func TestInjectCronSecret_RegistersTheSecretWithTheRedactor(t *testing.T) {
	t.Parallel()
	o := cronOrchestrator(t, cronManifest, nil)
	spec := provider.EnvSpec{Services: []provider.ServiceSpec{{Name: "web"}}}
	require.NoError(t, o.injectCronSecret(&spec))
	secret := spec.Services[0].Env[CronSecretEnv].Reveal()
	require.NotEmpty(t, secret)
	out := o.opts.Redactor.String("the cron run sent " + secret)
	require.NotContains(t, out, secret)
}

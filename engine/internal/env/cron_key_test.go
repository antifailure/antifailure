package env

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

func orchestratorAt(t *testing.T, root, body string) *Orchestrator {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(root, "antifailure.yaml"), []byte(strings.TrimSpace(body)+"\n"), 0o644))
	m, err := manifest.Load(filepath.Join(root, "antifailure.yaml"))
	require.NoError(t, err)
	o, err := New(Options{
		Root: root, Manifest: m, Branch: "feature/cron",
		Clock: clock.New(), Redactor: redact.New(), Progress: func(string) {}, Getenv: nil,
	})
	require.NoError(t, err)
	return o
}

func TestCronSecretFor_DifferentEnvIdsWithOneRootDiffer(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	a, err := CronSecretFor(root, "env-a")
	require.NoError(t, err)
	b, err := CronSecretFor(root, "env-b")
	require.NoError(t, err)
	require.NotEqual(t, a, b)
}

func TestCronSecretFor_TheSameEnvIdWithDifferentRootsDiffers(t *testing.T) {
	t.Parallel()
	a, err := CronSecretFor(t.TempDir(), "env")
	require.NoError(t, err)
	b, err := CronSecretFor(t.TempDir(), "env")
	require.NoError(t, err)
	require.NotEqual(t, a, b)
}

func TestCronSecretFor_RepeatedCallAndKeyFile(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("file mode assertion is not meaningful on windows")
	}
	root := t.TempDir()
	a, err := CronSecretFor(root, "env")
	require.NoError(t, err)
	b, err := CronSecretFor(root, "env")
	require.NoError(t, err)
	require.Equal(t, a, b)
	path := filepath.Join(root, StateDir, cronKeyName)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
	require.NoError(t, err)
	require.Len(t, decoded, 32)
	fi, err := os.Stat(path)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), fi.Mode().Perm())
}

func TestFireWith_SendsTheInstallationSecret(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	o := orchestratorAt(t, root, cronManifest)
	rq := &fakeRequester{answer: local.Delivery{URL: "http://127.0.0.1:1234/api/cron/tick", Status: 200,
		Body: "ok", Duration: 5 * time.Millisecond}}
	job, err := o.cronJob("tick")
	require.NoError(t, err)
	run, err := o.fireWith(context.Background(), job, rq)
	require.NoError(t, err)

	require.Len(t, rq.got, 1)
	secret, err := o.cronSecret()
	require.NoError(t, err)
	require.Equal(t, "Bearer "+secret, rq.got[0].headers["Authorization"])
	require.Equal(t, 200, run.Status)
	require.Equal(t, "ok", run.Body)

	// A later af cron run over the same root computes the identical secret.
	o2 := orchestratorAt(t, root, cronManifest)
	same, err := o2.cronSecret()
	require.NoError(t, err)
	require.Equal(t, secret, same)
}

func TestFireWith_RedactsTheSecretFromTheBody(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	o := orchestratorAt(t, root, cronManifest)
	secret, err := o.cronSecret()
	require.NoError(t, err)
	rq := &fakeRequester{answer: local.Delivery{URL: "http://127.0.0.1:1234/api/cron/tick", Status: 200,
		Body: "the route echoed the secret: " + secret + " and nothing else"}}
	job, err := o.cronJob("tick")
	require.NoError(t, err)
	run, err := o.fireWith(context.Background(), job, rq)
	require.NoError(t, err)
	require.NotContains(t, run.Body, secret)
	require.Contains(t, run.Body, "the route echoed the secret: ")
}

func TestCronSecretFor_CorruptKeyFileNamesThePathNotTheContent(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, StateDir), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, StateDir, cronKeyName), []byte("abc"), 0o600))
	_, err := CronSecretFor(root, "env")
	require.Error(t, err)
	require.NotContains(t, err.Error(), "abc")
}

func TestCron_NowherePrintsTheSecret(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	o := orchestratorAt(t, root, cronManifest)
	secret, err := CronSecretFor(root, o.envID)
	require.NoError(t, err)

	require.NotContains(t, fmt.Sprintf("%+v", o.Crons()), secret)

	bad := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(bad, StateDir), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(bad, StateDir, cronKeyName), []byte("abc"), 0o600))
	_, err = CronSecretFor(bad, "env")
	require.Error(t, err)
	require.NotContains(t, err.Error(), secret)
	require.NotContains(t, err.Error(), "abc")
}

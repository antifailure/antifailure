package env_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

// The manifest declares a variable nothing supplies, so a check that ran AFTER
// secret resolution would answer AF-SEC instead. The assertion on the code is
// what proves the migrate check comes first.
const migrateManifest = `
version: 1
name: migrate
services:
  - name: web
    kind: web
    command: node server.js
    port: 3000
    migrate: supabase db push
    env:
      - name: NEVER_SUPPLIED
`

func upWith(t *testing.T, files map[string]string) error {
	t.Helper()
	dir := t.TempDir()
	files["antifailure.yaml"] = strings.TrimSpace(migrateManifest) + "\n"
	for name, body := range files {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
	m, err := manifest.Load(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)
	o, err := env.New(env.Options{
		Root: dir, Manifest: m, Branch: "feature/migrate",
		Clock: clock.New(), Redactor: redact.New(), Progress: func(string) {},
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		_, _ = o.Down(ctx)
	})
	_, err = o.Up(context.Background())
	return err
}

func TestUp_RefusesAMigrateCommandTheImageCannotRunBeforeCreatingAnything(t *testing.T) {
	err := upWith(t, map[string]string{"package.json": `{"name":"app"}`})
	require.Error(t, err)
	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded), "not a coded error: %v", err)
	require.Equal(t, aferrors.AFBLD013, coded.Code())
	require.Contains(t, err.Error(), "supabase")
	require.Contains(t, err.Error(), "web")
}

func TestUp_AllowsAMigrateCommandTheImageHolds(t *testing.T) {
	err := upWith(t, map[string]string{"package.json": `{"devDependencies":{"supabase":"2.0.0"}}`})
	require.Error(t, err, "NEVER_SUPPLIED is not supplied, so Up has to stop somewhere")
	var coded *aferrors.Error
	if aferrors.As(err, &coded) {
		require.NotEqual(t, aferrors.AFBLD013, coded.Code())
	}
}

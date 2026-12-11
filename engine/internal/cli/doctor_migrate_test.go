package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const migrateDoctorManifest = "version: 1\nname: fixture\nservices:\n  - name: web\n    kind: web\n    command: npm start\n    port: 3000\n    migrate: supabase db push\n"

// A valid manifest whose migrate command the image can never run is the file af
// up refuses with AF-BLD-013, so doctor says so instead of passing it.
func TestDoctorManifest_FailsAMigrateCommandTheImageCannotRun(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(migrateDoctorManifest), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"), []byte(`{"name":"x"}`), 0o600))

	r := checkProjectManifest(context.Background(), &Env{WorkDir: dir}, nil)
	require.Equal(t, CheckFail, r.Status, r.Detail)
	require.Contains(t, r.Detail, "supabase")
	require.Contains(t, r.Detail, "web")
	require.True(t, strings.Contains(r.Remediation, "Dockerfile") && strings.Contains(r.Remediation, "af golden refresh"), r.Remediation)
}

func TestDoctorManifest_PassesWhenTheImageHoldsTheProgram(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(migrateDoctorManifest), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "package.json"),
		[]byte(`{"devDependencies":{"supabase":"2.0.0"}}`), 0o600))

	r := checkProjectManifest(context.Background(), &Env{WorkDir: dir}, nil)
	require.Equal(t, CheckPass, r.Status, r.Detail)
}

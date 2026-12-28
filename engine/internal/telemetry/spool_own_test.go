package telemetry

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/state"
)

func TestNewSpool_ASpoolThatIsPartOfTheRepositoryIsNotSent(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, state.DirName, SpoolDir)
	require.NoError(t, os.MkdirAll(dir, 0o750))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "1.ndjson"), []byte("{}\n"), 0o600))
	for _, args := range [][]string{{"init", "-q"}, {"add", "-Af"}} {
		out, err := exec.Command("git", append([]string{"-C", root}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	_, err := NewSpool(SpoolOptions{Dir: dir, Redactor: redact.New()})
	require.ErrorContains(t, err, "AF-RUN-056")
}

package cli_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
)

func TestDown_TakesAnEnvironmentFromAnOlderAfOnlyWhenAsked(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"),
		[]byte("version: 1\nname: shop\nservices:\n  - name: web\n    kind: web\n    path: .\n    port: 3000\n"), 0o600))
	labels := dockerutil.Managed(dockerutil.KindNetwork, env.LocalEnvID(dir, "shop", "main"), time.Now())
	d := fakes.NewDaemon(t, fakes.Held{Kind: "networks", Name: "af-shop", Labels: labels})
	t.Setenv("DOCKER_HOST", "tcp"+d.URL[len("http"):])

	refused := runCLI(t, dir, nil, "down", "--branch", "main")
	require.Equal(t, 10, refused.code, refused.stdout+refused.stderr)
	require.Contains(t, refused.stdout, "take-over")
	require.Equal(t, []string{"af-shop"}, d.Names())

	up := runCLI(t, dir, nil, "up", "--branch", "main")
	require.Equal(t, 5, up.code, up.stdout+up.stderr)
	require.Contains(t, up.stderr, "AF-RUN-058")
	require.NotContains(t, up.stdout, "still up", "what was left alone is not this run's")

	taken := runCLI(t, dir, nil, "down", "--branch", "main", "--take-over")
	require.Zero(t, taken.code, taken.stdout+taken.stderr)
	require.Empty(t, d.Names())
}

package env

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/build"
)

func TestFirstStartIgnoredDockerfile(t *testing.T) {
	var seen build.Request
	o, _ := parallelOrchestrator(t, parallelManifest("web")+"    build: { strategy: dockerfile, dockerfile: web/Dockerfile }\n", 1, false, func(_ context.Context, req build.Request) (build.Result, error) {
		seen = req
		return build.Result{ImageRef: "test"}, nil
	})
	require.NoError(t, os.WriteFile(filepath.Join(o.opts.Root, ".dockerignore"), []byte("web/\n"), 0600))
	require.NoError(t, os.WriteFile(filepath.Join(o.opts.Root, "web", "other"), []byte("ignored"), 0600))
	_, _, _, err := o.buildServices(t.Context(), &session{}, nil, nil)
	require.NoError(t, err)
	require.False(t, seen.Context.Has("web/other"))
	require.Equal(t, "FROM scratch\n", seen.Dockerfile)
}

func TestFirstStartIgnoredLink(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "instructions"), []byte("FROM scratch\n"), 0600))
	require.NoError(t, os.Symlink("instructions", filepath.Join(root, "Dockerfile")))
	ig, err := build.ParseIgnore(strings.NewReader("Dockerfile\n"))
	require.NoError(t, err)
	require.Empty(t, ignoredDockerfile(root, "Dockerfile", ig))
}

func TestReaderDistribution(t *testing.T) {
	var seen build.Request
	o, _ := parallelOrchestrator(t, parallelManifest("web")+"    build: { strategy: dockerfile, dockerfile: web/Dockerfile }\n", 1, false, func(_ context.Context, req build.Request) (build.Result, error) {
		seen = req
		return build.Result{ImageRef: "test"}, nil
	})
	for name, body := range map[string]string{"web/Dockerfile": "# Run npm run build-tools first\nFROM node AS build\nRUN npm ci --omit=dev\n\nCOPY . .\nFROM node AS release\nCOPY --from=build /app /app\n", "package.json": `{"scripts":{"build":"vite build","build-docker":"npm run build && docker build ."}}`, "package-lock.json": "{}"} {
		require.NoError(t, os.WriteFile(filepath.Join(o.opts.Root, name), []byte(body), 0600))
	}
	_, _, _, err := o.buildServices(t.Context(), &session{}, nil, nil)
	require.NoError(t, err)
	require.Empty(t, seen.Dockerfile, "the repository Dockerfile must run unchanged")
}

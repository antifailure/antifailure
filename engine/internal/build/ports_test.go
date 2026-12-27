package build

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEmptyBuildFolders(t *testing.T) {
	b := requireBuilder(t)
	const ignore = "cache/*\nskip\n"
	root := tree(t, map[string]string{
		"Dockerfile":    "FROM alpine:3.20\nCOPY . /site/\nRUN test -d /site/empty && test -d /site/cache && test ! -e /site/cache/.keep && test ! -e /site/skip\n",
		".dockerignore": ignore, "cache/.keep": "", "skip/file": "x",
	})
	require.NoError(t, os.Mkdir(filepath.Join(root, "empty"), 0755))
	out, err := exec.CommandContext(t.Context(), "docker", "build", root).CombinedOutput()
	require.NoError(t, err, "%s", out)
	_, err = buildAndClean(t, b, Request{Service: "web", Context: build(t, root, ignore), EnvID: "test-empty-folders"})
	require.NoError(t, err)
}

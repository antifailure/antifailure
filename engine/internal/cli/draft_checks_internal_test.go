package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// A repository with a Go module and tests and no service is drafted as a
// checks-only manifest. Before this, draftManifest refused it with AFDET001, and
// af ci then had nothing to run for a repository whose only check is go test.
func TestDraftManifest_GoOnlyRepositoryDraftsItsCheck(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.test/lib\n\ngo 1.24\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "lib.go"), []byte("package lib\n\nfunc One() int { return 1 }\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "lib_test.go"), []byte("package lib\n\nimport \"testing\"\n\nfunc TestOne(t *testing.T) {}\n"), 0o600))

	d, err := draftManifest(context.Background(), &Env{}, dir)
	require.NoError(t, err, "a checks-only repository must draft, not refuse with AFDET001")

	require.True(t, d.Manifest.ChecksOnly(), "nothing in this draft needs an environment")
	require.Empty(t, d.Manifest.Services)
	require.Len(t, d.Manifest.Checks, 1)
	c := d.Manifest.Checks[0]
	require.Equal(t, "go-test", c.Name)
	require.Equal(t, "go", c.Command)
	require.Equal(t, []string{"test", "./..."}, c.Args)
	require.Empty(t, c.Cwd)

	notes := strings.Join(d.notes(), "\n")
	require.Contains(t, notes, "drafted checks, no environment will be brought up",
		"the report says why nothing was brought up, so a reader does not look for an environment")
}

// A repository with nothing runnable is still refused: a check is what makes a
// checks-only draft a manifest worth writing.
func TestDraftManifest_NothingRunnableIsStillRefused(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("# notes\n"), 0o600))

	_, err := draftManifest(context.Background(), &Env{}, dir)
	require.Error(t, err)
	require.Contains(t, err.Error(), "AF-DET-001", "the refusal keeps its code")
}

package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// The two commands that rewrite antifailure.yaml both parse the file to decide
// whether the result is safe to write, and that answer covered only the first
// YAML document in it. Each of them could therefore damage a file the parser
// had just called valid.

// af github init appends its block to the end of the file as text. After a
// trailing "---" the end of the file is a second document, so the block was
// written where nothing reads it, the command reported it as added, and the
// next run appended it again because it still found no github block.
func TestEnsureGitHubBlock_DoesNotWriteTheBlockIntoASecondDocument(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	body := startManifest + "---\n"
	writeManifest(t, dir, body)
	path := filepath.Join(dir, "antifailure.yaml")

	configured, err := ensureGitHubBlock(path, dir)

	require.ErrorIs(t, err, aferrors.Coded(aferrors.AFGH004))
	require.Contains(t, err.Error(), "second YAML document")
	require.False(t, configured, "a block nothing reads was reported as added")
	got, readErr := os.ReadFile(path)
	require.NoError(t, readErr)
	require.Equal(t, body, string(got), "the manifest must be left as it was")
}

// af setup edits the first document and writes that back as the whole file,
// so a second document was deleted by an edit that reported success. The file
// is refused before it is edited and left as it was.
func TestSetManifestScalar_DoesNotDeleteASecondDocument(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	body := startManifest + "---\negress:\n  default: block\n"
	writeManifest(t, dir, body)
	path := filepath.Join(dir, "antifailure.yaml")

	err := setManifestScalar(path, []string{"database", "source_url_env"}, "PRODUCTION_DATABASE_URL")

	require.Error(t, err)
	require.Contains(t, err.Error(), "second YAML document")
	got, readErr := os.ReadFile(path)
	require.NoError(t, readErr)
	require.Equal(t, body, string(got), "the manifest must be left as it was")
}

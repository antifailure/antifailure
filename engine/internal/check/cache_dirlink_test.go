package check

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// dirLinkMessage is the reason a link to a directory is refused when the files
// behind it could match the pattern.
const dirLinkMessage = "is a link to a directory, so the files behind it cannot be keyed; name the files, or point the pattern at the real directory"

// dirLinkFixture is a repository with one source file under src/ and a real
// directory beside it, lib-real, that a link can point at.
func dirLinkFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"src/a.go":      "package src\n",
		"lib-real/x.go": "package lib\n",
	})
	return root
}

// A recursive pattern can match anything beneath a link to a directory, and the walk
// does not follow links, so the files behind it would be missing from the key. That
// is refused, and the message names the link.
func TestInputFiles_RecursivePatternRefusesALinkToADirectory(t *testing.T) {
	skipOnWindows(t)
	root := dirLinkFixture(t)
	require.NoError(t, os.Symlink("../lib-real", filepath.Join(root, "src", "vendor")))

	_, err := inputFiles(root, []string{"src/**/*.go"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "inputs: src/vendor "+dirLinkMessage)
}

// The same layout without the link keys the one real file and nothing else.
func TestInputFiles_RecursivePatternWithoutTheLinkIsFine(t *testing.T) {
	root := dirLinkFixture(t)

	files, err := inputFiles(root, []string{"src/**/*.go"})
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, "src/a.go", files[0].rel)
}

// A non-recursive pattern that cannot match beneath a link to a directory is not an
// error. src/*.go matches files one level down, and the link lib has no .go suffix,
// so nothing behind it can match.
func TestInputFiles_NonRecursiveLinkThatCannotMatchBeneathIsNotAnError(t *testing.T) {
	skipOnWindows(t)
	root := dirLinkFixture(t)
	require.NoError(t, os.Symlink("../lib-real", filepath.Join(root, "src", "lib")))

	files, err := inputFiles(root, []string{"src/*.go"})
	require.NoError(t, err)
	require.Len(t, files, 1)
	require.Equal(t, "src/a.go", files[0].rel)
}

// A non-recursive pattern deeper than the link can match beneath it, so the link is
// refused. src/*/*.go could match src/lib/x.go behind the link.
func TestInputFiles_NonRecursivePatternDeeperThanTheLinkIsRefused(t *testing.T) {
	skipOnWindows(t)
	root := dirLinkFixture(t)
	require.NoError(t, os.Symlink("../lib-real", filepath.Join(root, "src", "lib")))

	_, err := inputFiles(root, []string{"src/*/*.go"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "inputs: src/lib "+dirLinkMessage)
}

// A link to a directory that the final segment matches exactly keeps the existing
// describe error. src/* names the link itself, so the reason is the one describe
// has always given.
func TestInputFiles_ALinkExactlyMatchedByTheFinalSegmentKeepsItsError(t *testing.T) {
	skipOnWindows(t)
	root := dirLinkFixture(t)
	require.NoError(t, os.Symlink("../lib-real", filepath.Join(root, "src", "lib")))

	_, err := inputFiles(root, []string{"src/*"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "is a link to a directory, and a link to a directory cannot be keyed")
}

// The runner blocks the check before it runs, and it stores nothing. A check that
// could be answered from a record would otherwise hide files it never keyed.
func TestCache_RecursiveDirectoryLinkBlocksTheCheckBeforeItRuns(t *testing.T) {
	skipOnWindows(t)
	root, counter, spec := cacheRepo(t)
	writeTree(t, root, map[string]string{"lib-real/x.go": "package lib\n"})
	require.NoError(t, os.Symlink("../lib-real", filepath.Join(root, "src", "vendor")))
	r, _ := cacheRunner(t, root)

	res := one(t, r, spec)
	require.Equal(t, VerdictBlocked, res.Verdict, res.Detail)
	require.Contains(t, res.Detail, "inputs: src/vendor "+dirLinkMessage)
	require.Equal(t, 0, executions(t, counter), "the check must not run")
	require.Empty(t, storedEntries(t, r.CacheDir), "nothing is stored for a blocked check")
}

package check

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// rels is the cleaned relative paths of the files inputFiles returns, in order.
func rels(files []inputFile) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		out = append(out, f.rel)
	}
	return out
}

// A single star stays inside one directory, so "*.go" names the top level only.
func TestInputFiles_SingleStarStaysInOneDirectory(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"top.go": "package x\n", "src/deep.go": "package y\n"})
	files, err := inputFiles(root, []string{"*.go"})
	require.NoError(t, err)
	require.Equal(t, []string{"top.go"}, rels(files))
}

// A double star reaches every depth, and also matches zero directories, so
// "src/**/*.go" includes src/a.go and src/pkg/c.go alike.
func TestInputFiles_DoubleStarReachesEveryDepthAndNone(t *testing.T) {
	root, _ := keyFixture(t)
	files, err := inputFiles(root, []string{"src/**/*.go"})
	require.NoError(t, err)
	require.Equal(t, []string{"src/a.go", "src/b.go", "src/pkg/c.go"}, rels(files))
}

// A directory a glob matches is not a file and is not keyed.
func TestInputFiles_DirectoriesAreNotCounted(t *testing.T) {
	root, _ := keyFixture(t)
	files, err := inputFiles(root, []string{"src/*"})
	require.NoError(t, err)
	require.Equal(t, []string{"src/a.go", "src/b.go"}, rels(files), "src/pkg is a directory and is left out")
}

// Overlapping globs name the same file once, so a file is never hashed twice.
func TestInputFiles_OverlappingGlobsCountAFileOnce(t *testing.T) {
	root, _ := keyFixture(t)
	files, err := inputFiles(root, []string{"src/**/*.go", "src/a.go"})
	require.NoError(t, err)
	require.Equal(t, []string{"src/a.go", "src/b.go", "src/pkg/c.go"}, rels(files))
}

// Files come back in byte order of their cleaned path, so the key does not
// depend on the operating system. Uppercase sorts before lowercase in bytes.
func TestInputFiles_SortedInByteOrder(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"src/b.go": "b", "src/a.go": "a", "src/Z.go": "z"})
	files, err := inputFiles(root, []string{"src/*.go"})
	require.NoError(t, err)
	require.Equal(t, []string{"src/Z.go", "src/a.go", "src/b.go"}, rels(files))
}

// A glob that matches nothing is an error that names the glob. The message is the
// one a person reads in the report, so the test pins it.
func TestInputFiles_EmptyMatchNamesTheGlob(t *testing.T) {
	root, _ := keyFixture(t)
	_, err := inputFiles(root, []string{"src/**/*.rs"})
	require.EqualError(t, err,
		`inputs pattern "src/**/*.rs" matched no files, so there is nothing to key the cache on; fix the pattern or remove inputs`)
}

// One glob that matches nothing refuses the whole set, even when another glob
// matches. A check cannot be half watched.
func TestInputFiles_OneEmptyGlobRefusesTheWholeSet(t *testing.T) {
	root, _ := keyFixture(t)
	_, err := inputFiles(root, []string{"src/*.go", "docs/*.md"})
	require.ErrorContains(t, err, `"docs/*.md" matched no files`)
}

// Patterns that leave the manifest directory, are absolute, or misuse ** are
// refused before anything is read.
func TestInputFiles_PatternsThatEscapeOrAreMisusedAreRefused(t *testing.T) {
	root, _ := keyFixture(t)
	cases := map[string]string{
		"../outside/*.go": "leaves the directory that holds the manifest",
		"/etc/*":          "must be relative",
		"src/a**b.go":     "** must be a whole path segment",
		"src/[.go":        "is malformed",
	}
	for pattern, why := range cases {
		_, err := inputFiles(root, []string{pattern})
		require.ErrorContains(t, err, why, pattern)
	}
}

// A link inside the repository that points outside it is refused, because the
// check would depend on files the key does not hash. The link is not followed to
// read it, but it is followed to find where it goes.
func TestInputFiles_SymlinkOutsideTheRootIsAnError(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeTree(t, outside, map[string]string{"secret.go": "package x\n"})
	require.NoError(t, os.MkdirAll(filepath.Join(root, "src"), 0o755))
	require.NoError(t, os.Symlink(filepath.Join(outside, "secret.go"), filepath.Join(root, "src", "link.go")))
	_, err := inputFiles(root, []string{"src/*.go"})
	require.ErrorContains(t, err, "resolves outside the repository")
}

// A link whose target does not exist yet is keyed by its text, not refused: it
// points at nothing outside the repository, and what it points at may be made
// later, which the key then sees as a change.
func TestInputFiles_DanglingSymlinkIsKeyedByItsText(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(root, "src"), 0o755))
	require.NoError(t, os.Symlink("later.go", filepath.Join(root, "src", "link.go")))
	files, err := inputFiles(root, []string{"src/*.go"})
	require.NoError(t, err)
	require.Equal(t, []inputFile{{rel: "src/link.go", digest: "link:later.go"}}, files)
}

// The fixture for the matcher's own table: each segment is matched on its own,
// so the rules are visible without a file system.
func TestMatchSegments_Table(t *testing.T) {
	cases := []struct {
		pattern, path string
		want          bool
	}{
		{"*.go", "a.go", true},
		{"*.go", "x/a.go", false},
		{"src/**/*.go", "src/a.go", true},
		{"src/**/*.go", "src/x/y/a.go", true},
		{"src/**/*.go", "lib/a.go", false},
		{"**", "any/thing/here", true},
		{"src/**", "src", true},
		{"go.mod", "go.mod", true},
		{"go.mod", "go.sum", false},
	}
	for _, c := range cases {
		segs, err := splitPattern(c.pattern)
		require.NoError(t, err)
		require.Equal(t, c.want, matchSegments(segs, strings.Split(c.path, "/")), "%s against %s", c.pattern, c.path)
	}
}

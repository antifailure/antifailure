package check

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// keyFixture is a repository with source files under src/, and the spec whose
// key the tests compare. Each mutation changes one thing and must change the key.
func keyFixture(t *testing.T) (string, Spec) {
	t.Helper()
	root := t.TempDir()
	writeTree(t, root, map[string]string{
		"go.mod":        "module example\n",
		"src/a.go":      "package src\n\nfunc A() {}\n",
		"src/b.go":      "package src\n\nfunc B() {}\n",
		"src/pkg/c.go":  "package pkg\n",
		"notes/todo.md": "not an input\n",
	})
	spec := Spec{
		Name:       "unit",
		Command:    "go",
		Args:       []string{"test", "./..."},
		ExpectExit: 0,
		Inputs:     []string{"src/**/*.go", "go.mod"},
	}
	return root, spec
}

// writeTree writes files under root, creating their directories.
func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o644))
	}
}

// keyOf is the key the runner would compute for a spec in a root, with the
// digest given. It goes through the same inputFiles and cacheKey the runner uses.
func keyOf(t *testing.T, root string, s Spec, digest string) string {
	t.Helper()
	files, err := inputFiles(root, s.Inputs)
	require.NoError(t, err)
	return cacheKey(s, files, digest, envFingerprints(s.Env, os.LookupEnv, testMACKey()))
}

// Each case changes exactly one thing from the baseline and asserts the key
// changes. A key that did not change would let a run with different inputs be
// answered from an older pass.
func TestCacheKey_EveryDeclaredInputChangesTheKey(t *testing.T) {
	t.Run("two image tags", func(t *testing.T) {
		root, spec := keyFixture(t)
		spec.Image = "golang:1.26"
		base := keyOf(t, root, spec, "")
		spec.Image = "golang:1.27"
		require.NotEqual(t, base, keyOf(t, root, spec, ""))
	})
	type mutation struct {
		name   string
		mutate func(t *testing.T, root string, s *Spec, digest *string)
	}
	cases := []mutation{
		{"the image the check runs in changes", func(_ *testing.T, _ string, s *Spec, _ *string) { s.Image = "golang:1.27" }},
		{"one byte of one input changes", func(t *testing.T, root string, _ *Spec, _ *string) {
			writeTree(t, root, map[string]string{"src/a.go": "package src\n\nfunc A() {}\n\n"})
		}},
		{"an input file is deleted", func(t *testing.T, root string, _ *Spec, _ *string) {
			require.NoError(t, os.Remove(filepath.Join(root, "src", "b.go")))
		}},
		{"an input file is renamed with the same content and the same place in the sort order", func(t *testing.T, root string, _ *Spec, _ *string) {
			// a.go and aa.go sort before b.go, so the digests stay in the same order
			// and only the path differs. A rename that re-sorted the files would be
			// caught by the order alone and would not test the path at all.
			require.NoError(t, os.Rename(filepath.Join(root, "src", "a.go"), filepath.Join(root, "src", "aa.go")))
		}},
		{"a new file matching a glob is added", func(t *testing.T, root string, _ *Spec, _ *string) {
			writeTree(t, root, map[string]string{"src/new.go": "package src\n"})
		}},
		{"the args change", func(_ *testing.T, _ string, s *Spec, _ *string) {
			s.Args = []string{"test", "./pkg"}
		}},
		{"the args are reordered", func(_ *testing.T, _ string, s *Spec, _ *string) {
			s.Args = []string{"./...", "test"}
		}},
		{"the command changes", func(_ *testing.T, _ string, s *Spec, _ *string) {
			s.Command = "gotest"
		}},
		{"the working directory changes", func(_ *testing.T, _ string, s *Spec, _ *string) {
			s.Cwd = "src"
		}},
		{"expect_exit changes", func(_ *testing.T, _ string, s *Spec, _ *string) {
			s.ExpectExit = 3
		}},
		{"the service changes", func(_ *testing.T, _ string, s *Spec, _ *string) {
			s.Service = "api"
		}},
		{"the image digest changes", func(_ *testing.T, _ string, s *Spec, d *string) {
			s.Service = "api"
			*d = "sha256:new"
		}},
		{"the check name changes", func(_ *testing.T, _ string, s *Spec, _ *string) {
			s.Name = "unit-2"
		}},
		{"an input file becomes a symbolic link", func(t *testing.T, root string, _ *Spec, _ *string) {
			require.NoError(t, os.Remove(filepath.Join(root, "src", "b.go")))
			require.NoError(t, os.Symlink("a.go", filepath.Join(root, "src", "b.go")))
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			root, spec := keyFixture(t)
			digest := ""
			base := keyOf(t, root, spec, digest)
			c.mutate(t, root, &spec, &digest)
			require.NotEqual(t, base, keyOf(t, root, spec, digest), "the key must change when %s", c.name)
		})
	}
}

// The args are hashed as separate fields, so moving a boundary between two
// arguments changes the key even though the joined text is the same.
func TestCacheKey_ArgumentBoundariesAreNotAmbiguous(t *testing.T) {
	root, spec := keyFixture(t)
	spec.Args = []string{"ab", "c"}
	first := keyOf(t, root, spec, "")
	spec.Args = []string{"a", "bc"}
	require.NotEqual(t, first, keyOf(t, root, spec, ""), `["ab","c"] and ["a","bc"] must not hash the same`)
}

// The key is the same on every run and in every checkout. Mtime is not part of
// it, so a touched file that did not change is still a hit.
func TestCacheKey_StableAcrossRunsTouchesAndMoves(t *testing.T) {
	root, spec := keyFixture(t)
	base := keyOf(t, root, spec, "")

	require.Equal(t, base, keyOf(t, root, spec, ""), "running the key twice gives the same answer")

	later := time.Now().Add(48 * time.Hour)
	require.NoError(t, os.Chtimes(filepath.Join(root, "src", "a.go"), later, later))
	require.Equal(t, base, keyOf(t, root, spec, ""), "touching a file changes its mtime, not its key")

	moved := t.TempDir()
	copyTree(t, root, moved)
	require.Equal(t, base, keyOf(t, moved, spec, ""), "moving the whole repository keeps the key, because paths are relative to Root")
}

// Files created in a different order produce the same key, because the files
// are sorted by path before they are hashed.
func TestCacheKey_FileCreationOrderDoesNotMatter(t *testing.T) {
	spec := Spec{Name: "unit", Command: "go", Args: []string{"test"}, Inputs: []string{"src/*.go"}}
	files := map[string]string{"src/a.go": "a", "src/b.go": "b", "src/c.go": "c"}

	forward := t.TempDir()
	for _, rel := range []string{"src/a.go", "src/b.go", "src/c.go"} {
		writeTree(t, forward, map[string]string{rel: files[rel]})
	}
	backward := t.TempDir()
	for _, rel := range []string{"src/c.go", "src/b.go", "src/a.go"} {
		writeTree(t, backward, map[string]string{rel: files[rel]})
	}
	require.Equal(t, keyOf(t, forward, spec, ""), keyOf(t, backward, spec, ""))
}

// A symbolic link is keyed by its target text and by the content of the file it
// resolves to: changing the file behind it changes the key, and so does changing
// where it points.
func TestCacheKey_SymlinksAreKeyedByTheirTargetAndTheContentBehindThem(t *testing.T) {
	root := t.TempDir()
	writeTree(t, root, map[string]string{"src/real.go": "package src\n", "other.txt": "one\n"})
	require.NoError(t, os.Symlink("../other.txt", filepath.Join(root, "src", "link.go")))
	spec := Spec{Name: "unit", Command: "go", Args: []string{"test"}, Inputs: []string{"src/*.go"}}
	base := keyOf(t, root, spec, "")

	writeTree(t, root, map[string]string{"other.txt": "two, different content\n"})
	require.NotEqual(t, base, keyOf(t, root, spec, ""), "the file behind the link is part of the key, so changing it is a change")

	require.NoError(t, os.Remove(filepath.Join(root, "src", "link.go")))
	require.NoError(t, os.Symlink("real.go", filepath.Join(root, "src", "link.go")))
	require.NotEqual(t, base, keyOf(t, root, spec, ""), "a link that points somewhere else is a change")
}

// copyTree copies the regular files and symbolic links under src into dst, the
// way a checkout into another directory would arrive.
func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o755)
		case d.Type()&fs.ModeSymlink != 0:
			link, err := os.Readlink(p)
			if err != nil {
				return err
			}
			return os.Symlink(link, target)
		default:
			body, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			return os.WriteFile(target, body, 0o644)
		}
	})
	require.NoError(t, err)
}

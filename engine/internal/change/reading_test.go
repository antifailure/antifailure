package change_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// oddNames are names git quotes, or that read like part of a diff.
var oddNames = []string{
	"a quote\".go", "a line\nbreak.go", "a tab\t.go", "a space b/c.go", "back\\slash.go",
	"caf\u00e9.go", " leading.go", "trailing .go", "--- a.go", "=>.go", "dir b/dir b/x.go", "'.go",
}

// Every path git names is in the change, whatever its name is, whatever happened
// to it, and however the person's git is set up to print.
func TestReading_NoPathVanishes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("skipped: Windows has no such names")
	}
	for name, config := range map[string][]string{
		"git as it comes": nil,
		"no prefixes":     {"diff.noprefix", "true"},
		"mnemonic":        {"diff.mnemonicPrefix", "true"},
		"relative":        {"diff.relative", "true"},
		"submodule logs":  {"diff.submodule", "log"},
		"quiet modules":   {"diff.ignoreSubmodules", "all"},
		"no renames":      {"diff.renames", "false"},
		"raw names":       {"core.quotePath", "false"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newTree(t)
			if config != nil {
				r.git(append([]string{"config"}, config...)...)
			}
			r.git("checkout", "-q", "main")
			for _, odd := range oddNames {
				r.write("gone/"+odd, "gone "+odd+"\n")
				r.write("moved/"+odd, strings.Repeat("moved "+odd+"\n", 20))
				r.write("run/"+odd, "#!/bin/sh\n")
			}
			r.write("blob.zzz", "a\x00b")
			r.write("swapped.md", "text\n")
			r.commit("before")
			r.git("checkout", "-q", "-B", "feature")

			want := map[string]bool{}
			for _, odd := range oddNames {
				require.NoError(t, os.Remove(filepath.Join(r.dir, "gone", odd)))
				from, to := filepath.Join(r.dir, "moved", odd), filepath.Join(r.dir, "docs", odd+".md")
				require.NoError(t, os.MkdirAll(filepath.Dir(to), 0o755))
				require.NoError(t, os.Rename(from, to))
				require.NoError(t, os.Chmod(filepath.Join(r.dir, "run", odd), 0o755))
				r.write("new/"+odd, "new\n")
				for _, p := range []string{"gone/" + odd, "moved/" + odd, "docs/" + odd + ".md", "run/" + odd, "new/" + odd} {
					want[p] = true
				}
			}
			r.write("blob.zzz", "a\x00c")
			require.NoError(t, os.Remove(filepath.Join(r.dir, "swapped.md")))
			require.NoError(t, os.Symlink("docs/guide.md", filepath.Join(r.dir, "swapped.md")))
			want["blob.zzz"], want["swapped.md"] = true, true

			check := func(files []change.File, truncated bool, err error) {
				t.Helper()
				require.NoError(t, err)
				require.False(t, truncated)
				got := map[string]bool{}
				for _, f := range change.WithRemoved(files) {
					got[f.Path] = true
				}
				require.Equal(t, want, got)
				for _, f := range files {
					if strings.HasPrefix(f.Path, "new/") {
						require.Equal(t, []change.AddedLine{{N: 1, Text: "new"}}, f.AddedLines, "the lines of %q", f.Path)
					}
				}
			}
			check(change.FromWorkingTree(context.Background(), r.dir, "main"))
			r.commit("after")
			check(change.FromWorkingTree(context.Background(), r.dir, "main"))
			check(change.FromGit(context.Background(), change.GitOptions{Dir: r.dir, Base: "main"}))
		})
	}
}

// A submodule under docs is code of any kind, and nothing of it is in the diff.
func TestReading_ARepositoryInsideThisOneIsNeverProse(t *testing.T) {
	r := newTree(t)
	inner := newTree(t)
	// Somebody who does not want to see them still changed them.
	r.git("config", "diff.ignoreSubmodules", "all")
	r.git("-c", "protocol.file.allow=always", "submodule", "--quiet", "add", inner.dir, "docs/theme")
	out, err := exec.Command("git", "-C", r.dir, "diff", "--cached", "--name-only", "--ignore-submodules=none").Output()
	require.NoError(t, err)
	require.Contains(t, string(out), "docs/theme")
	r.commit("a submodule")
	r.git("checkout", "-q", "-B", "main")
	r.git("checkout", "-q", "-B", "feature")
	inner.write("app/main.go", "package main // other\n")
	inner.commit("other")
	r.git("-C", "docs/theme", "pull", "-q", inner.dir, "feature")
	p := r.profile()
	require.Contains(t, p.Unclassified, "docs/theme", "%+v", p.Facts)
	require.True(t, p.Everything)

	nested := newTree(t)
	require.NoError(t, os.MkdirAll(filepath.Join(nested.dir, "docs", "other"), 0o755))
	nested.git("-C", "docs/other", "init", "-q")
	nested.write("docs/other/main.go", "package main\n")
	nested.git("-C", "docs/other", "add", "-A")
	nested.git("-C", "docs/other", "commit", "-qm", "x")
	p = nested.profile()
	require.Contains(t, p.Unclassified, "docs/other")
}

// Moving code to where nothing reads it is taking code away.
func TestAnalyze_ARenameIsADeletionAndANewFile(t *testing.T) {
	m := &schema.Manifest{Services: []schema.Service{{Name: "web", Kind: schema.ServiceWeb, Path: "src"}}}
	of := func(files ...change.File) *change.Profile {
		return change.Analyze(change.Options{Manifest: m, Files: files})
	}
	paths := []string{"src/auth.ts", "docs/auth.md", "test/auth.ts", "migrations/1.sql", "a.css", "x.zzz",
		"antifailure.yaml", "package.json", "main.tf", ".github/workflows/a.yml"}
	for _, from := range paths {
		for _, to := range paths {
			moved := of(change.File{Path: to, OldPath: from, Status: change.StatusRenamed})
			apart := of(change.File{Path: from, Status: change.StatusDeleted}, change.File{Path: to, Status: change.StatusAdded})
			require.Equal(t, apart.Selected(), moved.Selected(), "%s to %s", from, to)
			require.Equal(t, apart.Everything, moved.Everything, "%s to %s", from, to)
			require.Equal(t, 1, moved.Files, "one file was moved")
		}
	}
}

// A patch nobody could match file for file still loses no path.
func TestReading_ACutPatchNamesEveryPath(t *testing.T) {
	r := newTree(t)
	r.write("app/big.go", strings.Repeat(strings.Repeat("x", 1023)+"\n", change.MaxDiffBytes>>10))
	r.write("migrations/9999.sql", "SELECT 1;\n")
	r.commit("more than is read")
	files, truncated, err := change.FromWorkingTree(context.Background(), r.dir, "main")
	require.NoError(t, err)
	require.True(t, truncated)
	require.Contains(t, byPath(files), "migrations/9999.sql")
}

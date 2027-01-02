package gitindex

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
)

func TestFilesPreservesIndexedNamesOnly(t *testing.T) {
	root := t.TempDir()
	t.Setenv("GIT_DIR", filepath.Join(root, ".git"))
	t.Setenv("GIT_WORK_TREE", root)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(root, ".git", "index"))
	if err := exec.Command("git", "init", "-q", root).Run(); err != nil {
		t.Fatal(err)
	}
	const name = "line one\nline two"
	for _, file := range []string{name, "scratch"} {
		if err := os.WriteFile(filepath.Join(root, file), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := exec.Command("git", "-C", root, "add", name).Run(); err != nil {
		t.Fatal(err)
	}
	got, err := Files(root)
	if err != nil || !slices.Equal(got, []string{name}) {
		t.Fatalf("Files = %q, %v; want only %q", got, err, name)
	}
}

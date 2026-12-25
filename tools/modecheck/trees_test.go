package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// lay writes a tree of files under a scratch root and returns the root.
func lay(t *testing.T, files ...string) string {
	t.Helper()
	root := t.TempDir()
	for _, rel := range files {
		full := filepath.Join(root, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("The proxy has seven modes.\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// The documentation is one of four places this reads. With its directory gone,
// renamed by a move for instance, the walk skipped it and returned the site,
// the console and the README as though that were everything: the same passing
// line, a smaller number in it, and no page of documentation opened.
func TestATreeThatIsNotThereIsNotSkipped(t *testing.T) {
	root := lay(t, "www/app/page.tsx", "console/app/page.tsx", "README.md")

	files, err := prose(root)
	if err == nil {
		t.Fatalf("the documentation tree is missing and the walk returned %d files without a word: %v", len(files), files)
	}
	if !strings.Contains(err.Error(), "docs/src/content/docs") {
		t.Errorf("the error does not name the tree that is missing: %v", err)
	}
}

// The other half: with every tree present, each one is read, and what a build
// leaves behind is not.
func TestEveryTreeThatIsThereIsRead(t *testing.T) {
	root := lay(t,
		"www/app/page.tsx", "console/app/page.tsx", "docs/src/content/docs/egress.md", "README.md",
		"www/node_modules/pkg/readme.md", "www/out/page.tsx")

	files, err := prose(root)
	if err != nil {
		t.Fatal(err)
	}
	want := "README.md console/app/page.tsx docs/src/content/docs/egress.md www/app/page.tsx"
	if got := strings.Join(files, " "); got != want {
		t.Errorf("read %q, want %q", got, want)
	}
}

// A tree that is a symbolic link to a directory. The walk does not follow a
// link, so it would read nothing there and pass on the other three. It is
// refused by name, the same as a tree that is not there.
func TestATreeThatIsALinkIsNotPassedOver(t *testing.T) {
	root := lay(t, "www/app/page.tsx", "console/app/page.tsx", "README.md", "moved/egress.md")
	if err := os.MkdirAll(filepath.Join(root, "docs", "src", "content"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "moved"), filepath.Join(root, "docs", "src", "content", "docs")); err != nil {
		t.Fatal(err)
	}

	files, err := prose(root)
	if err == nil {
		t.Fatalf("the documentation tree is a link and the walk returned %d files without a word: %v", len(files), files)
	}
	if !strings.Contains(err.Error(), "docs/src/content/docs") {
		t.Errorf("the error does not name the tree that is a link: %v", err)
	}
}

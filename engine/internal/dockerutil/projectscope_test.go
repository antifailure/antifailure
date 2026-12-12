package dockerutil

import (
	"os"
	"path/filepath"
	"testing"
)

func TestProjectScope(t *testing.T) {
	// Empty root returns empty string
	if got := ProjectScope(""); got != "" {
		t.Errorf("ProjectScope(\"\") = %q, want empty string", got)
	}

	// Create a temporary directory for stable paths
	tmpDir := t.TempDir()

	// Same path returns same scope
	path1 := filepath.Join(tmpDir, "project-a")
	if err := os.MkdirAll(path1, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	scope1 := ProjectScope(path1)
	scope1Again := ProjectScope(path1)
	if scope1 != scope1Again {
		t.Errorf("ProjectScope(%q) not stable: %q != %q", path1, scope1, scope1Again)
	}
	if len(scope1) != 16 {
		t.Errorf("ProjectScope(%q) length = %d, want 16", path1, len(scope1))
	}

	// Different path returns different scope
	path2 := filepath.Join(tmpDir, "project-b")
	if err := os.MkdirAll(path2, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	scope2 := ProjectScope(path2)
	if scope1 == scope2 {
		t.Errorf("ProjectScope(%q) == ProjectScope(%q), want different", path1, path2)
	}
	if len(scope2) != 16 {
		t.Errorf("ProjectScope(%q) length = %d, want 16", path2, len(scope2))
	}

	// Absolute path with trailing slash cleaned returns same scope
	path1WithSlash := path1 + "/"
	scope1Slash := ProjectScope(path1WithSlash)
	if scope1Slash != scope1 {
		t.Errorf("ProjectScope with trailing slash differs: %q != %q", scope1Slash, scope1)
	}

	// Path with symlinks - Clean should normalize to target
	linkPath := filepath.Join(tmpDir, "link-to-a")
	if err := os.Symlink(path1, linkPath); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	scopeLink := ProjectScope(linkPath)
	if scopeLink != scope1 {
		t.Errorf("ProjectScope(symlink) != ProjectScope(target): %q != %q", scopeLink, scope1)
	}
}

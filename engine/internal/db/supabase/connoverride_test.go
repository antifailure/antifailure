package supabase

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// TestConnOverrideReplacesTheBranchConnectionWithoutAnyProbe verifies that
// ConnOverride replaces the branch connection string and that no probe runs
// when it is set. The probes do a DNS lookup and a UDP dial, and a test must
// make neither.
func TestConnOverrideReplacesTheBranchConnectionWithoutAnyProbe(t *testing.T) {
	t.Run("override returns the provided connection string", func(t *testing.T) {
		overrideConn := secrets.New("postgres://u:p@127.0.0.1:1/db?sslmode=disable")
		p, err := New(Options{
			Token:      secrets.New("t"),
			ProjectRef: "abcdef",
			ConnOverride: func(d Detail) secrets.Value {
				return overrideConn
			},
		})
		if err != nil {
			t.Fatalf("New failed: %v", err)
		}
		// Set probes that fail if called. A probe must not run when ConnOverride is set.
		p.hasIPv4 = func(ctx context.Context, host string) bool {
			t.Fatal("hasIPv4 probe must not be called when ConnOverride is set")
			return false
		}
		p.hasIPv6Route = func() bool {
			t.Fatal("hasIPv6Route probe must not be called when ConnOverride is set")
			return false
		}
		detail := Detail{
			Ref:    "abcdef",
			DBHost: "db.abcdef.supabase.co",
			DBPort: 5432,
			DBUser: "postgres",
			DBPass: secrets.New("x"),
		}
		got := p.directConn(context.Background(), detail)
		if got != overrideConn {
			t.Fatalf("directConn returned %q, want %q", got.Reveal(), overrideConn.Reveal())
		}
	})

	t.Run("no override returns the connString result when hasIPv4 is true", func(t *testing.T) {
		p, err := New(Options{
			Token:      secrets.New("t"),
			ProjectRef: "abcdef",
		})
		if err != nil {
			t.Fatalf("New failed: %v", err)
		}
		p.hasIPv4 = func(ctx context.Context, host string) bool {
			return true
		}
		p.hasIPv6Route = func() bool {
			t.Fatal("hasIPv6Route probe must not be called when hasIPv4 returns true")
			return false
		}
		detail := Detail{
			Ref:    "abcdef",
			DBHost: "db.abcdef.supabase.co",
			DBPort: 5432,
			DBUser: "postgres",
			DBPass: secrets.New("branch-p+ass/word"),
		}
		want := connString(detail).Reveal()
		got := p.directConn(context.Background(), detail)
		if got.Reveal() != want {
			t.Fatalf("directConn returned %q, want %q", got.Reveal(), want)
		}
	})
}

// TestConnOverrideIsSetOnlyByTests walks the engine module tree and fails if
// ConnOverride or connOverride appears in any .go file other than
// engine/internal/db/supabase/supabase.go and
// engine/internal/db/supabase/copy.go. A production path that sets it would
// let configuration redirect the database a golden is built in.
func TestConnOverrideIsSetOnlyByTests(t *testing.T) {
	// Find the engine directory: three levels up from this test file.
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller(0) failed")
	}
	supabaseDir := filepath.Dir(thisFile)
	internalDir := filepath.Dir(supabaseDir)
	dbDir := filepath.Dir(internalDir)
	engineDir := filepath.Dir(dbDir)

	allowedFiles := map[string]bool{
		"internal/db/supabase/supabase.go": true,
		"internal/db/supabase/copy.go":     true,
	}

	skipDirs := map[string]bool{
		"node_modules": true,
		"testdata":     true,
		".git":         true,
	}

	var violations []string

	err := filepath.Walk(engineDir, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		if info.IsDir() {
			if skipDirs[info.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(info.Name(), ".go") || strings.HasSuffix(info.Name(), "_test.go") {
			return nil
		}
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		// Get the path relative to engineDir for comparison
		relPath, err := filepath.Rel(engineDir, path)
		if err != nil {
			return err
		}
		relPath = filepath.ToSlash(relPath)
		if allowedFiles[relPath] {
			return nil
		}
		// Check for ConnOverride or connOverride identifiers
		// We look for the identifier as a whole word to avoid false positives
		// in comments or strings that happen to contain the substring.
		// The patterns we care about are:
		//   ConnOverride (exported field in Options, or assignment)
		//   connOverride (unexported field in Provider, or assignment/access)
		src := string(content)
		if strings.Contains(src, "ConnOverride") || strings.Contains(src, "connOverride") {
			// Verify it's actually an identifier usage, not just in a comment
			// by checking for typical Go patterns. We'll be conservative and
			// flag any occurrence in non-allowed files.
			violations = append(violations, fmt.Sprintf("%s: contains ConnOverride or connOverride identifier", relPath))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk failed: %v", err)
	}
	if len(violations) > 0 {
		t.Fatalf("ConnOverride/connOverride found in production files (forbidden - a production path that sets it would let configuration redirect the database a golden is built in):\n%s", strings.Join(violations, "\n"))
	}
}

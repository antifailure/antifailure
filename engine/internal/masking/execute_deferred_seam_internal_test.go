package masking

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// beforeKeyCheck is a seam that lets a test break a foreign key on purpose, to
// prove the check at the end of a deferred group rolls everything back. If
// production code ever assigned it, a run could skip or corrupt that check, so
// this fails the build of the tests when any non test file in the package
// mentions it other than to declare it and to call it.
func TestTheKeyCheckSeamIsNeverSetOutsideTests(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		body, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for i, line := range strings.Split(string(body), "\n") {
			trim := strings.TrimSpace(line)
			if strings.HasPrefix(trim, "//") || !strings.Contains(trim, "beforeKeyCheck") {
				continue
			}
			declared := strings.HasPrefix(trim, "beforeKeyCheck func(")
			called := strings.Contains(trim, "e.beforeKeyCheck != nil") || strings.Contains(trim, "e.beforeKeyCheck(ctx, tx)")
			if !declared && !called {
				t.Errorf("%s:%d uses the test seam beforeKeyCheck: %s", f, i+1, trim)
			}
		}
	}
}

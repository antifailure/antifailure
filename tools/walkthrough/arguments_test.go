package main

import (
	"strings"
	"testing"
	"time"
)

// Every way the tool is called names the example that is then walked.
func TestArguments_TheExampleThatIsNamedIsTheOneThatIsWalked(t *testing.T) {
	for line, want := range map[string]struct {
		root, example string
		budget        time.Duration
	}{
		". --example django-api --budget 20m": {".", "django-api", 20 * time.Minute},
		"--example next-app /repo":            {"/repo", "next-app", 0},
		".":                                   {".", "go-api", 0},
		"":                                    {".", "go-api", 0},
	} {
		root, example, budget, err := arguments(strings.Fields(line))
		if err != nil || root != want.root || example != want.example || budget != want.budget {
			t.Errorf("%q: got %q %q %s %v", line, root, example, budget, err)
		}
	}
	for _, line := range []string{". --example django-api extra words", "/a --budget 1m /b", ". --examples x"} {
		if _, _, _, err := arguments(strings.Fields(line)); err == nil {
			t.Errorf("%q was accepted", line)
		}
	}
}

func TestTwoRootsIncludingDot(t *testing.T) {
	if _, _, _, err := arguments([]string{".", "--example", "django-api", "/other"}); err == nil {
		t.Fatal("accepted two folders")
	}
}

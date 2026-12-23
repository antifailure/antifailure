package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The recipes below are gates written in shell inside the justfile, and until
// this file nothing had ever watched one of them refuse. Everything else here
// reads the justfile to compare it with the workflows; this runs a recipe.
//
// A recipe is taken out of the real justfile and executed as the script `just`
// would have written for it, against commands this test puts first on PATH. A
// copy of the recipe in a fixture would go on passing while the real one
// changed underneath it.

// recipeScript returns a shebang recipe of the repository's justfile as a
// script on disk.
//
// It refuses a recipe it could not run faithfully: one with no shebang runs
// line by line under `set shell`, and one with a `{{` in it needs just to
// expand it. Both would be a test of something other than the recipe.
func recipeScript(t *testing.T, name string) string {
	t.Helper()
	source, err := os.ReadFile(filepath.Join("..", "..", "justfile"))
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range justRecipes(string(source)) {
		if r.name != name {
			continue
		}
		if !r.oneShell {
			t.Fatalf("recipe %s has no shebang, so it is not one script and this cannot run it as one", name)
		}
		body := strings.Join(r.lines, "\n") + "\n"
		if strings.Contains(body, "{{") {
			t.Fatalf("recipe %s has an interpolation in it, which only just can expand", name)
		}
		path := filepath.Join(t.TempDir(), name+".sh")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	t.Fatalf("the justfile has no recipe named %s, so this test would be asserting nothing", name)
	return ""
}

// stub writes a command of this name into dir, which runRecipe then puts first
// on PATH. It prints `stdout`, and `stderr` on the other stream, and exits with
// `code`. Neither text may hold a single quote, which is what it is quoted in.
func stub(t *testing.T, dir, name, stdout, stderr string, code int) {
	t.Helper()
	script := "#!/bin/sh\n"
	if stdout != "" {
		script += "printf '%s\\n' '" + stdout + "'\n"
	}
	if stderr != "" {
		script += "printf '%s\\n' '" + stderr + "' >&2\n"
	}
	script += "exit " + strconv.Itoa(code) + "\n"
	if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil { //nolint:gosec // a command has to be executable
		t.Fatal(err)
	}
}

// runRecipe runs a recipe with `bin` first on PATH and returns what it printed
// and whether it exited zero.
func runRecipe(t *testing.T, script, bin, dir string) (string, bool) {
	t.Helper()
	cmd := exec.Command("bash", script)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	out, err := cmd.CombinedOutput()
	var exited *exec.ExitError
	if err != nil && !errors.As(err, &exited) {
		t.Fatalf("the recipe could not be run at all: %v\n%s", err, out)
	}
	return string(out), err == nil
}

// gofmt exits non-zero on a file it cannot parse and lists nothing for it, so
// an empty list from a gofmt that had stopped read as a formatted tree. CI's
// Format step runs under `bash -e` and stops on the same failure, which made
// this the one place the two disagreed: a syntax error in a file the local
// machine never compiles was green here and red there.
func TestAFormatterThatFailedIsNotAFormattedTree(t *testing.T) {
	script := recipeScript(t, "fmt-check")
	bin := t.TempDir()
	stub(t, bin, "gofmt", "", "engine/internal/secrets/keyring_windows.go:12:1: expected declaration", 2)

	out, ok := runRecipe(t, script, bin, t.TempDir())
	if ok {
		t.Fatalf("a gofmt that exited 2 was reported as a formatted tree:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.TrimSpace(line) == "formatted" {
			t.Errorf("it printed the passing word after gofmt failed:\n%s", out)
		}
	}
}

// The other two answers, so the refusal above is not a recipe that refuses
// everything.
func TestTheFormatCheckStillTellsFormattedFromNot(t *testing.T) {
	script := recipeScript(t, "fmt-check")

	clean := t.TempDir()
	stub(t, clean, "gofmt", "", "", 0)
	if out, ok := runRecipe(t, script, clean, t.TempDir()); !ok || !strings.Contains(out, "formatted") {
		t.Errorf("a gofmt that listed nothing and exited 0 was refused:\n%s", out)
	}

	dirty := t.TempDir()
	stub(t, dirty, "gofmt", "engine/internal/cli/root.go", "", 0)
	out, ok := runRecipe(t, script, dirty, t.TempDir())
	if ok {
		t.Fatalf("a tree with an unformatted file passed:\n%s", out)
	}
	if !strings.Contains(out, "engine/internal/cli/root.go") {
		t.Errorf("the refusal does not name the file that is not formatted:\n%s", out)
	}
}

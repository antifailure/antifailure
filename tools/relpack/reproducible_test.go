package relpack

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The comparing half of tools/release/reproducible.sh, run as the script has
// it against two build trees this test lays out by hand.
//
// The building half needs two full compiles of the engine and is what `just
// reproducible` is for. The verdict is the half nothing had ever watched
// refuse: it hashed two files that were not there to two empty strings and
// called them the same, so the one state build.sh has really been in, a staged
// directory with no binary in it, read as a reproducible release.
//
// Everything from the line `failed=0` to the end of the script is executed
// unchanged, with the four variables the building half would have set. A test
// of a copy would go on passing while the script changed underneath it.
const verdictStarts = "\nfailed=0\n"

const (
	fixtureVersion  = "9.9.9"
	fixturePlatform = "linux/amd64"
	fixtureName     = "antifailure_9.9.9_linux_amd64"
)

// verdict runs the script's comparison over two trees and returns what it
// printed and whether it exited zero.
func verdict(t *testing.T, one, two string) (string, bool) {
	t.Helper()
	root := repoRoot(t)
	body, err := os.ReadFile(filepath.Join(root, "tools", "release", "reproducible.sh"))
	if err != nil {
		t.Fatal(err)
	}
	at := strings.Index(string(body), verdictStarts)
	if at < 0 {
		t.Fatalf("reproducible.sh no longer has a line reading failed=0, so this test " +
			"cannot find where its comparison starts and would be asserting nothing")
	}
	script := "set -euo pipefail\n" + string(body)[at:]
	cmd := exec.Command("bash", "-c", script)
	cmd.Env = append(os.Environ(),
		"platforms="+fixturePlatform, "bare="+fixtureVersion, "one="+one, "two="+two)
	out, err := cmd.CombinedOutput()
	var exited *exec.ExitError
	if err != nil && !errors.As(err, &exited) {
		t.Fatalf("the comparison could not be run at all: %v\n%s", err, out)
	}
	return string(out), err == nil
}

// buildTree lays out what one run of build.sh leaves behind: the staged binary
// and the archive. An empty body means that file was never written.
func buildTree(t *testing.T, binary, archive string) string {
	t.Helper()
	dir := t.TempDir()
	for path, body := range map[string]string{
		filepath.Join("stage", fixtureName, "af"):    binary,
		filepath.Join("dist", fixtureName+".tar.gz"): archive,
	} {
		full := filepath.Join(dir, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if body == "" {
			continue
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The positive control. A comparison that refused everything would satisfy
// both refusals below.
func TestTwoIdenticalBuildsAreReportedReproducible(t *testing.T) {
	out, ok := verdict(t, buildTree(t, "binary", "archive"), buildTree(t, "binary", "archive"))
	if !ok {
		t.Fatalf("two identical builds were refused:\n%s", out)
	}
	if !strings.Contains(out, "produce the same release artifact") {
		t.Errorf("the pass does not say what passed:\n%s", out)
	}
}

func TestTwoDifferentArchivesAreRefused(t *testing.T) {
	out, ok := verdict(t, buildTree(t, "binary", "archive"), buildTree(t, "binary", "another archive"))
	if ok {
		t.Fatalf("two builds whose archives differ were reported reproducible:\n%s", out)
	}
	if !strings.Contains(out, "DIFF  the "+fixturePlatform+" archive") {
		t.Errorf("the refusal does not name the archive as what differs:\n%s", out)
	}
}

// The state build.sh was in when it wrote the binary under engine/ rather than
// into the staged directory: both builds are missing the same file and the
// archives, assembled without it, agree. That is two builds agreeing about a
// release with no `af` in it.
func TestABinaryNeitherBuildProducedIsNotTheSameBinary(t *testing.T) {
	out, ok := verdict(t, buildTree(t, "", "archive"), buildTree(t, "", "archive"))
	if ok {
		t.Fatalf("two builds that both produced no binary were reported reproducible:\n%s", out)
	}
	if strings.Contains(out, "produce the same release artifact") {
		t.Errorf("it printed the passing sentence about files that do not exist:\n%s", out)
	}
	if !strings.Contains(out, "MISSING  the "+fixturePlatform+" binary") {
		t.Errorf("the refusal does not say the binary was never built:\n%s", out)
	}
}

// Two hashes that came out empty are not two hashes that agree. A shasum that
// fails, on a file it cannot read or on a machine where it is not installed,
// prints nothing, and the check must say so rather than call the builds the
// same.
func TestArtifactsShasumGaveNoHashForAreNotTheSame(t *testing.T) {
	stub := t.TempDir()
	if err := os.WriteFile(filepath.Join(stub, "shasum"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", stub+string(os.PathListSeparator)+os.Getenv("PATH"))

	out, ok := verdict(t, buildTree(t, "binary", "archive"), buildTree(t, "binary", "archive"))
	if ok {
		t.Fatalf("two builds whose artifacts could not be hashed were reported reproducible:\n%s", out)
	}
	if strings.Contains(out, "produce the same release artifact") {
		t.Errorf("it printed the passing sentence about hashes it never had:\n%s", out)
	}
	if !strings.Contains(out, "UNHASHED  the "+fixturePlatform+" binary") {
		t.Errorf("the refusal does not say the binary was not hashed:\n%s", out)
	}
}

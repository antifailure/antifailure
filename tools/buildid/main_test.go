package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const sha40 = "1a2b3c4d5e6f7a8b9c0d1e2f3a4b5c6d7e8f9a0b"

// The id is built from the instant, not from the offset it was written with,
// so each row names a moment in two ways and both must produce one answer.
func TestFormat(t *testing.T) {
	cases := []struct {
		name string
		at   string
		sha  string
		want string
	}{
		{"known UTC instant", "2026-12-12T15:30:45Z", sha40, "20261212-153045-1a2b3c4"},
		{"plus two hours is converted to UTC", "2026-12-12T17:30:45+02:00", sha40, "20261212-153045-1a2b3c4"},
		{"minus five hours is converted to UTC", "2026-12-12T10:30:45-05:00", sha40, "20261212-153045-1a2b3c4"},
		{"offset pushes the date forward past midnight", "2026-12-31T23:30:00-01:00", sha40, "20270101-003000-1a2b3c4"},
		{"offset pulls the date back past midnight", "2027-01-01T00:30:00+01:00", sha40, "20261231-233000-1a2b3c4"},
		{"exactly seven characters of sha", "2026-12-12T15:30:45Z", "1a2b3c4", "20261212-153045-1a2b3c4"},
		{"only the first seven characters are used", "2026-12-12T15:30:45Z", "1a2b3c4ffffffffffffffffffffffffffffffff", "20261212-153045-1a2b3c4"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			when, err := time.Parse(time.RFC3339, c.at)
			if err != nil {
				t.Fatalf("bad test time %q: %v", c.at, err)
			}
			got, err := Format(when, c.sha)
			if err != nil {
				t.Fatalf("Format(%s, %s): %v", c.at, c.sha, err)
			}
			if got != c.want {
				t.Fatalf("Format(%s, %s) = %q, want %q", c.at, c.sha, got, c.want)
			}
			if !Valid(got) {
				t.Fatalf("Format produced %q, which Valid rejects", got)
			}
		})
	}
}

func TestFormatRejectsShaThatCannotMatch(t *testing.T) {
	when := time.Date(2026, 12, 12, 15, 30, 45, 0, time.UTC)
	cases := map[string]string{
		"empty":                "",
		"six characters":       "1a2b3c",
		"not hex":              "1a2b3cZ",
		"uppercase hex":        "1A2B3C4D",
		"space before the sha": " 1a2b3c4d",
	}
	for name, sha := range cases {
		t.Run(name, func(t *testing.T) {
			if got, err := Format(when, sha); err == nil {
				t.Fatalf("Format accepted %q and returned %q", sha, got)
			}
		})
	}
}

func TestValid(t *testing.T) {
	cases := []struct {
		name string
		id   string
		want bool
	}{
		{"well formed", "20261212-153045-1a2b3c4", true},
		{"uppercase hex in the sha", "20261212-153045-1A2B3C4", false},
		{"six character sha", "20261212-153045-1a2b3c", false},
		{"eight character sha", "20261212-153045-1a2b3c4d", false},
		{"no sha at all", "20261212-153045", false},
		{"no dash before the time", "20261212153045-1a2b3c4", false},
		{"no dash before the sha", "20261212-1530451a2b3c4", false},
		{"trailing newline", "20261212-153045-1a2b3c4\n", false},
		{"leading space", " 20261212-153045-1a2b3c4", false},
		{"extra part", "20261212-153045-1a2b3c4-extra", false},
		{"short date", "2026121-153045-1a2b3c4", false},
		{"non hex sha", "20261212-153045-1a2b3cz", false},
		{"empty", "", false},
		{"the build prefix is not part of the id", "build-20261212-153045-1a2b3c4", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Valid(c.id); got != c.want {
				t.Fatalf("Valid(%q) = %v, want %v", c.id, got, c.want)
			}
		})
	}
}

func TestTag(t *testing.T) {
	if got, want := Tag("20261212-153045-1a2b3c4"), "build-20261212-153045-1a2b3c4"; got != want {
		t.Fatalf("Tag = %q, want %q", got, want)
	}
}

// Ordering is textual. These rows are the ones a sort has to get right: a later
// second, a later minute, a later day across a year boundary, and the sha
// tie-break inside one second.
func TestCompare(t *testing.T) {
	cases := []struct {
		name string
		a, b string
		want int
	}{
		{"same id", "20261212-153045-1a2b3c4", "20261212-153045-1a2b3c4", 0},
		{"earlier second sorts first", "20261212-153045-ffffff0", "20261212-153046-0000000", -1},
		{"later second sorts last", "20261212-153046-0000000", "20261212-153045-ffffff0", 1},
		{"earlier minute sorts first", "20261212-095900-aaaaaaa", "20261212-100000-0000000", -1},
		{"earlier day sorts first", "20261211-235959-fffffff", "20261212-000000-0000000", -1},
		{"year boundary", "20261231-235959-fffffff", "20270101-000000-0000000", -1},
		{"same second falls back to the sha", "20261212-153045-1111111", "20261212-153045-2222222", -1},
		{"same second, reversed sha", "20261212-153045-2222222", "20261212-153045-1111111", 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Compare(c.a, c.b); got != c.want {
				t.Fatalf("Compare(%q, %q) = %d, want %d", c.a, c.b, got, c.want)
			}
		})
	}
}

// makeRepo builds a repository with one commit whose author and committer dates
// are deliberately different, and deliberately far from the wall clock. The
// committer date is the one the id must use.
func makeRepo(t *testing.T) (dir, sha string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir = t.TempDir()
	git(t, dir, nil, "init", "-q", dir)
	env := []string{
		"GIT_AUTHOR_NAME=Example Author",
		"GIT_AUTHOR_EMAIL=author@example.invalid",
		"GIT_AUTHOR_DATE=2020-01-01T00:00:00Z",
		"GIT_COMMITTER_NAME=Example Committer",
		"GIT_COMMITTER_EMAIL=committer@example.invalid",
		"GIT_COMMITTER_DATE=2026-12-12T17:30:45+02:00",
	}
	git(t, dir, env, "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "fixture")
	sha = strings.TrimSpace(git(t, dir, nil, "rev-parse", "HEAD"))
	return dir, sha
}

func git(t *testing.T, dir string, extraEnv []string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), extraEnv...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return string(out)
}

// The id comes from the committer date (17:30:45 at +02:00 is 15:30:45 UTC on
// 2026-12-12), not the author date (2020) and not the wall clock. Running the
// command twice must print the same bytes, because naming a commit is not a
// thing that changes between runs.
func TestRunNamesCommitFromCommitterDate(t *testing.T) {
	dir, sha := makeRepo(t)
	args := []string{"-repo", dir, "-commit", sha}

	var first, second, errb bytes.Buffer
	if code := run(args, &first, &errb); code != 0 {
		t.Fatalf("first run exit %d: %s", code, errb.String())
	}
	if code := run(args, &second, &errb); code != 0 {
		t.Fatalf("second run exit %d: %s", code, errb.String())
	}
	if first.String() != second.String() {
		t.Fatalf("two runs disagree:\n%s\nvs\n%s", first.String(), second.String())
	}

	want := "id=20261212-153045-" + sha[:7] + "\n" +
		"tag=build-20261212-153045-" + sha[:7] + "\n" +
		"sha=" + sha + "\n"
	if first.String() != want {
		t.Fatalf("output\n%s\nwant\n%s", first.String(), want)
	}
}

// A short sha argument resolves to the same full sha and the same id.
func TestRunAcceptsAbbreviatedSha(t *testing.T) {
	dir, sha := makeRepo(t)
	var out, errb bytes.Buffer
	if code := run([]string{"-repo", dir, "-commit", sha[:10]}, &out, &errb); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	if !strings.Contains(out.String(), "sha="+sha+"\n") {
		t.Fatalf("abbreviated input did not resolve to the full sha:\n%s", out.String())
	}
}

func TestRunWritesGithubOutputWhenAsked(t *testing.T) {
	dir, sha := makeRepo(t)
	outFile := filepath.Join(t.TempDir(), "github_output")
	t.Setenv("GITHUB_OUTPUT", outFile)

	var out, errb bytes.Buffer
	code := run([]string{"-repo", dir, "-commit", sha, "-github-output"}, &out, &errb)
	if code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	raw, err := os.ReadFile(outFile)
	if err != nil {
		t.Fatal(err)
	}
	want := "id=20261212-153045-" + sha[:7] + "\n" +
		"tag=build-20261212-153045-" + sha[:7] + "\n" +
		"sha=" + sha + "\n"
	if string(raw) != want {
		t.Fatalf("GITHUB_OUTPUT holds\n%s\nwant\n%s", raw, want)
	}
}

func TestRunRefusesGithubOutputWithoutTheVariable(t *testing.T) {
	dir, sha := makeRepo(t)
	t.Setenv("GITHUB_OUTPUT", "")
	var out, errb bytes.Buffer
	if code := run([]string{"-repo", dir, "-commit", sha, "-github-output"}, &out, &errb); code == 0 {
		t.Fatal("exit 0 with no GITHUB_OUTPUT file to write")
	}
}

func TestRunUsageErrors(t *testing.T) {
	dir, sha := makeRepo(t)
	cases := []struct {
		name string
		args []string
		want int
	}{
		{"no commit", []string{"-repo", dir}, 2},
		{"uppercase commit", []string{"-repo", dir, "-commit", strings.ToUpper(sha)}, 2},
		{"commit too short", []string{"-repo", dir, "-commit", "1a2b3c"}, 2},
		{"stray argument", []string{"-repo", dir, "-commit", sha, "extra"}, 2},
		{"option injection is not a sha", []string{"-repo", dir, "-commit", "--all"}, 2},
		{"not a repository", []string{"-repo", t.TempDir(), "-commit", sha}, 1},
		{"no such commit", []string{"-repo", dir, "-commit", "ffffffffffffffffffffffffffffffffffffffff"}, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			if got := run(c.args, &out, &errb); got != c.want {
				t.Fatalf("exit %d, want %d (stderr %q)", got, c.want, errb.String())
			}
			if out.Len() != 0 {
				t.Fatalf("a failed run printed an id: %q", out.String())
			}
		})
	}
}

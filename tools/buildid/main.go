// Command buildid names one build of antifailure from the commit it was cut
// from.
//
// WHY THIS EXISTS. A release used to carry a version that a person typed into
// a tag. Continuous publishing cuts a build from every commit that lands on
// main, so the name has to come from the commit itself, and it has to sort.
// The id is YYYYMMDD-HHMMSS-<sha7>: the committer date in UTC, then the first
// seven hex characters of the commit. Compared as text, the first fifteen
// characters come out in chronological order, which is the only ordering the
// promote step can rely on without asking GitHub anything.
//
// WHY THE COMMITTER DATE AND NOT THE AUTHOR DATE. The author date says when a
// change was first written. A cherry-pick or a rebase keeps it, so two commits
// could land in one order and sort in the other. The committer date is set
// when a commit is written into this history, which is the moment that decides
// where it sits on main.
//
// WHY NOT THE WALL CLOCK. Naming the same commit twice must give the same id.
// A re-run of a publish, or a second machine building the same commit, has to
// name the release the same way. Otherwise every retry makes a second release
// for one commit, and the idempotency the promote step depends on is gone.
//
// WHY SEVEN CHARACTERS, TAKEN FROM THE FULL SHA. Seven is what git prints by
// default and what people paste into issues. Asking git for a short sha can
// return more than seven characters when seven is ambiguous, and that would
// break the id format. This takes the first seven characters of the full sha
// instead. Wherever git's seven characters are unambiguous, they are the same.
//
// Output is three lines, id, tag and sha, on stdout. With -github-output the
// same three lines are appended to the file GitHub Actions names in
// GITHUB_OUTPUT, so later steps can read them.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const (
	tagPrefix   = "build-"
	stampLayout = "20060102-150405"
	shortLen    = 7
	fullLen     = 40
	sha256Len   = 64
)

var (
	idPattern  = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}-[0-9a-f]{7}$`)
	hexPattern = regexp.MustCompile(`^[0-9a-f]+$`)
)

// Format returns the build id for a commit made at t. The time is converted to
// UTC first, so the same moment written with any offset gives the same id.
// Only the first seven characters of sha are used, and sha must be lowercase
// hex with at least seven characters, because anything else cannot match the
// id pattern that Valid checks.
func Format(t time.Time, sha string) (string, error) {
	if len(sha) < shortLen {
		return "", fmt.Errorf("commit %q is shorter than %d characters", sha, shortLen)
	}
	if !hexPattern.MatchString(sha) {
		return "", fmt.Errorf("commit %q is not lowercase hex", sha)
	}
	return t.UTC().Format(stampLayout) + "-" + sha[:shortLen], nil
}

// Valid reports whether id has exactly the shape Format produces. The pattern
// is anchored and Go's `$` matches only at the true end of the text, so a
// trailing newline makes an id invalid rather than being quietly ignored.
func Valid(id string) bool {
	return idPattern.MatchString(id)
}

// Tag returns the release tag for a build id.
func Tag(id string) string {
	return tagPrefix + id
}

// Compare orders two build ids. It compares the whole string, so two builds
// made in the same second are put in a stable order by their sha. That order
// is arbitrary, but it is the same on every machine, which is what matters.
func Compare(a, b string) int {
	return strings.Compare(a, b)
}

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run is the whole command. Tests call it directly with a repository they
// built themselves.
func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("buildid", flag.ContinueOnError)
	fs.SetOutput(stderr)
	repo := fs.String("repo", ".", "the git checkout that holds the commit")
	commit := fs.String("commit", "", "the commit to name, as a lowercase hex sha")
	githubOutput := fs.Bool("github-output", false, "also append the values to the file named by GITHUB_OUTPUT")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 {
		_, _ = fmt.Fprintf(stderr, "buildid: unexpected arguments %q\n", fs.Args())
		return 2
	}
	if len(*commit) < shortLen || len(*commit) > fullLen || !hexPattern.MatchString(*commit) {
		_, _ = fmt.Fprintf(stderr, "buildid: -commit must be lowercase hex, between %d and %d characters\n",
			shortLen, fullLen)
		return 2
	}

	// Resolve the sha first, so the date is read from the same object the
	// output names, and so anything that is not a commit fails here.
	full, err := gitOut(*repo, "rev-parse", "--verify", "--quiet", *commit+"^{commit}")
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "buildid: %v\n", err)
		return 1
	}
	full = strings.TrimSpace(full)
	if !hexPattern.MatchString(full) || (len(full) != fullLen && len(full) != sha256Len) {
		_, _ = fmt.Fprintf(stderr, "buildid: git returned %q, which is not a full commit sha\n", full)
		return 1
	}

	// The committer date, in ISO 8601 with its own offset, which time.Parse
	// reads back exactly.
	date, err := gitOut(*repo, "show", "-s", "--format=%cI", full)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "buildid: %v\n", err)
		return 1
	}
	when, err := time.Parse(time.RFC3339, strings.TrimSpace(date))
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "buildid: reading the committer date %q: %v\n", date, err)
		return 1
	}

	id, err := Format(when, full)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "buildid: %v\n", err)
		return 1
	}
	lines := []string{"id=" + id, "tag=" + Tag(id), "sha=" + full}
	for _, line := range lines {
		_, _ = fmt.Fprintln(stdout, line)
	}

	if *githubOutput {
		path := os.Getenv("GITHUB_OUTPUT")
		if path == "" {
			_, _ = fmt.Fprintln(stderr, "buildid: -github-output needs GITHUB_OUTPUT to name a file")
			return 1
		}
		if err := appendLines(path, lines); err != nil {
			_, _ = fmt.Fprintf(stderr, "buildid: writing %s: %v\n", path, err)
			return 1
		}
	}
	return 0
}

// gitOut runs git against one checkout and returns its standard output. The
// command runs without a shell, so a sha can never be read as an option.
func gitOut(repo string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %v: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}

// appendLines adds the lines to the end of a GitHub Actions output file. It
// appends rather than replaces, because that is what the file is for: each step
// adds its own keys.
func appendLines(path string, lines []string) (err error) {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := f.Close(); err == nil {
			err = cerr
		}
	}()
	_, err = io.WriteString(f, strings.Join(lines, "\n")+"\n")
	return err
}

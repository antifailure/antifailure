// Command promote decides whether a build becomes the latest release of
// antifailure, moves the git tag that customers pin to, and clears out old
// builds.
//
// WHY THIS EXISTS. The installer and `af update` read one thing to learn the
// newest build: GitHub's "latest release". A build is created as a draft,
// assets are uploaded, it is published as a prerelease (which the latest
// pointer ignores), and only then promoted. A failure before promotion leaves
// the previous latest serving, so a broken build never reaches a customer by
// accident. Promotion is the one step that changes what everybody gets, and it
// is the step this command owns.
//
// WHY ANCESTRY AND NOT TIMESTAMPS. Two builds can finish in either order. A
// build cut from an older commit can finish after a newer one, and if it were
// promoted, customers would be moved backwards. So the question is never "is
// this newer", it is "is this commit ahead of the current latest's commit on
// the branch". GitHub's compare API answers that directly: ahead promotes,
// identical is already live, behind is a newer build already serving, and
// diverged cannot happen on a linear main, so it is refused rather than
// guessed at.
//
// WHY A COMPARE AND SET. Between reading the latest and writing the new one,
// another promotion can land. The command reads the latest again just before
// it writes, and if the latest changed, it decides again against the new one.
// GitHub offers no atomic compare and set on a release, so the workflow also
// serializes promotions with a concurrency group. This check is the second
// lock, and it is what makes a race lose safely rather than move customers
// backwards.
//
// WHY THE TEST CHANNEL NEVER WRITES. A test build is published to prove the
// pipeline works, and it must never move the pointer. In the test channel the
// command reports what it would do and stops before any write.
//
// Subcommands:
//
//	promote decide -sha <sha> -tag <build tag>
//	promote apply  -sha <sha> -tag <build tag> -channel test|live [-move-tag v1]
//	promote prune  -keep 50 [-days 7] [-dry-run]
//
// Every subcommand needs -repo owner/name, and takes its token from GH_TOKEN,
// or from GITHUB_TOKEN when GH_TOKEN is unset. -api overrides the API root and
// exists for the tests, which run against a fake server.
package main

import (
	"fmt"
	"io"
	"os"
	"strings"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run dispatches one subcommand. It returns the process exit code.
func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		usage(stderr)
		return 2
	}
	switch args[0] {
	case "decide":
		return decideCommand(args[1:], stdout, stderr)
	case "apply":
		return applyCommand(args[1:], stdout, stderr)
	case "prune":
		return pruneCommand(args[1:], stdout, stderr)
	case "help", "-h":
		usage(stdout)
		return 0
	default:
		_, _ = fmt.Fprintf(stderr, "promote: unknown command %q\n", args[0])
		usage(stderr)
		return 2
	}
}

func usage(w io.Writer) {
	_, _ = fmt.Fprintln(w, strings.TrimSpace(`
usage:
  promote decide -repo owner/name -sha <sha> -tag build-<id>
  promote apply  -repo owner/name -sha <sha> -tag build-<id> -channel test|live [-move-tag v1]
  promote prune  -repo owner/name -keep 50 [-days 7] [-dry-run]

every command reads GH_TOKEN, or GITHUB_TOKEN when GH_TOKEN is unset.`))
}

// token returns the first token set in the environment, or an error that says
// what to set. Refusing here is deliberate: an unauthenticated call to a
// private repository comes back as "not found", which reads as "no latest
// release" and would promote over a live build.
func token() (string, error) {
	if t := os.Getenv("GH_TOKEN"); t != "" {
		return t, nil
	}
	if t := os.Getenv("GITHUB_TOKEN"); t != "" {
		return t, nil
	}
	return "", fmt.Errorf("promote has no token. Set GH_TOKEN, or GITHUB_TOKEN, to a token that can " +
		"read and write releases and tags on the repository")
}

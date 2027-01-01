package cli

import (
	"context"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/ghevent"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
)

// pullRequestHead is the last commit of the pull request, when that is what this
// checkout holds, and empty otherwise.
//
// On a pull request GitHub checks out a merge it made for the run and puts that
// commit in GITHUB_SHA. It is on no branch, so a report that told somebody to
// check it out named a commit they do not have.
//
// The event alone is not enough. A pull_request_target job has the base branch
// checked out, and naming the pull request's commit there would describe code
// that did not run. So the commit is named only when the checkout is that commit,
// or a merge with it as a parent.
func pullRequestHead(e *Env) string {
	pr, err := ghevent.Read(e.Getenv)
	if err != nil || pr == nil {
		return ""
	}
	if holdsCommit(e, pr.HeadSHA) {
		return pr.HeadSHA
	}
	return ""
}

// holdsCommit reports whether this checkout is that commit, or a merge of it.
func holdsCommit(e *Env, sha string) bool {
	at, err := projectgit.Output(context.Background(), e.WorkDir, "rev-parse", "HEAD")
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(at)) == sha || slices.Contains(commitParents(e.WorkDir), sha)
}

// commitParents reads the parents out of the commit itself. git rev-list hides
// them on a checkout of depth 1, which is what the checkout action makes unless
// it is told otherwise.
func commitParents(dir string) []string {
	body, err := projectgit.Output(context.Background(), dir, "cat-file", "commit", "HEAD")
	if err != nil {
		return nil
	}
	var parents []string
	for _, line := range strings.Split(string(body), "\n") {
		if line == "" {
			break // The message starts here, and it can say anything.
		}
		if sha, ok := strings.CutPrefix(line, "parent "); ok {
			parents = append(parents, strings.TrimSpace(sha))
		}
	}
	return parents
}

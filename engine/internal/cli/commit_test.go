package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/ghevent"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// What GitHub says about a pull request on this repository, trimmed to the fields
// around the commits, with the contributor and the branch renamed. The head commit is
// replaced by one the test makes.
const pullRequestEventFile = "testdata/pull_request_event.json"

// pullRequestCheckout is a clone as a runner has it: base and head are the two
// branches, and HEAD is GitHub's merge of them, at depth 1.
func pullRequestCheckout(t *testing.T) (dir, base, head, merge string) {
	t.Helper()
	origin := filepath.Join(t.TempDir(), "origin")
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	require.NoError(t, os.MkdirAll(origin, 0o755))
	git(origin, "init", "-q", "-b", "main")
	git(origin, "commit", "-q", "--allow-empty", "-m", "first")
	git(origin, "switch", "-q", "-c", "topic")
	git(origin, "commit", "-q", "--allow-empty", "-m", "the change")
	head = git(origin, "rev-parse", "HEAD")
	git(origin, "switch", "-q", "main")
	git(origin, "commit", "-q", "--allow-empty", "-m", "somebody else's change")
	base = git(origin, "rev-parse", "HEAD")
	git(origin, "switch", "-q", "--detach")
	git(origin, "merge", "-q", "--no-ff", "-m", "Merge\n\nparent "+strings.Repeat("0", 40), "topic")
	merge = git(origin, "rev-parse", "HEAD")
	git(origin, "update-ref", "refs/pull/935/merge", merge)

	dir = t.TempDir()
	git(dir, "init", "-q")
	git(dir, "fetch", "-q", "--depth", "1", "file://"+filepath.ToSlash(origin), "refs/pull/935/merge", "main", "topic")
	git(dir, "checkout", "-q", merge)
	require.Equal(t, merge, git(dir, "rev-list", "--parents", "-n", "1", "HEAD"), "a clone of depth 1 hides the parents, or this is not one")
	return dir, base, head, merge
}

func pullRequestEnv(t *testing.T, dir, event, head, sha string) *Env {
	t.Helper()
	body, err := os.ReadFile(pullRequestEventFile)
	require.NoError(t, err)
	real, err := ghevent.Parse(body)
	require.NoError(t, err)
	require.Len(t, real.HeadSHA, 40)
	path := filepath.Join(t.TempDir(), "event.json")
	require.NoError(t, os.WriteFile(path, []byte(strings.ReplaceAll(string(body), real.HeadSHA, head)), 0o600))
	vars := map[string]string{"GITHUB_EVENT_NAME": event, "GITHUB_EVENT_PATH": path, "GITHUB_SHA": sha}
	return &Env{WorkDir: dir, Getenv: func(k string) string { return vars[k] }}
}

func checkout(t *testing.T, dir, sha string) {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "checkout", "-q", sha).CombinedOutput()
	require.NoError(t, err, string(out))
}

// The report told people to check out the merge GitHub makes for one run, which is
// on no branch.
func TestTheReportNamesACommitPeopleHave(t *testing.T) {
	t.Parallel()
	dir, base, head, merge := pullRequestCheckout(t)

	e := pullRequestEnv(t, dir, "pull_request", head, merge)
	require.Equal(t, head, commitSHA(e))
	body := report.Run{Commit: commitSHA(e), Findings: []report.Finding{{Rule: "masking", Level: report.LevelFail, Title: "t"}}}.Markdown()
	require.Contains(t, body, "check out `"+head[:7]+"` and run `af ci`")
	require.NotContains(t, body, merge[:7])

	// The workflow may ask for the pull request's own commit instead.
	checkout(t, dir, head)
	require.Equal(t, head, commitSHA(e))

	// A pull_request_target job runs the base branch, so its report must not name
	// the change as the thing that ran.
	checkout(t, dir, base)
	require.Equal(t, base, commitSHA(pullRequestEnv(t, dir, "pull_request_target", head, base)))
}

func TestOffAPullRequestTheCommitIsTheOneItAlwaysWas(t *testing.T) {
	t.Parallel()
	dir, _, head, merge := pullRequestCheckout(t)
	require.Equal(t, "pushed", commitSHA(pullRequestEnv(t, dir, "push", head, "pushed")))
	require.Equal(t, merge, commitSHA(&Env{WorkDir: dir, Getenv: func(string) string { return "" }}))

	unreadable := map[string]string{"GITHUB_EVENT_NAME": "pull_request", "GITHUB_EVENT_PATH": filepath.Join(dir, "absent"), "GITHUB_SHA": merge}
	require.Equal(t, merge, commitSHA(&Env{WorkDir: dir, Getenv: func(k string) string { return unreadable[k] }}))
}

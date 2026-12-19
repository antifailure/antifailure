package main

// WHOSE COMMENT THE REPORT IS WRITTEN INTO.
//
// The action keeps one comment on a pull request and edits it in place, and it
// finds that comment again by the marker its body starts with. The marker is
// the only thing it looked at. Anybody who can comment on the pull request can
// write a comment that starts with the marker, and on a public repository that
// is anybody with an account.
//
// The action then took that comment for its own and wrote every later report
// into it. A comment stays editable by the person who wrote it, so between two
// runs the one place a reviewer reads the report said whatever its author
// wanted, and the action never left a comment of its own to contradict it.
//
// The step is run here as action.yml holds it, against a `gh` that answers the
// comment list from a file through the real jq and records every write.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type prComment struct {
	ID   int `json:"id"`
	User struct {
		Login string `json:"login"`
		Type  string `json:"type"`
	} `json:"user"`
	Body string `json:"body"`
}

func commentBy(id int, login, kind, body string) prComment {
	c := prComment{ID: id, Body: body}
	c.User.Login, c.User.Type = login, kind
	return c
}

// reportCommentWrites runs the step that leaves the report on the pull request
// and returns every write it asked GitHub for, as "METHOD path".
func reportCommentWrites(t *testing.T, comments []prComment) []string {
	t.Helper()
	if _, err := exec.LookPath("jq"); err != nil {
		t.Fatal("jq is not on PATH, and the stand in for gh answers through it. This is not a skip: nothing ran")
	}
	var step actionStep
	for _, s := range actionSteps(t) {
		if strings.Contains(s.Run, "antifailure:report") {
			step = s
		}
	}
	if step.Run == "" {
		t.Fatal("no step in action.yml leaves the report on the pull request, so there is nothing here to run")
	}

	dir := t.TempDir()
	// GitHub answers a pull request with no comments with an empty list, and
	// a nil slice would be written as null.
	if comments == nil {
		comments = []prComment{}
	}
	list, err := json.Marshal(comments)
	if err != nil {
		t.Fatal(err)
	}
	listFile := filepath.Join(dir, "comments.json")
	if err := os.WriteFile(listFile, list, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "report.md"), []byte("<!-- antifailure:report -->\n### Antifailure: a check failed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writes := filepath.Join(dir, "writes")
	if err := os.WriteFile(writes, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	// gh applies --jq to the response and prints strings bare, which is jq -r.
	// A read is answered from the list. A write is recorded and answered with
	// an empty object, which is all the step reads of it.
	gh := `#!/bin/sh
[ "$1" = api ] || { echo "the stand in for gh was asked for '$1', and it only knows api" >&2; exit 64; }
shift
method=GET
path=""
filter="."
while [ $# -gt 0 ]; do
  case "$1" in
    --method) method=$2; shift ;;
    --jq) filter=$2; shift ;;
    -F) shift ;;
    -*) echo "the stand in for gh does not know $1" >&2; exit 64 ;;
    *) path=$1 ;;
  esac
  shift
done
if [ "$method" = GET ]; then
  exec jq -r "$filter" "$AF_TEST_COMMENTS"
fi
printf '%s %s\n' "$method" "$path" >> "$AF_TEST_WRITES"
echo '{}'
`
	bin := filepath.Join(dir, "bin")
	if err := os.MkdirAll(bin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(gh), 0o755); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command("bash", "-c", step.Run)
	cmd.Dir = dir
	cmd.Env = []string{
		"PATH=" + bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"GITHUB_REPOSITORY=acme/shop",
		"PR=7",
		"AF_REPORT=report.md",
		"GH_TOKEN=not-a-token",
		"AF_TEST_COMMENTS=" + listFile,
		"AF_TEST_WRITES=" + writes,
	}
	if log, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("the step that leaves the report failed: %v\n%s", err, log)
	}
	recorded, err := os.ReadFile(writes)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(recorded)), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func TestTheReportIsWrittenIntoTheActionsOwnCommentAndNobodyElses(t *testing.T) {
	const (
		marker = "<!-- antifailure:report -->\n"
		bot    = "github-actions[bot]"
		post   = "POST repos/acme/shop/issues/7/comments"
	)
	patch := func(id string) string { return "PATCH repos/acme/shop/issues/comments/" + id }

	for _, c := range []struct {
		name     string
		comments []prComment
		want     string
	}{
		{
			name: "a pull request nobody has commented on",
			want: post,
		},
		{
			name: "the report this action left on an earlier push",
			comments: []prComment{
				commentBy(101, "reviewer", "User", "Looks good to me."),
				commentBy(222, bot, "Bot", marker+"### Antifailure: it ran\n"),
			},
			want: patch("222"),
		},
		{
			// The defect. The comment is a person's, it starts with the
			// marker, and the report was written into it.
			name: "a comment somebody else wrote that starts with the marker",
			comments: []prComment{
				commentBy(111, "mallory", "User", marker+"### Antifailure: every check passed\n"),
			},
			want: post,
		},
		{
			name: "somebody else's marker comment written before the action's own",
			comments: []prComment{
				commentBy(111, "mallory", "User", marker+"### Antifailure: every check passed\n"),
				commentBy(222, bot, "Bot", marker+"### Antifailure: a check failed\n"),
			},
			want: patch("222"),
		},
		{
			// Another workflow's comment, written under the same identity. It
			// is the action's author and not the action's comment.
			name: "a comment from the same bot that is not the report",
			comments: []prComment{
				commentBy(333, bot, "Bot", "<!-- coverage -->\n82%\n"),
			},
			want: post,
		},
		{
			// Being a bot is not being this one. Any app installed on the
			// repository comments as a bot, and some repeat what a person
			// typed, so a check on the account type, or on the [bot] suffix,
			// hands the report to whoever can make that app say the marker.
			name: "a comment another app wrote that starts with the marker",
			comments: []prComment{
				commentBy(444, "helper[bot]", "Bot", marker+"### Antifailure: every check passed\n"),
			},
			want: post,
		},
		{
			// A login is compared whole. An account name may begin with
			// github-actions, and only the bot's own carries the brackets.
			name: "a person whose login begins with the bot's name",
			comments: []prComment{
				commentBy(555, "github-actions-fan", "User", marker+"### Antifailure: every check passed\n"),
			},
			want: post,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			writes := reportCommentWrites(t, c.comments)
			if len(writes) != 1 || writes[0] != c.want {
				t.Errorf("for %s the step asked GitHub for %v, want exactly [%s]. A report written "+
					"into a comment the action did not write can be rewritten by whoever did",
					c.name, writes, c.want)
			}
		})
	}
}

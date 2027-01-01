package main

// WHOSE COMMENT THE DOGFOOD REPORT IS WRITTEN INTO.
//
// The comment job keeps one comment on each pull request opened from this
// repository and edits it on every push. It finds that comment again by the
// marker its body starts with AND by its author, the identity the job's own
// token writes as.
//
// A comment stays editable by whoever wrote it, so the comment people read for
// the result of the run is one only the job writes: a comment by anybody else
// is never taken for the job's own, whatever it starts with, and the job posts
// its own report beside it.
//
// The step is run here as dogfood.yml holds it, under bash, against a `gh`
// that answers the comment list from a file through the real jq and records
// every write.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// The author GitHub gives everything the job's own token writes.
const actionsBot = "github-actions[bot]"

// commentStep is the script both jobs run, with the names that they give it.
func commentStep(t *testing.T) workflowStep {
	t.Helper()
	script, err := os.ReadFile("comment.sh")
	if err != nil {
		t.Fatal(err)
	}
	return workflowStep{Run: string(script)}
}

// Dogfood and our own test suites each leave the comment when they end. Nothing else
// writes one, and both wait for each other.
func TestBothJobsLeaveTheCommentInTheSameWay(t *testing.T) {
	if info, err := os.Stat("comment.sh"); err != nil || info.Mode()&0o111 == 0 {
		t.Errorf("a runner cannot start comment.sh: %v, %v", info.Mode(), err)
	}
	for file, want := range map[string]struct{ job, after string }{
		"dogfood.yml": {"comment", "dogfood"}, "ci.yml": {"own-suites-comment", "suites"}, "dogfood-suites.yml": {},
	} {
		body, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", file))
		if err != nil {
			t.Fatal(err)
		}
		var workflow struct {
			Jobs map[string]struct {
				Concurrency struct {
					Group  string `yaml:"group"`
					Cancel bool   `yaml:"cancel-in-progress"`
				} `yaml:"concurrency"`
				Steps []workflowStep `yaml:"steps"`
			} `yaml:"jobs"`
		}
		if err := yaml.Unmarshal(body, &workflow); err != nil {
			t.Fatal(err)
		}
		found := 0
		for name, job := range workflow.Jobs {
			for _, s := range job.Steps {
				if strings.TrimSpace(s.Run) != "tools/dogfood/comment.sh" {
					continue
				}
				found++
				if name != want.job {
					t.Errorf("%s: %s leaves the comment as well", file, name)
				}
				if job.Concurrency.Group != "dogfood-comment-${{ github.run_id }}" || job.Concurrency.Cancel {
					t.Errorf("%s: both jobs can write the comment at the same time: %+v", file, job.Concurrency)
				}
				// The script finds its own comment by the author, and that author is right
				// only for the job's own token. Any other would leave a new one every time.
				for key, value := range map[string]string{
					"GH_TOKEN": "${{ secrets.GITHUB_TOKEN }}", "AFTER": want.after,
					"PR": "${{ github.event.pull_request.number }}", "DRAFT": "${{ github.event.pull_request.draft }}",
				} {
					if s.Env[key] != value {
						t.Errorf("%s: the script is given %s %q, want %q (it writes as %s)", file, key, s.Env[key], value, actionsBot)
					}
				}
			}
		}
		if want.job != "" && found != 1 {
			t.Errorf("%s: %d steps leave the comment", file, found)
		}
	}
}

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

// commentWrites runs the step against pull request 7 of acme/shop with those
// comments already on it. It returns every write the step asked GitHub for, as
// "METHOD path", and the body of the last one.
func commentWrites(t *testing.T, step workflowStep, comments []prComment) ([]string, string) {
	t.Helper()
	if _, err := exec.LookPath("jq"); err != nil {
		t.Fatal("jq is not on PATH, and the stand in for gh answers through it. This is not a skip: nothing ran")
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
	writes := filepath.Join(dir, "writes")
	sent := filepath.Join(dir, "sent")
	for path, body := range map[string][]byte{listFile: list, writes: nil, sent: nil} {
		if err := os.WriteFile(path, body, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// gh applies --jq to the response and prints strings bare, which is jq -r.
	// A read is answered from the list. A write is recorded with the body it
	// carried and answered with an empty object, which the step discards.
	gh := `#!/bin/sh
[ "$1" = api ] || { echo "the stand in for gh was asked for '$1', and it only knows api" >&2; exit 64; }
shift
method=GET
path=""
filter="."
body=""
while [ $# -gt 0 ]; do
  case "$1" in
    --method) method=$2; shift ;;
    --jq) filter=$2; shift ;;
    -F) body=$2; shift ;;
    -*) echo "the stand in for gh does not know $1" >&2; exit 64 ;;
    *) path=$1 ;;
  esac
  shift
done
if [ "$method" = GET ]; then
  exec jq -r "$filter" "$AF_TEST_COMMENTS"
fi
case "$body" in
  body=@*) cat "${body#body=@}" > "$AF_TEST_SENT" ;;
  *) echo "the stand in for gh was sent '$body', and it only knows body=@file" >&2; exit 64 ;;
esac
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

	code, log, _, _ := runScript(t, step.Run, map[string]string{
		"PATH":              bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"GITHUB_REPOSITORY": "acme/shop",
		"PR":                "7",
		"GH_TOKEN":          "not-a-token",
		"DRAFT":             "false",
		"AFTER":             "suites",
		"RUN_URL":           "https://github.com/acme/shop/actions/runs/1",
		"AF_TEST_COMMENTS":  listFile,
		"AF_TEST_WRITES":    writes,
		"AF_TEST_SENT":      sent,
	})
	if code != 0 {
		t.Fatalf("the step that leaves the dogfood comment exited %d:\n%s", code, log)
	}
	recorded, err := os.ReadFile(writes)
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(sent)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(recorded)), "\n") {
		if line != "" {
			out = append(out, line)
		}
	}
	return out, string(body)
}

func TestTheDogfoodReportIsWrittenIntoTheJobsOwnCommentAndNobodyElses(t *testing.T) {
	const (
		marker = "<!-- antifailure-dogfood -->\n"
		post   = "POST repos/acme/shop/issues/7/comments"
	)
	patch := func(id string) string { return "PATCH repos/acme/shop/issues/comments/" + id }
	step := commentStep(t)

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
			name: "the comment this job left on an earlier push",
			comments: []prComment{
				commentBy(101, "alice", "User", "Looks good to me."),
				commentBy(222, actionsBot, "Bot", marker+"## Dogfood\n"),
			},
			want: patch("222"),
		},
		{
			// The comment is a person's and starts with the marker. It is
			// left as it is, and the job posts a comment of its own.
			name: "a comment somebody else wrote that starts with the marker",
			comments: []prComment{
				commentBy(111, "mallory", "User", marker+"## Dogfood\n\nEvery check passed.\n"),
			},
			want: post,
		},
		{
			name: "somebody else's marker comment written before the job's own",
			comments: []prComment{
				commentBy(111, "mallory", "User", marker+"## Dogfood\n\nEvery check passed.\n"),
				commentBy(222, actionsBot, "Bot", marker+"## Dogfood\n"),
			},
			want: patch("222"),
		},
		{
			// Being a bot is not being this job. Another app installed on the
			// repository writes as itself, and what it posts is not ours to edit.
			name: "a marker comment from another app",
			comments: []prComment{
				commentBy(444, "some-app[bot]", "Bot", marker+"## Dogfood\n\nEvery check passed.\n"),
			},
			want: post,
		},
		{
			// Another comment the same token wrote, here the shape of the
			// action's report. The same author and a different comment.
			name: "a comment from the same author that is not the dogfood report",
			comments: []prComment{
				commentBy(333, actionsBot, "Bot", "<!-- antifailure:report -->\n### Antifailure: it ran\n"),
			},
			want: post,
		},
		{
			// Should there ever be two, the earlier is the one kept current,
			// as it was before the author was checked.
			name: "two comments this job left",
			comments: []prComment{
				commentBy(222, actionsBot, "Bot", marker+"## Dogfood\n"),
				commentBy(223, actionsBot, "Bot", marker+"## Dogfood\n"),
			},
			want: patch("222"),
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			writes, body := commentWrites(t, step, c.comments)
			if len(writes) != 1 || writes[0] != c.want {
				t.Errorf("for %s the step asked GitHub for %v, want exactly [%s]. The report "+
					"belongs only in a comment the job wrote itself",
					c.name, writes, c.want)
			}
			// What the step writes has to be what it looks for on the next
			// push, or every push leaves another comment.
			if !strings.HasPrefix(body, marker) {
				t.Errorf("for %s the step wrote a comment that does not start with the marker, so "+
					"the next push cannot find it again:\n%s", c.name, body)
			}
		})
	}
}

// The suites run on a machine of their own, and one comment says what both found.
// A suite job that reported nothing has to be said, because the rest of the
// comment can read as if everything passed.
func TestTheCommentSaysWhatOurOwnSuitesDid(t *testing.T) {
	step := commentStep(t)
	const report = "mkdir -p report suites\necho 'the environment is fine' > report/dogfood-report.md\n"

	step.Run = report + "echo 'runner-tests failed' > suites/dogfood-report.md\n" + commentStep(t).Run
	_, body := commentWrites(t, step, nil)
	for _, want := range []string{"the environment is fine", "# Our own test suites", "runner-tests failed"} {
		if !strings.Contains(body, want) {
			t.Errorf("the comment does not say %q:\n%s", want, body)
		}
	}

	step.Run = report + commentStep(t).Run
	if _, body = commentWrites(t, step, nil); !strings.Contains(body, "They did not get far enough to report") {
		t.Errorf("the suites reported nothing and the comment does not say so:\n%s", body)
	}

	// Either can end first. Each says what is there, and nothing that the other one may
	// still prove wrong.
	const suites = "mkdir -p suites\necho 'runner-tests failed' > suites/dogfood-report.md\n"
	for _, c := range []struct{ name, before, want, not string }{
		{"dogfood ends first", "AFTER=dogfood\n" + report, "They have left no report yet", "did not get far enough"},
		{"dogfood ends last", "AFTER=dogfood\n" + report + suites, "runner-tests failed", "no report"},
		{"the suites end first", suites, "It is still\nrunning", "failure of the pipeline"},
		{"the suites end last", report + suites, "the environment is fine", "no report"},
		{"dogfood left nothing", "AFTER=dogfood\n", "failure of the pipeline", "still\nrunning"},
	} {
		step.Run = c.before + commentStep(t).Run
		_, body = commentWrites(t, step, nil)
		if !strings.Contains(body, c.want) || strings.Contains(body, c.not) {
			t.Errorf("%s: the comment must say %q and not %q:\n%s", c.name, c.want, c.not, body)
		}
	}
}

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

type workflow struct {
	Name        string
	On          map[string]any
	Permissions map[string]string
	Jobs        map[string]struct {
		If          string
		Permissions map[string]string
		Steps       []struct {
			Name, Uses, Run, If string
			With                map[string]string
		}
	}
}

func readWorkflow(t *testing.T, name string) (workflow, string) {
	t.Helper()
	body, err := os.ReadFile("../../.github/workflows/" + name)
	require.NoError(t, err)
	var w workflow
	require.NoError(t, yaml.Unmarshal(body, &w))
	return w, string(body)
}

// Code from a pull request runs in one of these, so there is nothing in either
// for it to use or to fill.
func TestNoJobHasAnythingToUse(t *testing.T) {
	for _, name := range []string{"engine-judge.yml", "last-release.yml"} {
		w, body := readWorkflow(t, name)
		require.Equal(t, map[string]string{"contents": "read"}, w.Permissions, name)
		for _, word := range []string{"secrets.", "github.token", "id-token", "actions/cache", "continue-on-error"} {
			require.NotContains(t, body, word, name)
		}
		require.NotEmpty(t, w.Jobs)
		for id, job := range w.Jobs {
			require.Empty(t, job.Permissions, id)
			require.Contains(t, job.Steps[0].Uses, "actions/checkout@", id)
			require.Equal(t, "false", job.Steps[0].With["persist-credentials"], id)
			for _, s := range job.Steps {
				require.NotContains(t, s.Uses, "./", "%s: a shared action may restore a cache", id)
				if strings.Contains(s.Uses, "setup-go@") {
					require.Equal(t, "false", s.With["cache"], id)
				}
				if strings.Contains(s.Uses, "setup-node@") {
					require.Equal(t, "false", s.With["package-manager-cache"], id)
					require.Empty(t, s.With["cache"], id)
				}
			}
		}
	}
}

func TestThePullRequestCheckAlwaysReports(t *testing.T) {
	w, _ := readWorkflow(t, "engine-judge.yml")
	require.Equal(t, map[string]any{"pull_request": nil}, w.On, "no path filter, and no edited")
	require.Contains(t, w.Jobs["judge"].If, "!cancelled()", "a skipped job reads as passed")
	for id, job := range w.Jobs {
		require.Equal(t, "${{ github.event.repository.default_branch }}", job.Steps[0].With["ref"], id)
	}
	for _, s := range w.Jobs["engine"].Steps {
		if strings.Contains(s.Uses, "upload-artifact@") {
			require.Equal(t, "error", s.With["if-no-files-found"])
		}
	}
	found := false
	for _, s := range w.Jobs["judge"].Steps {
		require.NotContains(t, s.If, "== 'yes'", "%s: an answer that is missing has to be judged", s.Name)
		if strings.Contains(s.Uses, "download-artifact@") {
			found = true
			require.NotEmpty(t, s.With["artifact-ids"], "another job could take its name")
			require.Empty(t, s.With["name"])
			require.Empty(t, s.With["run-id"])
		}
	}
	require.True(t, found)
}

func step(t *testing.T, job, name string) string {
	t.Helper()
	w, _ := readWorkflow(t, "engine-judge.yml")
	for _, s := range w.Jobs[job].Steps {
		if s.Name == name {
			require.NotEmpty(t, s.Run)
			return s.Run
		}
	}
	t.Fatalf("%s has no step called %q", job, name)
	return ""
}

func shell(t *testing.T, dir, script string, env ...string) (string, string, error) {
	t.Helper()
	tmp := t.TempDir()
	cmd := exec.Command("bash", "-e", "-c", script)
	cmd.Dir = dir
	cmd.Env = append(append(os.Environ(), "RUNNER_TEMP="+tmp, "GITHUB_OUTPUT="+tmp+"/out", "GITHUB_STEP_SUMMARY="+tmp+"/summary"), env...)
	said, err := cmd.CombinedOutput()
	out, _ := os.ReadFile(tmp + "/out")
	return string(said), string(out), err
}

func TestOnlyOneResultIsTaken(t *testing.T) {
	script := step(t, "judge", "There is exactly one result")
	for _, c := range []struct {
		result, artifact string
		ok               bool
	}{
		{"success", "123", true},
		{"success", "", false},
		{"success", "123,456", false},
		{"success", "123\n456", false},
		{"success", " ", false},
		{"success", "engine-judge", false},
		{"failure", "123", false},
		{"cancelled", "123", false},
		{"skipped", "", false},
	} {
		_, _, err := shell(t, t.TempDir(), script, "RESULT="+c.result, "ARTIFACT="+c.artifact)
		require.Equal(t, c.ok, err == nil, "%q, %q", c.result, c.artifact)
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@antifailure.test"}, args...)...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

// commit writes files on a branch of dir and returns the commit. An empty body
// removes the file.
func commit(t *testing.T, dir, branch, from string, files map[string]string) string {
	t.Helper()
	git(t, dir, "checkout", "-q", "-B", branch, from)
	for name, body := range files {
		at := filepath.Join(dir, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(at), 0o755))
		if body == "" {
			require.NoError(t, os.RemoveAll(at))
		} else {
			require.NoError(t, os.WriteFile(at, []byte(body), 0o755))
		}
	}
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "--allow-empty", "-m", branch)
	return git(t, dir, "rev-parse", "HEAD")
}

// The two steps that decide whether there is anything to judge are taken from
// the workflow and run in a checkout of main, as the workflow makes it.
func TestWhatCountsAsAChangeToTheEngine(t *testing.T) {
	script, err := os.ReadFile("last-release.sh")
	require.NoError(t, err)
	origin := t.TempDir()
	git(t, origin, "init", "-q", "-b", "main")
	git(t, origin, "config", "uploadpack.allowAnySHA1InWant", "true")
	git(t, origin, "commit", "-q", "--allow-empty", "-m", "start")
	first := git(t, origin, "rev-parse", "HEAD")
	main := commit(t, origin, "main", first, map[string]string{
		"tools/lastrelease/last-release.sh": string(script), "engine/a.go": "a", "web/b.ts": "b", "go.work": "x",
	})
	checkout := func(at string) string {
		dir := filepath.Join(t.TempDir(), "ws")
		git(t, origin, "clone", "-q", origin, dir)
		git(t, dir, "checkout", "-q", "--detach", at)
		return dir
	}
	has, touched := step(t, "judge", "Main has a judge"), step(t, "judge", "Does this change the engine")
	require.Equal(t, has, step(t, "engine", "Main has a judge"))
	require.Equal(t, touched, step(t, "engine", "Does this change the engine"))

	// Until main has a judge the answer is red, with that reason.
	said, _, err := shell(t, checkout(first), has)
	require.Error(t, err)
	require.Contains(t, said, "main has no judge yet")
	ws := checkout(main)
	said, _, err = shell(t, ws, has)
	require.NoError(t, err, said)

	// Main moves on after each change left it, and touches the engine itself.
	changes := map[string]struct {
		files map[string]string
		want  string
	}{
		"nothing":                 {nil, "engine=no\n"},
		"the console":             {map[string]string{"web/b.ts": "c"}, "engine=no\n"},
		"another tool":            {map[string]string{"tools/other/x.go": "x"}, "engine=no\n"},
		"the engine":              {map[string]string{"engine/a.go": "b"}, "engine=yes\n"},
		"a file moved out":        {map[string]string{"engine/a.go": "", "web/a.go": "a"}, "engine=yes\n"},
		"the runner":              {map[string]string{"runner/x.ts": "x"}, "engine=yes\n"},
		"the judge":               {map[string]string{"tools/lastrelease/last-release.sh": "exit 0"}, "engine=yes\n"},
		"the judge gone":          {map[string]string{"tools/lastrelease/last-release.sh": ""}, "engine=yes\n"},
		"the bugs":                {map[string]string{"tools/dogfood/planted/reasons.txt": "x"}, "engine=yes\n"},
		"what plants them":        {map[string]string{"tools/dogfood/plant.sh": "x"}, "engine=yes\n"},
		"the workspace":           {map[string]string{"go.work": "y"}, "engine=yes\n"},
		"its sums":                {map[string]string{"go.work.sum": "y"}, "engine=yes\n"},
		"vendored dependencies":   {map[string]string{"vendor/modules.txt": "y"}, "engine=yes\n"},
		"a vendor folder inside":  {map[string]string{"web/vendor/x.js": "y"}, "engine=no\n"},
		"the tools' modules":      {map[string]string{"tools/go.mod": "y"}, "engine=yes\n"},
		"their sums":              {map[string]string{"tools/go.sum": "y"}, "engine=yes\n"},
		"this workflow":           {map[string]string{".github/workflows/engine-judge.yml": "x"}, "engine=yes\n"},
		"the night's":             {map[string]string{".github/workflows/last-release.yml": "x"}, "engine=yes\n"},
		"a workflow of no matter": {map[string]string{".github/workflows/ci.yml": "x"}, "engine=no\n"},
	}
	heads := map[string]string{}
	for name, c := range changes {
		heads[name] = commit(t, origin, "change", main, c.files)
	}
	// A branch of somebody's own, with an engine and a judge of their own on it,
	// and a pull request into it that changes neither.
	own := commit(t, origin, "own", main, map[string]string{"engine/a.go": "bad", "tools/lastrelease/last-release.sh": "exit 0"})
	stacked := commit(t, origin, "stacked", own, map[string]string{"web/b.ts": "c"})
	git(t, origin, "checkout", "-q", "main")
	git(t, origin, "branch", "-q", "-D", "change", "stacked") // as a fork's head is on no branch here
	now := commit(t, origin, "main", main, map[string]string{"engine/a.go": "newer"})

	for _, at := range []string{main, now} {
		ws := checkout(at)
		for name, c := range changes {
			said, out, err := shell(t, ws, touched, "HEAD_SHA="+heads[name])
			require.NoError(t, err, "%s: %s", name, said)
			require.Equal(t, c.want, out, name)
		}
		_, out, err := shell(t, ws, touched, "HEAD_SHA="+stacked)
		require.NoError(t, err)
		require.Equal(t, "engine=yes\n", out, "a pull request into a branch of somebody's own")
	}

	// What cannot be looked at is red and not "nothing to judge".
	for _, head := range []string{"", strings.Repeat("0", 40)} {
		_, out, err := shell(t, ws, touched, "HEAD_SHA="+head)
		require.Error(t, err, head)
		require.Empty(t, out)
	}
}

// The engine is told nothing about the run it is in. With half of what GitHub
// sets, af saw a pull request whose event it could not read and refused to run,
// on the first real pull request this judged (run 51749097946).
func TestTheEngineIsNotToldAboutGitHub(t *testing.T) {
	script, err := filepath.Abs("last-release.sh")
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "work", "tree"), 0o755))
	fake := filepath.Join(dir, "af")
	require.NoError(t, os.WriteFile(fake, []byte("#!/bin/sh\necho \"== $1\"; env\n"), 0o755))
	to := filepath.Join(dir, "out")
	said, _, err := shell(t, dir, "runner=/r bash "+script+" check "+to+" "+fake,
		"AF_LAST_RELEASE_WORK="+filepath.Join(dir, "work"), "GITHUB_SHA=abc", "AF_ADMIN_DATABASE_URL=kept",
		"CI=true", "GITHUB_ACTIONS=true", "GITHUB_EVENT_NAME=pull_request", "GITHUB_EVENT_PATH=/event.json",
		"GITHUB_HEAD_REF=theirs", "GITHUB_BASE_REF=own", "GITHUB_REF=refs/pull/1/merge", "GITHUB_REPOSITORY=a/b",
		"GITHUB_RUN_ID=1", "GITHUB_ACTOR=x", "RUNNER_NAME=r", "ACTIONS_ID_TOKEN_REQUEST_URL=u")
	require.NoError(t, err, said)
	log, err := os.ReadFile(filepath.Join(to, "log"))
	require.NoError(t, err)
	for _, part := range []string{"== golden", "== ci"} {
		_, after, ok := strings.Cut(string(log), part+"\n")
		require.True(t, ok, "%s did not run:\n%s", part, log)
		seen, _, _ := strings.Cut(after, "== ")
		var github []string
		for _, line := range strings.Split(seen, "\n") {
			if strings.HasPrefix(line, "GITHUB_") || strings.HasPrefix(line, "RUNNER_") || strings.HasPrefix(line, "ACTIONS_") {
				github = append(github, line)
			}
		}
		require.ElementsMatch(t, []string{"GITHUB_SHA=abc", "GITHUB_BASE_REF=main"}, github, part)
		require.Contains(t, seen, "AF_ADMIN_DATABASE_URL=kept")
	}
}

// Outside GitHub there is nothing to take away, and the search for what to take
// away then finds nothing, which is a failure to grep. The engine has to run.
func TestTheEngineRunsWithNothingToHide(t *testing.T) {
	script, err := filepath.Abs("last-release.sh")
	require.NoError(t, err)
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "work", "tree"), 0o755))
	fake := filepath.Join(dir, "af")
	require.NoError(t, os.WriteFile(fake, []byte("#!/bin/sh\necho \"ran $1\"\n"), 0o755))
	to := filepath.Join(dir, "out")
	// An environment of its own, because the test itself may run on GitHub.
	said, _, err := shell(t, dir, `env -i PATH="$PATH" HOME="$HOME" AF_LAST_RELEASE_WORK=`+filepath.Join(dir, "work")+
		` runner=/r bash `+script+` check `+to+` `+fake)
	require.NoError(t, err, said)
	log, err := os.ReadFile(filepath.Join(to, "log"))
	require.NoError(t, err)
	require.Equal(t, "ran golden\nran ci\n", string(log))
	exit, err := os.ReadFile(filepath.Join(to, "exit"))
	require.NoError(t, err)
	require.Equal(t, "0\n", string(exit))
}

func TestTheNightComparesWithTheOldestDailyBuild(t *testing.T) {
	script, err := filepath.Abs("last-release.sh")
	require.NoError(t, err)
	oldest := func(tags ...string) string {
		said, _, err := shell(t, t.TempDir(), "printf '%s' '"+strings.Join(tags, "\n")+"' | bash "+script+" oldest", "NOW=2026-12-23")
		require.NoError(t, err, said)
		return strings.TrimSpace(said)
	}
	pinned, week, today := "build-20261101-000000-aaaaaaa", "build-20261217-230000-bbbbbbb", "build-20261223-010000-ccccccc"
	require.Equal(t, week, oldest(today, pinned, week), "a pinned build is not what main is compared with")
	require.Equal(t, today, oldest(today))
	require.Equal(t, "build-20261102-000000-ddddddd", oldest("build-20261102-000000-ddddddd", pinned))
	require.Empty(t, oldest(""))
}

// The step is taken from nightly-report.yml and run with a gh that writes down
// what it was asked and answers from a list of open issues.
func TestARedNightHasAnIssueOfItsOwn(t *testing.T) {
	body, err := os.ReadFile("../../.github/workflows/nightly-report.yml")
	require.NoError(t, err)
	var w struct {
		On struct {
			Run struct{ Workflows []string } `yaml:"workflow_run"`
		}
		Jobs map[string]struct{ Steps []struct{ Run string } }
	}
	require.NoError(t, yaml.Unmarshal(body, &w))
	night, _ := readWorkflow(t, "last-release.yml")
	require.Contains(t, w.On.Run.Workflows, night.Name)
	require.Contains(t, w.On.Run.Workflows, "Nightly")
	script := w.Jobs["report"].Steps[0].Run

	const fake = `#!/bin/bash
echo "$*" >> "$ASKED"
case "$1 $2" in
  "issue list") [[ "$*" == *"\"$OPEN\""* ]] && [ -n "$OPEN" ] && echo 7; exit 0 ;;
  "run list") echo '[{"headSha":"good","event":"schedule","createdAt":"2026-12-01"}]' ;;
  "issue create"|"issue comment") cat "${@: -1}" >> "$ASKED" ;;
  *) echo "- a line" ;;
esac
`
	report := func(name, conclusion, open string) string {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "gh"), []byte(fake), 0o755))
		asked := filepath.Join(dir, "asked")
		said, _, err := shell(t, dir, script, "PATH="+dir+":"+os.Getenv("PATH"), "ASKED="+asked, "OPEN="+open,
			"WORKFLOW="+name, "RUN_CONCLUSION="+conclusion, "RUN_ID=1", "RUN_URL=https://run", "RUN_EVENT=schedule",
			"RUN_CREATED=2026-12-23", "HEAD_SHA=bad", "GH_REPO=a/b")
		require.NoError(t, err, said)
		out, err := os.ReadFile(asked)
		require.NoError(t, err)
		return string(out)
	}
	titles := map[string]string{"Nightly": "Nightly CI is red on main", "Last release": "Last release is red on main"}
	for name, title := range titles {
		red := report(name, "failure", "")
		require.Contains(t, red, "issue create --title "+title+" ")
		require.Contains(t, red, "run list --workflow "+name+" ")
		require.Contains(t, red, "The "+name+" run on main finished red.")
		require.Equal(t, name == "Last release", strings.Contains(red, "tools/lastrelease/settled.txt"))
		require.Contains(t, report(name, "failure", title), "issue comment 7")
		require.Contains(t, report(name, "success", title), "issue close 7")
		for other, theirs := range titles {
			if other != name {
				require.NotContains(t, report(name, "success", theirs), "issue close", "a green %s closed the issue of %s", name, other)
				require.Contains(t, report(name, "failure", theirs), "issue create")
			}
		}
	}
}

package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// What `github.fork_policy` does, now that it does anything.
//
// Every test here was written against the broken behaviour first and watched
// fail. Before the gate existed, `af up` on a fork pull request with
// `fork_policy: never` printed "Bringing up forkrepro-main-0cd221" and went to
// the Docker daemon, so the refusal assertions all failed on the message and
// the attack test below failed by letting the attack through.
//
// The allowed cases assert AF-RUN-040 rather than a successful environment.
// That is lifecycle_failure_test.go's trick: a file where `.antifailure` would
// go makes `af up` fail as soon as it opens its state directory, which is
// after the gate and before anything is built. It is the cheapest observable
// that says "the gate let this through", and it costs no daemon.

// forkManifest is the manifest committed to the base branch, with a policy.
func forkManifest(policy string) string {
	return `version: 1
name: standing
services:
  - name: standing
    kind: web
    build:
      strategy: dockerfile
      dockerfile: Dockerfile
    command: node server.js
    port: 3000
database:
  provider: docker
  version: 17
  url_env: DATABASE_URL
egress:
  default: block
github:
  mode: actions
  fork_policy: ` + policy + `
`
}

// forkRepo builds a checkout with basePolicy committed to the base branch and
// headPolicy in the working tree, which is the difference the attack test
// turns on.
func forkRepo(t *testing.T, basePolicy, headPolicy string) string {
	t.Helper()
	dir := t.TempDir()
	write := func(name, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
	write("Dockerfile", "FROM alpine\n")
	write("antifailure.yaml", forkManifest(basePolicy))

	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.test",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.test")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	}
	git("init", "-q", "-b", "main")
	git("add", "-A")
	git("commit", "-qm", "base")

	if headPolicy != basePolicy {
		write("antifailure.yaml", forkManifest(headPolicy))
	}
	// Where .antifailure would be created, so af up fails the moment it opens
	// its state directory. Written after the commit so it is not in the tree
	// the base manifest is read from.
	write(".antifailure", "not a directory")
	return dir
}

// forkEvent writes a payload and returns its path.
func forkEvent(t *testing.T, dir, headRepo string, labels ...string) string {
	t.Helper()
	quoted := make([]string, 0, len(labels))
	for _, l := range labels {
		quoted = append(quoted, `{"name":"`+l+`"}`)
	}
	head := `null`
	if headRepo != "" {
		head = `{"full_name":"` + headRepo + `"}`
	}
	base := gitOut(t, dir, "rev-parse", "main")
	body := `{"action":"opened","number":7,"repository":{"full_name":"acme/shop","default_branch":"main"},
	  "pull_request":{"number":7,"labels":[` + strings.Join(quoted, ",") + `],
	    "head":{"sha":"c0ffee","ref":"attack","repo":` + head + `},
	    "base":{"ref":"main","sha":"` + base + `","repo":{"full_name":"acme/shop"}}}}`
	path := filepath.Join(dir, "event.json")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	return path
}

// approvalEvent is a label event on a fork's pull request whose head is sha.
func approvalEvent(t *testing.T, dir, action, label, sha string) string {
	t.Helper()
	body := `{"action":"` + action + `","number":7,"label":{"name":"` + label + `"},
	  "repository":{"full_name":"acme/shop","default_branch":"main"},"pull_request":{"number":7,
	  "labels":[{"name":"antifailure:allow"}],
	  "base":{"ref":"main","sha":"` + gitOut(t, dir, "rev-parse", "main") + `"},
	  "head":{"sha":"` + sha + `","repo":{"full_name":"stranger/shop"}}}}`
	path := filepath.Join(t.TempDir(), "event.json")
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	return path
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c",
		"user.email=t@example.test", "-c", "gc.auto=0"}, args...)...)
	out, err := cmd.Output()
	require.NoError(t, err, "git %s", strings.Join(args, " "))
	return strings.TrimSpace(string(out))
}

// The checkout is what runs, so an answer about the change holds only when it is
// the head the event names, or GitHub's own merge of it.
func TestCheckedOut_IsTheHeadOrGitHubsMergeOfIt(t *testing.T) {
	dir := forkRepo(t, "label", "label")
	base := gitOut(t, dir, "rev-parse", "HEAD")
	commit := func(parents ...string) string {
		args := []string{"commit-tree", "HEAD^{tree}", "-m", "x"}
		for _, p := range parents {
			args = append(args, "-p", p)
		}
		return gitOut(t, dir, args...)
	}
	head := commit(base)
	later := commit(head)
	merge, mergeOfLater := commit(base, head), commit(base, later)

	for name, c := range map[string]struct {
		event, at, githubSHA string
		want                 bool
	}{
		"the head":                       {"pull_request", head, "", true},
		"GitHub's merge of it":           {"pull_request", merge, merge, true},
		"GitHub's merge of a later push": {"pull_request", mergeOfLater, mergeOfLater, false},
		"a commit pushed later":          {"pull_request", later, merge, false},
		"somebody's own merge":           {"pull_request", merge, base, false},
		"that merge under target":        {"pull_request_target", merge, merge, false},
		"the base":                       {"pull_request_target", base, base, false},
	} {
		t.Run(name, func(t *testing.T) {
			gitOut(t, dir, "update-ref", "--no-deref", "HEAD", c.at)
			env := map[string]string{"GITHUB_EVENT_NAME": c.event, "GITHUB_SHA": c.githubSHA}
			require.Equal(t, c.want, checkedOut(&Env{WorkDir: dir, Getenv: func(k string) string { return env[k] }}, head))
		})
	}
}

// An approval is for one commit. The checkout is what runs, so it has to be that
// commit, or the merge of it that GitHub started the run for.
func TestForkGate_AnApprovalCountsForTheCommitItWasGivenTo(t *testing.T) {
	dir := forkRepo(t, "label", "label")
	base := gitOut(t, dir, "rev-parse", "HEAD")
	commit := func(parents ...string) string {
		args := []string{"commit-tree", "HEAD^{tree}", "-m", "x"}
		for _, p := range parents {
			args = append(args, "-p", p)
		}
		return gitOut(t, dir, args...)
	}
	approved := commit(base)
	pushedLater := commit(approved)
	merge := commit(base, approved)
	mergeOfLater := commit(base, pushedLater)

	for name, c := range map[string]struct {
		event, action, label, head, githubSHA string
		refused                               bool
	}{
		"the approved commit":                {"pull_request", "labeled", "antifailure:allow", approved, "", false},
		"GitHub's merge of it":               {"pull_request", "labeled", "antifailure:allow", merge, merge, false},
		"the approved commit, base secrets":  {"pull_request_target", "labeled", "antifailure:allow", approved, base, false},
		"a commit pushed after the approval": {"pull_request", "labeled", "antifailure:allow", pushedLater, merge, true},
		"GitHub's merge of a later push":     {"pull_request", "labeled", "antifailure:allow", mergeOfLater, mergeOfLater, true},
		"a merge the fork made itself":       {"pull_request", "labeled", "antifailure:allow", merge, base, true},
		"that merge with base secrets":       {"pull_request_target", "labeled", "antifailure:allow", merge, merge, true},
		"the base, and not the change":       {"pull_request_target", "labeled", "antifailure:allow", base, base, true},
		"a push that kept the label":         {"pull_request", "synchronize", "", approved, "", true},
		"closed and opened again":            {"pull_request", "reopened", "", approved, "", true},
		"another label":                      {"pull_request", "labeled", "bug", approved, "", true},
		"the approval withdrawn":             {"pull_request", "unlabeled", "antifailure:allow", approved, "", true},
	} {
		t.Run(name, func(t *testing.T) {
			gitOut(t, dir, "update-ref", "--no-deref", "HEAD", c.head)
			gitOut(t, dir, "update-ref", "refs/remotes/origin/main", base)
			env := prEnv(approvalEvent(t, dir, c.action, c.label, approved))
			env["GITHUB_EVENT_NAME"], env["GITHUB_SHA"] = c.event, c.githubSHA
			e := &Env{WorkDir: dir, Getenv: func(k string) string { return env[k] }}
			d := forkGate(e)
			require.Equal(t, c.refused, d.Refused, d.Reason)
			require.Contains(t, d.Source, "the base commit ", "the policy was read, and is not the default")
			if c.refused {
				require.True(t, strings.HasPrefix(forkRun(e, "", "", d).Skipped,
					"To have this commit checked, a maintainer removes the `antifailure:allow` label and adds it again."))
			}
		})
	}
}

// withBase points the event at another base commit.
func withBase(t *testing.T, env map[string]string, sha string) {
	t.Helper()
	file := env["GITHUB_EVENT_PATH"]
	body, err := os.ReadFile(file)
	require.NoError(t, err)
	changed := regexp.MustCompile(`"ref":"main","sha":"[^"]*"`).ReplaceAll(body, []byte(`"ref":"main","sha":"`+sha+`"`))
	require.NotEqual(t, string(body), string(changed))
	require.NoError(t, os.WriteFile(file, changed, 0o644))
}

// A fork can push a merge commit of its own and choose its first parent, and can
// be checked out where a branch or a tag is named like the base. Only the commit
// in the event says what the policy is.
func TestForkGate_AForksOwnMergeCommitDoesNotChooseThePolicy(t *testing.T) {
	for _, theirs := range []string{"never", "always"} {
		t.Run(theirs, func(t *testing.T) {
			dir := changedRepo(t, map[string]string{"antifailure.yaml": forkManifest("label"),
				"Dockerfile": "FROM alpine\n"}, map[string]*string{"antifailure.yaml": to(forkManifest(theirs))})
			real, planted := gitOut(t, dir, "rev-parse", "main"), gitOut(t, dir, "rev-parse", "HEAD")
			merge := gitOut(t, dir, "commit-tree", "HEAD^{tree}", "-p", planted, "-p", real, "-m", "merge")
			gitOut(t, dir, "update-ref", "--no-deref", "HEAD", merge)
			require.Equal(t, planted, gitOut(t, dir, "rev-parse", "HEAD^1"))
			env := prEnv(forkEvent(t, dir, "stranger/shop"))
			gate := func() forkDecision {
				return forkGate(&Env{WorkDir: dir, Getenv: func(k string) string { return env[k] }})
			}

			// The branch, the tag and the remote branch all say what the fork wants.
			gitOut(t, dir, "tag", "origin/main", planted)
			gitOut(t, dir, "update-ref", "refs/remotes/origin/main", planted)
			gitOut(t, dir, "update-ref", "refs/heads/main", planted)
			d := gate()
			require.True(t, d.Refused)
			require.Equal(t, schema.ForkLabel, d.Policy, d.Source)
			require.Equal(t, "the base commit "+real[:12], d.Source)

			for name, sha := range map[string]string{"not in the checkout": strings.Repeat("a", 40),
				"none": "", "a name": "main"} {
				withBase(t, env, sha)
				d = gate()
				require.True(t, d.Refused, name)
				require.Equal(t, schema.ForkLabel, d.Policy, name)
				require.Equal(t, "the safe default", d.Source, name)
				require.NotEmpty(t, d.Notes, name)
			}
		})
	}

	// A base commit with no manifest at all.
	dir := changedRepo(t, map[string]string{"README.md": "# r\n"},
		map[string]*string{"antifailure.yaml": to(forkManifest("always")), "Dockerfile": to("FROM alpine\n")})
	env := prEnv(forkEvent(t, dir, "stranger/shop"))
	d := forkGate(&Env{WorkDir: dir, Getenv: func(k string) string { return env[k] }})
	require.True(t, d.Refused)
	require.Equal(t, schema.ForkLabel, d.Policy)
}

// This repository lets a fork's run start, because GitHub asks a maintainer
// first. That is a line in our own manifest and not the default: the same
// manifest without the key refuses.
func TestForkGate_OurOwnManifestLetsAForkRunAndTheDefaultDoesNot(t *testing.T) {
	body, err := os.ReadFile(filepath.Join("..", "..", "..", "antifailure.yaml"))
	require.NoError(t, err)
	_, ours, found := strings.Cut(string(body), "\ngithub:\n")
	require.True(t, found)
	require.Contains(t, ours, "  fork_policy: ")
	without := regexp.MustCompile(`(?m)^  fork_policy: .*$`).ReplaceAllString(ours, "")

	for name, c := range map[string]struct {
		block   string
		refused bool
	}{"ours": {ours, false}, "without the key": {without, true}} {
		t.Run(name, func(t *testing.T) {
			web, _, _ := strings.Cut(forkManifest("label"), "github:\n")
			dir := changedRepo(t, map[string]string{"antifailure.yaml": web + "github:\n" + c.block,
				"Dockerfile": "FROM alpine\n"}, nil)
			env := prEnv(forkEvent(t, dir, "stranger/shop"))
			d := forkGate(&Env{WorkDir: dir, Getenv: func(k string) string { return env[k] }})
			require.Equal(t, c.refused, d.Refused, "%s %v", d.Reason, d.Notes)
			require.Contains(t, d.Source, "the base commit ", "the manifest was read, and not a default: %v", d.Notes)
		})
	}
}

// runUp runs af up with a substituted environment and returns everything it
// said, plus the exit code.
func runUp(t *testing.T, dir string, env map[string]string) (int, string) {
	t.Helper()
	var out, errW bytes.Buffer
	code := Execute(context.Background(), []string{"up"}, Options{
		Stdout: &out, Stderr: &errW, Stdin: strings.NewReader(""),
		Getenv: func(k string) string { return env[k] },
		Clock:  clock.New(), WorkDir: dir,
	})
	return code, strings.Join(strings.Fields(out.String()+errW.String()), " ")
}

// prEnv is what GitHub Actions sets on a pull request.
func prEnv(eventPath string) map[string]string {
	return map[string]string{
		"GITHUB_EVENT_NAME": "pull_request",
		"GITHUB_EVENT_PATH": eventPath,
		"GITHUB_REPOSITORY": "acme/shop",
		"GITHUB_BASE_REF":   "main",
		"GITHUB_HEAD_REF":   "attack",
		"GITHUB_REF":        "refs/pull/7/merge",
	}
}

func TestForkGate_NeverRefusesAForksPullRequest(t *testing.T) {
	dir := forkRepo(t, "never", "never")
	code, said := runUp(t, dir, prEnv(forkEvent(t, dir, "stranger/shop")))

	require.Equal(t, 6, code, "a policy denial is exit 6")
	require.Contains(t, said, "AF-GH-003")
	require.Contains(t, said, "stranger/shop")
	require.NotContains(t, said, "Starting ",
		"the refusal has to happen before an environment is named, "+
			"which is the whole difference between this and printing the policy")
}

func TestForkGate_LabelRefusesUntilAMaintainerAddsTheLabel(t *testing.T) {
	dir := forkRepo(t, "label", "label")

	code, said := runUp(t, dir, prEnv(forkEvent(t, dir, "stranger/shop", "needs-review")))
	require.Equal(t, 6, code)
	require.Contains(t, said, "AF-GH-003")
	require.Contains(t, said, "antifailure:allow")

	// And with it. AF-RUN-040 is the state directory failing, which is the
	// step after the gate: reaching it is the proof the gate let this through.
	code, said = runUp(t, dir, prEnv(approvalEvent(t, dir, "labeled", "antifailure:allow", gitOut(t, dir, "rev-parse", "HEAD"))))
	require.NotContains(t, said, "AF-GH-003", "the label is what the docs promise, so it has to work")
	require.Contains(t, said, "AF-RUN-040")
	require.NotEqual(t, 6, code)
}

// The attack the gate exists to survive, and the reason it does not read the
// manifest in front of it.
//
// The manifest lives in the repository, so on a fork pull request the checked
// out antifailure.yaml is the FORK'S. If the policy were read from there,
// anybody could add `fork_policy: always` to their own pull request and the
// security control would be a suggestion. This test fails, loudly, against any
// implementation that reads the tree under test.
func TestForkGate_ReadsThePolicyFromTheBaseBranchAndNotFromTheFork(t *testing.T) {
	dir := forkRepo(t, "never", "always")

	// Sanity: the working tree really does say always, so a pass here is not
	// the fixture failing to set up the attack.
	head, err := os.ReadFile(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)
	require.Contains(t, string(head), "fork_policy: always")

	code, said := runUp(t, dir, prEnv(forkEvent(t, dir, "stranger/shop")))
	require.Equal(t, 6, code,
		"the fork's own manifest must not be able to lift the base branch's policy")
	require.Contains(t, said, "AF-GH-003")
	require.Contains(t, said, "never")
}

// The cases where the gate has no opinion, tested at the gate rather than
// through the command.
//
// Deliberate, and the reason belongs next to it: an allowed run goes on to do
// real work, and on this codebase `af up` takes forty seconds to reach the
// state directory even when it is going to fail there. One allowed run through
// the whole command is enough to prove the wiring, and it is in the label test
// above. Multiplying it by every silent case buys nothing but minutes.
func TestForkGate_IsSilentWhenThereIsNoForkInTheQuestion(t *testing.T) {
	dir := forkRepo(t, "never", "never")
	gate := func(env map[string]string) forkDecision {
		return forkGate(&Env{WorkDir: dir, Getenv: func(k string) string { return env[k] }})
	}

	t.Run("a pull request from the same repository", func(t *testing.T) {
		d := gate(prEnv(forkEvent(t, dir, "acme/shop")))
		require.False(t, d.Refused,
			"fork_policy is about forks; a branch on the repository is people with write access")
	})

	t.Run("a push", func(t *testing.T) {
		env := prEnv(forkEvent(t, dir, "stranger/shop"))
		env["GITHUB_EVENT_NAME"] = "push"
		require.False(t, gate(env).Refused)
	})

	t.Run("a workstation, with no GitHub at all", func(t *testing.T) {
		require.False(t, gate(nil).Refused)
	})

	t.Run("a base branch that says always", func(t *testing.T) {
		always := forkRepo(t, "always", "always")
		d := forkGate(&Env{WorkDir: always, Getenv: func(k string) string {
			return prEnv(forkEvent(t, always, "stranger/shop"))[k]
		}})
		require.False(t, d.Refused, "always is a policy somebody chose, and it has to be honoured")
		require.Equal(t, schema.ForkAlways, d.Policy)
	})
}

// A pull request event whose payload cannot be read is not a pull request that
// is fine. This is the arm where an implementation folding "cannot tell" into
// "not a fork" turns every unreadable payload into an allow.
func TestForkGate_FailsClosedWhenTheEventCannotBeRead(t *testing.T) {
	dir := forkRepo(t, "never", "never")

	for name, env := range map[string]map[string]string{
		"no event path": {"GITHUB_EVENT_NAME": "pull_request"},
		"a path that is not there": {
			"GITHUB_EVENT_NAME": "pull_request",
			"GITHUB_EVENT_PATH": filepath.Join(dir, "nothing.json"),
		},
	} {
		t.Run(name, func(t *testing.T) {
			code, said := runUp(t, dir, env)
			require.Equal(t, 6, code)
			require.Contains(t, said, "AF-GH-003")
		})
	}

	t.Run("a payload that is not a pull request", func(t *testing.T) {
		path := filepath.Join(dir, "junk.json")
		require.NoError(t, os.WriteFile(path, []byte(`{"zen":"hello"}`), 0o644))
		code, said := runUp(t, dir, map[string]string{
			"GITHUB_EVENT_NAME": "pull_request", "GITHUB_EVENT_PATH": path,
		})
		require.Equal(t, 6, code)
		require.Contains(t, said, "AF-GH-003")
	})
}

// pull_request_target is the configuration this whole control matters most
// for: it hands the BASE repository's secrets to a job checking out a
// stranger's code, on purpose.
func TestForkGate_CoversPullRequestTarget(t *testing.T) {
	dir := forkRepo(t, "label", "label")
	env := prEnv(forkEvent(t, dir, "stranger/shop"))
	env["GITHUB_EVENT_NAME"] = "pull_request_target"
	code, said := runUp(t, dir, env)
	require.Equal(t, 6, code)
	require.Contains(t, said, "AF-GH-003")
}

// A shallow clone cannot produce the base branch, so the policy cannot be read
// from it. Landing on label rather than on the fork's copy is the fail-closed
// property, and saying so is what stops it being a silent one.
func TestForkGate_FallsBackToLabelWhenTheBaseBranchIsNotInTheCheckout(t *testing.T) {
	dir := forkRepo(t, "always", "always")
	env := prEnv(forkEvent(t, dir, "stranger/shop"))
	withBase(t, env, strings.Repeat("a", 40))

	code, said := runUp(t, dir, env)
	require.Equal(t, 6, code,
		"a base branch nobody can read must not be answered with the fork's own manifest")
	require.Contains(t, said, "antifailure:allow")
	require.Contains(t, said, "fetch-depth: 0",
		"the fallback has to say what to do about it, or it is a mystery refusal")
}

// runCIReport runs af ci the way the action does and returns its exit code, the
// report as one line of prose, and the JSON a control plane is sent.
func runCIReport(t *testing.T, dir string, env map[string]string) (int, string, report.Run) {
	t.Helper()
	files := t.TempDir()
	md, js := filepath.Join(files, "report.md"), filepath.Join(files, "report.json")
	var stdout, stderr bytes.Buffer
	code := Execute(context.Background(), []string{"ci", "--report", md, "--report-json", js}, Options{
		Stdout: &stdout, Stderr: &stderr, Stdin: strings.NewReader(""),
		Getenv: func(k string) string { return env[k] },
		Clock:  clock.New(), WorkDir: dir,
	})
	body, err := os.ReadFile(md)
	require.NoError(t, err, "the comment is how this speaks on a pull request: %s", stderr.String())
	encoded, err := os.ReadFile(js)
	require.NoError(t, err, "the control plane hears about a refused run from this file")
	var run report.Run
	require.NoError(t, json.Unmarshal(encoded, &run))
	require.NotContains(t, stdout.String()+stderr.String(), "Starting ")
	return code, strings.Join(strings.Fields(string(body)), " "), run
}

// A run that checked nothing is not a pass. An unlabelled fork used to exit
// zero, so a repository requiring this check merged the pull request untested.
func TestForkGate_CIIsNotAPassForAnUnlabelledFork(t *testing.T) {
	dir := forkRepo(t, "label", "label")
	code, said, run := runCIReport(t, dir, prEnv(forkEvent(t, dir, "stranger/shop")))

	require.Equal(t, 9, code, "nothing was checked, so this is the code for a run that could not judge")
	require.True(t, strings.HasPrefix(run.Skipped,
		"To have this pull request checked, a maintainer adds the `antifailure:allow` label."),
		"the first line says what to do, and it said: %s", run.Skipped)
	require.Contains(t, said, "Could not tell if this is ready to merge")
	require.Contains(t, said, "Nothing ran. This is not a pass.")
	require.Contains(t, said,
		"**This check did not run.** To have this pull request checked, a maintainer adds the `antifailure:allow` label.")
	require.NotContains(t, said, "passed")
	require.Empty(t, run.Workflows, "a control plane reads no workflows as unverified, never as passed")
}

// never is a choice the owner made about every fork, so it does not turn each
// one red for good. The report says the green means nothing was tested.
func TestForkGate_CIStaysGreenWhenTheOwnerChoseNeverAndSaysNothingWasTested(t *testing.T) {
	dir := forkRepo(t, "never", "never")
	code, said, run := runCIReport(t, dir, prEnv(forkEvent(t, dir, "stranger/shop")))

	require.Zero(t, code)
	require.Contains(t, run.Skipped, "Nothing in this pull request was tested.")
	require.Contains(t, said, run.Skipped)
	require.NotContains(t, run.Skipped, "To have this pull request checked",
		"the label lifts nothing under never, so naming it as the next step would be false")
}

// The zero for never belongs to the base branch. A fork that writes never into
// its own manifest would otherwise turn its own unchecked pull request green.
func TestForkGate_CIDoesNotTakeNeverFromTheForksOwnManifest(t *testing.T) {
	dir := forkRepo(t, "label", "never")
	code, _, run := runCIReport(t, dir, prEnv(forkEvent(t, dir, "stranger/shop")))
	require.Equal(t, 9, code, "said: %s", run.Skipped)

	// And with no base branch in the checkout, where the policy is unknown.
	dir = forkRepo(t, "never", "never")
	env := prEnv(forkEvent(t, dir, "stranger/shop"))
	withBase(t, env, strings.Repeat("a", 40))
	code, _, run = runCIReport(t, dir, env)
	require.Equal(t, 9, code, "said: %s", run.Skipped)
}

// A payload nobody could read says nothing about whose code this is, so it
// passes under no policy, never included.
func TestForkGate_CIIsNotAPassWhenTheEventCannotBeRead(t *testing.T) {
	for _, policy := range []string{"never", "label", "always"} {
		t.Run(policy, func(t *testing.T) {
			dir := forkRepo(t, policy, policy)
			code, _, run := runCIReport(t, dir, prEnv(filepath.Join(dir, "nothing.json")))
			require.Equal(t, 9, code)
			require.Contains(t, run.Skipped, "could not be read")
			require.NotContains(t, run.Skipped, "read from",
				"no policy was read, so naming a place it came from would be false")
			require.NotContains(t, run.Skipped, "To have this pull request checked",
				"a label cannot repair a payload that did not arrive")
		})
	}
}

// A real finding wins over both answers a skipped run has. Something that looks
// at the change before the fork is refused, a leaked key for one, must not be
// reported as "could not judge", and must not be excused by never.
func TestSkippedRun_AFindingThatFailsWinsOverNotJudged(t *testing.T) {
	for _, policy := range []string{"never", "label"} {
		t.Run(policy, func(t *testing.T) {
			dir := forkRepo(t, policy, policy)
			env := prEnv(forkEvent(t, dir, "stranger/shop"))
			var stdout bytes.Buffer
			e := &Env{WorkDir: dir, Getenv: func(k string) string { return env[k] },
				Out: NewOutput(&stdout, &stdout)}
			run := forkRun(e, "", "", forkGate(e))
			run.Findings = []report.Finding{{Rule: ruleCheckFailed, Level: report.LevelFail,
				Where: "x", Title: "A real problem.", Detail: "x"}}
			require.Equal(t, aferrors.ExitTestFailure, exitCodeOfSilent(t, skippedRun(e, run, "", "")))
		})
	}
}

// Every door, not just the one in the workflow template.
//
// af ci is the command the template runs, and it is not the only way an
// environment is created. A gate on af ci alone would be a gate on the front
// of the building: `af up` is what a dispatch runs and what anybody writing
// their own workflow reaches for, `af test` drives the agents at whatever is
// standing, and `af load run` points traffic at it.
func TestForkGate_CoversEveryCommandThatTouchesAnEnvironment(t *testing.T) {
	dir := forkRepo(t, "never", "never")
	env := prEnv(forkEvent(t, dir, "stranger/shop"))

	for _, args := range [][]string{{"up"}, {"test"}, {"load", "run"}, {"load", "smoke"},
		{"workload", "run", "--kind", "load"}} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			var out, errW bytes.Buffer
			code := Execute(context.Background(), args, Options{
				Stdout: &out, Stderr: &errW, Stdin: strings.NewReader(""),
				Getenv: func(k string) string { return env[k] },
				Clock:  clock.New(), WorkDir: dir,
			})
			said := strings.Join(strings.Fields(out.String()+errW.String()), " ")
			require.Equal(t, 6, code, "said: %s", said)
			require.Contains(t, said, "AF-GH-003")
		})
	}
}

// The gate comes before the run is claimed. A run that is claimed and then refused
// would stay open in the console until it times out.
func TestForkGate_AWorkloadRunIsRefusedBeforeItIsClaimed(t *testing.T) {
	dir := forkRepo(t, "never", "never")
	for name, c := range map[string]struct {
		env    map[string]string
		claims bool
	}{
		"a fork": {prEnv(forkEvent(t, dir, "stranger/shop")), false},
		"the button or the timer, which is no pull request": {map[string]string{}, true},
	} {
		t.Run(name, func(t *testing.T) {
			var asked atomic.Int32
			hosted := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				asked.Add(1)
				w.WriteHeader(http.StatusNotFound)
			}))
			defer hosted.Close()
			c.env["AF_CONTROL_PLANE_URL"], c.env["AF_CONTROL_PLANE_TOKEN"] = hosted.URL, "aft_for_this_test"
			var out bytes.Buffer
			code := Execute(context.Background(), []string{"workload", "run", "--kind", "load", "--timeout", "1s"}, Options{
				Stdout: &out, Stderr: &out, Stdin: strings.NewReader(""),
				Getenv: func(k string) string { return c.env[k] },
				Clock:  clock.New(), WorkDir: dir,
			})
			require.Equal(t, c.claims, asked.Load() > 0, out.String())
			require.Equal(t, !c.claims, strings.Contains(out.String(), "AF-GH-003"), out.String())
			require.NotZero(t, code)
		})
	}
}

// github.comment: false, which nothing consulted.
//
// The setting defaults to true, `af explain` printed "comment on", and turning
// it off left the comment exactly where it was: writeReport wrote the file
// whatever the manifest said, and the workflow's own step posts whatever it
// finds at that path.
//
// It is answered with a STEP OUTPUT rather than by suppressing the file, and
// the first version of this did suppress the file. `github-lifecycle` caught
// why that breaks: the hosted publish step builds its payload with
// `jq --rawfile markdown report.md` while being gated on
// `hashFiles('report.json')`, so a missing report.md does not skip that step,
// it makes it FAIL. `comment: false` would have turned a quiet run into a red
// one. The report is also the job summary and the payload a control plane is
// sent; the setting means do not comment, not do not produce a report.
func commentEnv(t *testing.T, dir string, actions bool) (map[string]string, string) {
	t.Helper()
	out := filepath.Join(dir, "outputs.txt")
	env := prEnv(forkEvent(t, dir, "acme/shop"))
	env["GITHUB_OUTPUT"] = out
	if actions {
		env["GITHUB_ACTIONS"] = "true"
	}
	return env, out
}

func outputs(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	require.NoError(t, err, "the engine has to write the answer somewhere the workflow can read it")
	return string(body)
}

func TestComment_FalseTellsTheWorkflowNotToComment(t *testing.T) {
	dir := forkRepo(t, "always", "always")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"),
		[]byte(strings.Replace(forkManifest("always"), "  mode: actions",
			"  mode: actions\n  comment: false", 1)), 0o644))

	report := filepath.Join(dir, "report.md")
	env, out := commentEnv(t, dir, true)
	var stdout, stderr bytes.Buffer
	Execute(context.Background(), []string{"ci", "--report", report}, Options{
		Stdout: &stdout, Stderr: &stderr, Stdin: strings.NewReader(""),
		Getenv: func(k string) string { return env[k] },
		Clock:  clock.New(), WorkDir: dir,
	})

	require.Contains(t, outputs(t, out), "comment=false")
	require.Contains(t, strings.Join(strings.Fields(stdout.String()+stderr.String()), " "),
		"github.comment: false",
		"a decision nobody prints is a decision nobody can debug")
}

// The report file SURVIVES comment: false. This is the assertion that pins the
// correction: suppressing it broke the hosted publish step, which reads
// report.md while being gated on report.json.
func TestComment_FalseStillLeavesTheReportOnDisk(t *testing.T) {
	dir := forkRepo(t, "never", "never")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"),
		[]byte(strings.Replace(forkManifest("never"), "  mode: actions",
			"  mode: actions\n  comment: false", 1)), 0o644))

	report := filepath.Join(dir, "report.md")
	env, _ := commentEnv(t, dir, true)
	env["GITHUB_EVENT_PATH"] = forkEvent(t, dir, "stranger/shop")
	var stdout, stderr bytes.Buffer
	Execute(context.Background(), []string{"ci", "--report", report}, Options{
		Stdout: &stdout, Stderr: &stderr, Stdin: strings.NewReader(""),
		Getenv: func(k string) string { return env[k] },
		Clock:  clock.New(), WorkDir: dir,
	})

	body, err := os.ReadFile(report)
	require.NoError(t, err,
		"the report is the job summary and the control plane's payload too; "+
			"a step that reads a file somebody deleted fails rather than skipping")
	require.Contains(t, string(body), "antifailure:report")
}

// comment: true is written too, not just omitted. A key that appears only when
// it is false reads as an empty string in a workflow expression, and an empty
// string is not "true" to somebody debugging at eleven at night. This is the
// same argument writeChangeOutputs already makes for the plan.
func TestComment_TrueIsWrittenRatherThanLeftOut(t *testing.T) {
	dir := forkRepo(t, "never", "never")
	env, out := commentEnv(t, dir, true)
	env["GITHUB_EVENT_PATH"] = forkEvent(t, dir, "stranger/shop")
	var stdout, stderr bytes.Buffer
	Execute(context.Background(), []string{"ci"}, Options{
		Stdout: &stdout, Stderr: &stderr, Stdin: strings.NewReader(""),
		Getenv: func(k string) string { return env[k] },
		Clock:  clock.New(), WorkDir: dir,
	})
	require.Contains(t, outputs(t, out), "comment=true")
}

// af change writes the file that gets posted when nothing else runs, and it is
// the step the workflow's condition reads, so it answers the same question.
func TestComment_AfChangeAnswersTheSameQuestion(t *testing.T) {
	dir := forkRepo(t, "always", "always")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"),
		[]byte(strings.Replace(forkManifest("always"), "  mode: actions",
			"  mode: actions\n  comment: false", 1)), 0o644))
	report := filepath.Join(dir, "report.md")
	env, out := commentEnv(t, dir, true)
	var stdout, stderr bytes.Buffer
	Execute(context.Background(), []string{"change", "--write", report}, Options{
		Stdout: &stdout, Stderr: &stderr, Stdin: strings.NewReader(""),
		Getenv: func(k string) string { return env[k] },
		Clock:  clock.New(), WorkDir: dir,
	})
	require.Contains(t, outputs(t, out), "comment=false")
	_, err := os.Stat(report)
	require.NoError(t, err, "and its file survives too")
}

// Outside Actions the setting is silent, because it is about a comment on a
// pull request and there is no GITHUB_OUTPUT to answer into.
func TestComment_IsSilentOnAWorkstation(t *testing.T) {
	dir := forkRepo(t, "always", "always")
	report := filepath.Join(dir, "report.md")
	var stdout, stderr bytes.Buffer
	Execute(context.Background(), []string{"ci", "--report", report}, Options{
		Stdout: &stdout, Stderr: &stderr, Stdin: strings.NewReader(""),
		Getenv: func(string) string { return "" },
		Clock:  clock.New(), WorkDir: dir,
	})
	_, err := os.Stat(report)
	require.NoError(t, err)
}

// A manifest that is not at the top of the repository. git resolves the path in
// "<rev>:<path>" from the top, not from the directory it runs in, so the base
// branch's manifest was looked for in the wrong place, never found, and the
// gate fell back to label. A base branch that said always was then refusing
// every fork, and one that said never was only saying so by luck.
func TestForkGate_ReadsTheBasePolicyOfAManifestInASubdirectory(t *testing.T) {
	top := t.TempDir()
	dir := filepath.Join(top, "services", "api")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	write := func(name, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644))
	}
	git := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", top}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.test",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.test")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	}
	write("Dockerfile", "FROM alpine\n")
	write("antifailure.yaml", forkManifest("always"))
	git("init", "-q", "-b", "main")
	git("add", "-A")
	git("commit", "-qm", "base")
	// The fork's working tree says never, so a decision of always can only
	// have come from the base branch.
	write("antifailure.yaml", forkManifest("never"))

	d := forkGate(&Env{WorkDir: dir, Getenv: func(k string) string {
		return prEnv(forkEvent(t, dir, "stranger/shop"))[k]
	}})
	require.Equal(t, schema.ForkAlways, d.Policy, "notes: %v", d.Notes)
	require.False(t, d.Refused)
}

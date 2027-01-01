package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// The jobs a website change may leave out, and the required check that answers for
// each. Vir approved the engine's tests and the Windows tests, and nothing else.
// The generators, the lint job, the website, the control plane and the security
// checks read files under www/ or were not approved, so they always run.
var leftOut = map[string]map[string][]string{
	"ci.yml":            {"engine": {"engine-live", "engine-tests", "own-engine-tests"}},
	"windows-tests.yml": {"engine": {"engine-tests"}, "runner": {"runner-tests"}},
}

func TestOnlyTheApprovedJobsAreLeftOutAndACheckAnswersForEach(t *testing.T) {
	t.Parallel()
	for file, checks := range leftOut {
		// Only the Windows tests may be left out after a merge, so only their workflow
		// asks about one. In ci.yml every answer but one runs the tests.
		merged, condition := file == "windows-tests.yml", "needs.changes.outputs.answer != 'website-only'"
		if merged {
			condition = "needs.changes.outputs.answer == 'everything'"
		}
		body, err := os.ReadFile(filepath.Join("..", "..", ".github", "workflows", file))
		require.NoError(t, err)
		var workflow struct {
			Jobs map[string]struct {
				Name    string            `yaml:"name"`
				Needs   yaml.Node         `yaml:"needs"`
				If      string            `yaml:"if"`
				Outputs map[string]string `yaml:"outputs"`
				Steps   []struct {
					ID   string            `yaml:"id"`
					Uses string            `yaml:"uses"`
					Run  string            `yaml:"run"`
					Env  map[string]string `yaml:"env"`
				} `yaml:"steps"`
			} `yaml:"jobs"`
		}
		require.NoError(t, yaml.Unmarshal(body, &workflow))
		require.Equal(t, merged, strings.Contains(string(body), "after-merge: 'true'"), file)
		require.NotContains(t, string(body), "edited", "%s: a new title would start every test again", file)
		if merged {
			require.Contains(t, string(body), "github.event_name == 'push' && github.sha || github.ref", "one merge must not replace the tests of another")
		}
		// The answer is the action's and nobody else's. A fixed website-only here would
		// leave the engine's tests out of every change, and every check would be green.
		changes := workflow.Jobs["changes"]
		require.Equal(t, map[string]string{"answer": "${{ steps.website.outputs.answer }}"}, changes.Outputs, file)
		require.Len(t, changes.Steps, 2, "%s: only the checkout and the action", file)
		require.True(t, strings.HasPrefix(changes.Steps[0].Uses, "actions/checkout@"), file)
		require.Equal(t, "website", changes.Steps[1].ID, file)
		require.Equal(t, "./.github/actions/website-only", changes.Steps[1].Uses, file)
		var want, got []string
		for _, jobs := range checks {
			want = append(want, jobs...)
		}
		needs := func(job string) []string {
			n := workflow.Jobs[job].Needs
			if n.Kind == yaml.ScalarNode {
				return []string{n.Value}
			}
			var out []string
			require.NoError(t, n.Decode(&out))
			return out
		}
		for name, job := range workflow.Jobs {
			if strings.Contains(job.If, "website") || strings.Contains(job.If, "changes") {
				require.Equal(t, condition, job.If, "%s: %s", file, name)
				require.Contains(t, needs(name), "changes", "%s: %s reads an answer it does not wait for", file, name)
				got = append(got, name)
			}
		}
		sort.Strings(want)
		sort.Strings(got)
		require.Equal(t, want, got, file)

		for check, jobs := range checks {
			job := workflow.Jobs[check]
			require.Equal(t, "${{ !cancelled() }}", job.If, "%s: %s", file, check)
			require.Subset(t, needs(check), append([]string{"changes"}, jobs...))
			var allowed []string
			for _, s := range job.Steps {
				if rest, ok := strings.CutPrefix(strings.TrimSpace(s.Run), "tools/ci/required.sh"); ok {
					allowed = strings.Fields(rest)
					require.Equal(t, "${{ toJSON(needs) }}", s.Env["NEEDS"])
					require.Equal(t, merged, s.Env["AFTER_MERGE"] == "true")
				}
			}
			sort.Strings(allowed)
			require.Equal(t, jobs, allowed, "%s: %s", file, check)
		}
	}
}

// decideStep is the action's own script, as the file holds it, and the names it
// reads. A value that came from a pull request must reach it as a variable.
func decideStep(t *testing.T) (script string, env map[string]string) {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "..", ".github", "actions", "website-only", "action.yml"))
	require.NoError(t, err)
	var action struct {
		Outputs map[string]struct {
			Value string `yaml:"value"`
		} `yaml:"outputs"`
		Runs struct {
			Steps []struct {
				ID  string            `yaml:"id"`
				Run string            `yaml:"run"`
				Env map[string]string `yaml:"env"`
			} `yaml:"steps"`
		} `yaml:"runs"`
	}
	require.NoError(t, yaml.Unmarshal(body, &action))
	require.Len(t, action.Runs.Steps, 1)
	require.Equal(t, "decide", action.Runs.Steps[0].ID)
	require.Equal(t, "${{ steps.decide.outputs.answer }}", action.Outputs["answer"].Value)
	require.NotContains(t, action.Runs.Steps[0].Run, "${{")
	return action.Runs.Steps[0].Run, action.Runs.Steps[0].Env
}

func TestTheActionTrustsOnlyTheDefaultBranch(t *testing.T) {
	t.Parallel()
	script, env := decideStep(t)
	require.Equal(t, "${{ github.event.pull_request.base.ref }}", env["BASE_REF"])
	require.Equal(t, "${{ github.event.repository.default_branch }}", env["DEFAULT_BRANCH"])
	rule, err := os.ReadFile("main.go")
	require.NoError(t, err)
	liar := strings.NewReplacer("return everything,", "return websiteOnly,", "return unknown,", "return websiteOnly,").Replace(string(rule))
	require.NotEqual(t, string(rule), liar)

	r, before := start(t)
	r.write("tools/websiteonly/main.go", string(rule))
	base := r.commit()
	r.git("branch", "-f", "main", base)
	r.git("switch", "-q", "-C", "page", base)
	r.write("www/page.tsx", "new")
	page := r.commit()
	r.git("switch", "-q", "-C", "engine", base)
	r.write("engine/main.go", "new")
	engine := r.commit()
	r.git("switch", "-q", "-C", "sly", base)
	r.write("tools/websiteonly/main.go", liar)
	r.write("engine/main.go", "new")
	sly := r.commit()
	// A branch of the author's own, where the rule lies, and a change on top of it.
	r.git("switch", "-q", "-C", "theirs", base)
	r.write("tools/websiteonly/main.go", liar)
	theirs := r.commit()
	r.write("engine/main.go", "new")
	onTheirs := r.commit()
	r.git("update-ref", "refs/remotes/origin/main", base)
	r.git("update-ref", "refs/remotes/origin/theirs", theirs)
	r.git("tag", "main", theirs) // A tag may have the name of a branch.

	ask := func(vars map[string]string) string {
		t.Helper()
		all := map[string]string{"EVENT": "pull_request", "REF": "refs/pull/1/merge", "DEFAULT_BRANCH": "main", "BASE_REF": "main",
			"BASE": base, "HEAD": page, "AFTER_MERGE": "false", "GOWORK": "off", "GITHUB_WORKSPACE": r.dir,
			"GITHUB_OUTPUT": filepath.Join(t.TempDir(), "output")}
		for k, v := range vars {
			all[k] = v
		}
		cmd := exec.Command("bash", "-c", script)
		cmd.Dir, cmd.Env = r.dir, os.Environ()
		for k, v := range all {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
		log, err := cmd.CombinedOutput()
		require.NoError(t, err, string(log))
		said, err := os.ReadFile(all["GITHUB_OUTPUT"])
		require.NoError(t, err)
		return strings.TrimSpace(strings.TrimPrefix(string(said), "answer="))
	}
	type vars = map[string]string

	require.Equal(t, websiteOnly, ask(vars{}), "a website pull request into main")
	for name, v := range map[string]vars{
		"a base from before the rule": {"BASE": before},
		"no base":                     {"BASE": ""},
		"a pull request that rewrites its own rule":  {"HEAD": sly},
		"an engine change":                           {"HEAD": engine},
		"another base, where the rule lies":          {"BASE_REF": "theirs", "BASE": theirs, "HEAD": onTheirs},
		"another base, and a website change":         {"BASE_REF": "theirs"},
		"a base that says main and is not on main":   {"BASE": theirs, "HEAD": onTheirs},
		"main with other letters":                    {"BASE_REF": "Main"},
		"main as a full name":                        {"BASE_REF": "refs/heads/main"},
		"a tag that is called main":                  {"BASE_REF": "refs/tags/main", "BASE": theirs, "HEAD": onTheirs},
		"a base branch that holds a command":         {"BASE_REF": "$(echo main)"},
		"no names at all":                            {"BASE_REF": "", "DEFAULT_BRANCH": ""},
		"a default branch that is not here":          {"BASE_REF": "gone", "DEFAULT_BRANCH": "gone"},
		"a schedule":                                 {"EVENT": "schedule", "BASE_REF": "", "BASE": "", "HEAD": "", "AFTER_MERGE": "true"},
		"a website push, where nobody asks about it": {"EVENT": "push", "REF": "refs/heads/main", "BASE_REF": ""},
		"an engine push, where nobody asks about it": {"EVENT": "push", "REF": "refs/heads/main", "BASE_REF": "", "HEAD": engine},
	} {
		require.Equal(t, everything, ask(v), name)
	}

	// A pull request keeps its checks when it is pointed at another base. From their
	// own branch to main, the result came from every test. From main to another base
	// and back, the change is still the website and nothing else.
	require.Equal(t, everything, ask(vars{"BASE_REF": "theirs", "BASE": theirs, "HEAD": onTheirs}))
	require.Equal(t, everything, ask(vars{"HEAD": onTheirs}), "and main itself would have said the same")
	require.Equal(t, websiteOnly, ask(vars{}))
	require.Equal(t, everything, ask(vars{"BASE_REF": "theirs", "BASE": theirs}))
	require.Equal(t, websiteOnly, ask(vars{}))

	// After a merge the question is the other way round: the tests run for a change
	// that did not wait for them, and whenever there is a doubt.
	merged := func(base, head string) string {
		r.git("update-ref", "refs/remotes/origin/main", head)
		return ask(vars{"EVENT": "push", "REF": "refs/heads/main", "BASE_REF": "", "BASE": base, "HEAD": head, "AFTER_MERGE": "true"})
	}
	require.Equal(t, everything, merged(base, page), "a website change did not wait")
	require.Equal(t, "already-tested", merged(base, engine), "an engine change ran them before")
	require.Equal(t, everything, merged(before, page), "no rule to read")
	require.Equal(t, everything, merged(strings.Repeat("0", 40), page), "the first push of a branch")
	require.Equal(t, everything, merged(base, base), "nothing changed, so nothing is known")
	r.git("update-ref", "refs/remotes/origin/main", engine)
	require.Equal(t, everything, ask(vars{"EVENT": "push", "REF": "refs/heads/other", "BASE": base, "HEAD": engine, "AFTER_MERGE": "true"}), "a push to another branch")
}

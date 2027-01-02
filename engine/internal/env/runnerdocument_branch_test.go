package env

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Which environment a runner job is about.
//
// The runner asks the engine for the sign in link it is waiting on, and the
// engine answers for a branch. It used to be told none, so it read the branch
// that was checked out, which is the candidate's. The baseline the security
// check drives runs from the same directory under a branch name of its own, so
// every sign in by link on that baseline's pages looked for its link in the
// candidate's inbox, waited thirty seconds and failed. On this repository's
// own check that was nineteen minutes of a security phase, and a side effect
// baseline nobody was signed in to.

// branchOf reads the branch back out of the bytes the runner is sent, because
// the defect was in what crossed the boundary and not in what a struct held.
func branchOf(t *testing.T, raw []byte) (branch string, present bool) {
	t.Helper()
	var doc map[string]json.RawMessage
	require.NoError(t, json.Unmarshal(raw, &doc))
	value, present := doc["branch"]
	if !present {
		return "", false
	}
	require.NoError(t, json.Unmarshal(value, &branch))
	return branch, true
}

func candidateForDocument(t *testing.T, branch string) *Orchestrator {
	t.Helper()
	o, err := New(Options{
		Root: t.TempDir(), Manifest: &schema.Manifest{Name: "app"}, Branch: branch,
		Getenv: func(string) string { return "" },
	})
	require.NoError(t, err)
	return o
}

func TestRunnerDocument_NamesTheBranchOfTheEnvironmentItDrives(t *testing.T) {
	t.Parallel()
	o := candidateForDocument(t, "feature/checkout")

	raw, err := o.runnerDocument(jobDocument{
		BaseURL: "http://127.0.0.1:46000", Artifacts: "/work/artifacts", WorkDir: "/work",
	})
	require.NoError(t, err)
	branch, present := branchOf(t, raw)
	require.True(t, present, "the runner has to be told which environment to ask the engine about")
	require.Equal(t, "feature/checkout", branch)
}

// Every environment built beside the candidate names itself. The runner drives
// only the first of these today, the security check's, and that is the one
// that had it wrong. The other two are driven over HTTP, and are here so that
// the day a runner drives one, it asks about the right environment.
func TestRunnerDocument_ABaselineNamesItselfAndNotTheCandidate(t *testing.T) {
	t.Parallel()
	candidate := candidateForDocument(t, "feature/checkout")

	for name, suffix := range map[string]string{
		"side effect baseline": securityBaselineSuffix,
		"oracle baseline":      baselineSuffix,
		"load baseline":        loadBaselineSuffix,
		"interface":            interfaceSuffix,
	} {
		baseline, err := candidate.baselineOrchestrator(t.TempDir(), "gv_1", suffix)
		require.NoError(t, err, name)

		raw, err := baseline.runnerDocument(jobDocument{
			BaseURL: "http://127.0.0.1:46003", Artifacts: "/work/artifacts",
			// The candidate's directory, which is what every baseline job
			// carries and why the directory alone could not tell them apart.
			WorkDir: candidate.opts.Root,
		})
		require.NoError(t, err, name)

		branch, present := branchOf(t, raw)
		require.True(t, present, name)
		require.Equal(t, "feature/checkout"+suffix, branch, name)
		// An engine command given that name builds its environment's
		// identifier from it in the same way, which internal/cli holds in
		// TestOrchestrator_ABranchNamedOnTheCommandLineIsTheEnvironmentItNames.
		require.Equal(t, baseline.EnvID(), LocalEnvID(candidate.opts.Root, "app", branch),
			"%s: the branch the runner is given addresses the environment the job drives", name)
		require.NotEqual(t, candidate.EnvID(), LocalEnvID(candidate.opts.Root, "app", branch),
			"%s: and not the candidate, whose inbox the link is not in", name)
	}
}

// An orchestrator with no branch sends none rather than an empty name. No
// caller builds one today. A job without a branch is what an older engine
// sends, and the runner then sends the engine no flag.
func TestRunnerDocument_NoBranchSendsNone(t *testing.T) {
	t.Parallel()
	raw, err := (&Orchestrator{}).runnerDocument(jobDocument{Artifacts: "/work/artifacts"})
	require.NoError(t, err)
	_, present := branchOf(t, raw)
	require.False(t, present, "an empty branch is omitted rather than sent as an empty name")
}

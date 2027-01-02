package cli

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
)

// What --branch means to a command that reads an environment.
//
// The browser agent is told the branch of the environment a job drives and
// hands it back on every engine command it sends, the inbox it reads a sign in
// link from above all. That only works if the name resolves here to the same
// environment the engine brought up under it: for the checked out branch,
// where the flag must change nothing, and for the baseline a check brings up
// beside it, whose name no branch in the repository has.
func TestOrchestrator_ABranchNamedOnTheCommandLineIsTheEnvironmentItNames(t *testing.T) {
	dir := t.TempDir()
	writeManifest(t, dir, minimalManifest)
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(cmd.Environ(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.test",
			"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.test")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %s: %s", strings.Join(args, " "), out)
	}
	git("init", "-q", "-b", "feature/checkout")
	git("add", "-A")
	git("-c", "commit.gpgsign=false", "commit", "-qm", "base")

	var out bytes.Buffer
	e := &Env{
		Out: &Output{Out: &out, Err: &out}, Getenv: func(string) string { return "" },
		WorkDir: dir, Clock: clock.NewFake(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)),
	}

	checkedOut, err := orchestrator(e, "", false)
	require.NoError(t, err)
	require.Equal(t, "feature/checkout", checkedOut.Branch())

	named, err := orchestrator(e, "feature/checkout", false)
	require.NoError(t, err)
	require.Equal(t, checkedOut.EnvID(), named.EnvID(),
		"naming the checked out branch reads the environment that omitting it reads")

	for _, baseline := range []string{
		"feature/checkout (side-effect baseline)",
		"feature/checkout (oracle baseline)",
		"feature/checkout (load baseline)",
		// A name a flag parser could mistake for flags is still one name.
		"-x --reveal (side-effect baseline)",
	} {
		o, err := orchestrator(e, baseline, false)
		require.NoError(t, err, baseline)
		require.Equal(t, baseline, o.Branch())
		require.Equal(t, env.LocalEnvID(dir, "standing", baseline), o.EnvID(),
			"%s: the environment the engine brought up under this name", baseline)
		require.NotEqual(t, checkedOut.EnvID(), o.EnvID(),
			"%s: and not the candidate, whose inbox its sign in link is not in", baseline)
	}
}

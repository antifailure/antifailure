package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/testutil/owncomputer"
)

// The tests that run af on a small repository of their own failed in the job of every
// pull request from a fork: af read the job's variables and refused the test's own
// code. This is such a run without Docker.
func TestForkGate_ATestWithItsOwnRepositoryIsNotThePullRequestOfTheJob(t *testing.T) {
	dir := changedRepo(t, map[string]string{"antifailure.yaml": forkManifest("label"), "Dockerfile": "FROM alpine\n",
		"README.md": "one\n"}, map[string]*string{"README.md": to("two\n")})
	event := filepath.Join(t.TempDir(), "event.json")
	require.NoError(t, os.Rename(forkEvent(t, dir, "stranger/shop"), event), "it is no part of the change")
	for name, value := range prEnv(event) {
		t.Setenv(name, value)
	}
	t.Setenv("CI", "true")
	t.Setenv("GITHUB_ACTIONS", "true")
	t.Setenv("DOCKER_HOST", "tcp://127.0.0.1:1")
	afTest := func() (int, string) {
		var out bytes.Buffer
		code := Execute(context.Background(), []string{"test"}, Options{
			Stdout: &out, Stderr: &out, Stdin: strings.NewReader(""), Clock: clock.New(), WorkDir: dir,
		})
		return code, strings.Join(strings.Fields(out.String()), " ")
	}
	code, said := afTest()
	require.NotZero(t, code)
	require.Contains(t, said, "This pull request is from the fork stranger/shop", "the control: the check for forks is on")

	owncomputer.Use(t)
	code, said = afTest()
	require.Zero(t, code, said)
	require.NotContains(t, said, "fork")
	require.Contains(t, said, "this change touches only documentation", "it looked at the change")
}

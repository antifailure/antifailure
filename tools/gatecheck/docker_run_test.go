package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// CI starts its databases with tools/ci/docker-run.sh, over a docker that fails
// as often as a case says and writes down what it was asked.
func TestAnImageThatCouldNotBeFetchedIsFetchedAgain(t *testing.T) {
	t.Parallel()
	script, err := filepath.Abs(filepath.Join("..", "ci", "docker-run.sh"))
	require.NoError(t, err)
	const image = "postgres:17@sha256:abc"
	run := func(failures string, args ...string) (int, []string) {
		dir := t.TempDir()
		asked := filepath.Join(dir, "asked")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "docker"), []byte(`#!/bin/sh
echo "$*" >> "$ASKED"
[ "$1" != pull ] || [ "$(grep -c '^pull' "$ASKED")" -gt "$FAILURES" ]
`), 0o700))
		cmd := exec.Command("bash", append([]string{script}, args...)...)
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "ASKED="+asked, "FAILURES="+failures, "DOCKER_RUN_WAIT=0")
		_ = cmd.Run()
		body, _ := os.ReadFile(asked)
		return cmd.ProcessState.ExitCode(), strings.Fields(strings.ReplaceAll(strings.TrimSpace(string(body)), " ", "_"))
	}
	pull, start := "pull_--quiet_"+image, "run_-d_--name_db_"+image+"_-c_a=b"
	args := []string{"-d", "--name", "db", image, "-c", "a=b"}

	code, asked := run("0", args...)
	require.Zero(t, code)
	require.Equal(t, []string{pull, start}, asked)

	code, asked = run("3", args...)
	require.Zero(t, code)
	require.Equal(t, []string{pull, pull, pull, pull, start}, asked)

	code, asked = run("9", args...)
	require.Equal(t, 1, code, "an image that never comes is an error")
	require.Equal(t, []string{pull, pull, pull, pull}, asked)

	code, asked = run("0", "-d", "postgres:17")
	require.Equal(t, 2, code, "an image without a digest is refused")
	require.Empty(t, asked)
}

// One of the services started without it would be the next job that is red
// without having checked anything.
func TestEveryServiceOfTheEngineTestsIsFetchedWithASecondTry(t *testing.T) {
	t.Parallel()
	body, err := os.ReadFile(filepath.Join("..", "..", ".github", "actions", "engine-services", "action.yml"))
	require.NoError(t, err)
	started := 0
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			continue
		}
		require.NotContains(t, line, "docker run", "start it with tools/ci/docker-run.sh")
		if strings.HasPrefix(line, "tools/ci/docker-run.sh ") {
			started++
		}
	}
	require.Equal(t, 6, started, "the services this file starts")
}

// A workflow starts these files by name. Git keeps whether that is allowed, and a
// computer that was told to ignore it sees nothing wrong until CI is red.
func TestEveryScriptOfCIMayBeStarted(t *testing.T) {
	t.Parallel()
	out, err := exec.Command("git", "ls-files", "-s", filepath.Join("..", "ci")).Output()
	require.NoError(t, err)
	scripts := 0
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasSuffix(line, ".sh") {
			scripts++
			require.True(t, strings.HasPrefix(line, "100755 "), "run git update-index --chmod=+x on it: %s", line)
		}
	}
	require.Greater(t, scripts, 6)
}

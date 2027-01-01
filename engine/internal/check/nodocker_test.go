package check

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// What the docker command and af print when nothing answers, in several versions.
var dockerAway = map[string]string{
	"docker 29":  "failed to connect to the docker API at unix:///var/run/docker.sock; check if the path is correct and if the daemon is running: dial unix /var/run/docker.sock: connect: no such file or directory\n",
	"docker 27":  "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?\n",
	"no rights":  "permission denied while trying to connect to the Docker daemon socket at unix:///var/run/docker.sock: Get \"http://%2Fvar%2Frun%2Fdocker.sock/v1.47/images/json\": dial unix /var/run/docker.sock: connect: permission denied\n",
	"af":         "Error: Docker could not be reached at unix:///var/run/docker.sock.\n  Next: start Docker\n",
	"af, folded": "Error: db.docker: list golden images: failed to connect to the docker\n       API at unix:///var/run/docker.sock; check if the path is correct\n",
	"af, with a code": "AF-RUN-002 Docker could not be reached at\n           unix:///var/run/docker.sock.\n" +
		"  Next: Start Docker, then run the\n        command again.\n  More: https://antifailure.dev/docs/errors/AF-RUN-002\n",
	"docker run": "docker: Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?\nSee 'docker run --help'.\n",
	"through make": "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?\n" +
		"make[1]: *** [Makefile:3: images] Error 1\nmake: *** [Makefile:9: test] Error 2\n",
	"through yarn": "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?\n" +
		"error Command failed with exit code 1.\ninfo Visit https://yarnpkg.com/en/docs/cli/run for documentation about this command.\n",
	"through pnpm": "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?\n" +
		"\u2009ELIFECYCLE\u2009 Command failed with exit code 1.\n",
	"through npm": "> test\n> docker compose run tests\n\nCannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?\n" +
		"npm error Lifecycle script `test` failed with error:\nnpm error code 1\n",
}

// prints is a check that prints output and ends with status.
func prints(t *testing.T, output string, status, expect int) Spec {
	t.Helper()
	file := filepath.Join(t.TempDir(), "output")
	require.NoError(t, os.WriteFile(file, []byte(output), 0o600))
	return shellSpec("images", fmt.Sprintf("cat '%s'; exit %d", file, status), expect, time.Minute)
}

// withDocker is a runner whose engine finds Docker down, or answering.
func withDocker(t *testing.T, down bool) *Runner {
	t.Helper()
	r := runner(t)
	r.DockerDown = func(context.Context) bool { return down }
	return r
}

// A command that needs Docker while the engine cannot reach Docker either has said
// nothing about the change, whatever status it ends with.
func TestCheck_ACommandThatCannotReachDockerCouldNotRun(t *testing.T) {
	for name, output := range dockerAway {
		for _, status := range []int{1, 5} {
			res := one(t, withDocker(t, true), prints(t, output, status, 0))
			require.Equal(t, VerdictBlocked, res.Verdict, "%s, exit %d", name, status)
			require.Equal(t, "it needs Docker, and Docker could not be reached", res.Detail,
				"the same words for each, so that several read as one cause")
			require.Equal(t, status, res.ExitCode)
			require.NotEmpty(t, res.Output, "the command's own message is kept")
		}
	}
}

// The same words are a failure when Docker answered the engine, and when nobody
// asked it. A change can break the address that its own check uses.
func TestCheck_ItsOwnWordsAboutDockerDoNotExcuseACommand(t *testing.T) {
	for name, output := range dockerAway {
		for _, r := range []*Runner{withDocker(t, false), runner(t)} {
			res := one(t, r, prints(t, output, 1, 0))
			require.Equal(t, VerdictFail, res.Verdict, name)
			require.Contains(t, res.Detail, "exited 1, expected 0")
		}
	}
}

// A check that is meant to exit 1 would otherwise pass because Docker is away.
func TestCheck_AnExpectedStatusIsNoPassWithoutDocker(t *testing.T) {
	res := one(t, withDocker(t, true), prints(t, dockerAway["docker 29"], 1, 1))
	require.Equal(t, VerdictBlocked, res.Verdict)
}

// Docker being down does not excuse every failure. A suite that names a failing
// test did run, a command that exits zero found its own way, and a command that
// goes on after the message stopped for another reason.
func TestCheck_AFailureThatOnlyMentionsDockerStaysAFailure(t *testing.T) {
	says := dockerAway["docker 27"]
	suite := one(t, withDocker(t, true), prints(t, "--- FAIL: TestUpload (0.01s)\n    a_test.go:9: "+says, 1, 0))
	require.Equal(t, VerdictFail, suite.Verdict)

	ok := one(t, withDocker(t, true), prints(t, says+"skipping the images\n", 0, 0))
	require.Equal(t, VerdictPass, ok.Verdict)

	lint := one(t, withDocker(t, true), prints(t, says+strings.Repeat("src/a.ts: error\n", 40), 1, 0))
	require.Equal(t, VerdictFail, lint.Verdict)
}

// A check can ask Docker, go on without it and then find a real error, and the
// tool that finds it is often one whose failures af does not know by name.
func TestCheck_AnErrorAfterTheDockerMessageIsAFailureOfTheChange(t *testing.T) {
	for name, found := range map[string]string{
		"one line":                 "src/a.ts: error\n",
		"tsc":                      "src/a.ts(3,7): error TS2322: Type 'string' is not assignable to type 'number'.\n",
		"eslint":                   "\n/app/src/a.ts\n  3:7  error  'x' is never used  no-unused-vars\n\n✖ 1 problem (1 error, 0 warnings)\n",
		"mocha":                    "\n\n  cart\n    1) adds\n\n  0 passing (4ms)\n  1 failing\n",
		"indented":                 "  3:7  error  'x' is never used\n",
		"and then npm":             "src/a.ts: error\nnpm error Lifecycle script `lint` failed with error:\nnpm error code 1\n",
		"and then make":            "src/a.ts: error\nmake: *** [Makefile:3: lint] Error 1\n",
		"between two npm messages": "npm error code 1\nsrc/a.ts: error\nnpm error code 1\n",
	} {
		for _, version := range []string{"docker 29", "docker 27", "af", "af, folded"} {
			res := one(t, withDocker(t, true), prints(t, dockerAway[version]+found, 1, 0))
			require.Equal(t, VerdictFail, res.Verdict, "%s after %s", name, version)
			require.Contains(t, res.Detail, "exited 1, expected 0")
		}
	}
}

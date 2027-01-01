package cli

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

// A command can print whatever it likes, and a change can break the address that
// its own check looks for Docker at. So its words excuse a failure only when af
// asked Docker itself and nothing answered.
//
// Not parallel: DOCKER_HOST and the seal are the process's own.
func TestCI_ACheckIsExcusedByDockerOnlyWhenAFCannotReachItEither(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the check is a shell script")
	}
	airgap.Seal("this is a test")
	t.Cleanup(airgap.Reset)
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Api-Version", "1.47")
		_, _ = w.Write([]byte("OK"))
	}))
	t.Cleanup(daemon.Close)

	const script = `echo "FAIL integration (setup)"; echo "Cannot connect to the Docker daemon at unix:///wrong.sock. Is the docker daemon running?" >&2; exit 1`
	manifest := fmt.Sprintf("version: 1\nname: demo\nchecks:\n  - name: integration\n    command: /bin/sh\n    args: [\"-c\", %q]\n"+
		"policy:\n  check_failed: fail\n", script)

	const (
		noTasks = "  workflows_unverified: warn\n"
		allowed = "  unevaluated: warn\n"
		blocked = "it needs Docker, and Docker could not be reached"
		nowhere = "tcp://127.0.0.1:1"
	)

	for _, c := range []struct {
		name, host, policy string
		exit               int
		says               string
	}{
		{"Docker answers", "tcp://" + strings.TrimPrefix(daemon.URL, "http://"), noTasks, 8, "1 check failed."},
		{"Docker is down", nowhere, noTasks, 9, blocked},
		{"Docker is down and the policy allows it", nowhere, noTasks + allowed, 0, "Check `integration` could not be run. " + blocked},
		{"Docker is down and nothing else was checked", nowhere, allowed, 9, "No check could be run"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("DOCKER_HOST", c.host)
			dir := t.TempDir()
			require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(manifest+c.policy), 0o600))
			for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"},
				{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "x"}} {
				out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
				require.NoError(t, err, string(out))
			}
			md := filepath.Join(t.TempDir(), "report.md")
			var printed bytes.Buffer
			code := Execute(t.Context(), []string{"ci", "--timeout", "3m", "--report", md}, Options{
				Stdout: &printed, Stderr: &printed, Stdin: strings.NewReader(""),
				Getenv: func(string) string { return "" }, Clock: clock.New(), WorkDir: dir,
			})
			body, err := os.ReadFile(md)
			require.NoError(t, err, "no report was written: %s", printed.String())
			require.Contains(t, string(body), c.says)
			require.EqualValues(t, c.exit, code, printed.String())
			if c.exit != 8 {
				require.NotContains(t, string(body), "check failed")
				require.NotContains(t, string(body), "Antifailure: Ready to merge")
			}
		})
	}
}

package cli

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/airgap"
)

// Air gapped, so that this test asks nobody. It is also the promise to keep: a
// run that could not look says so, and that is neither a pass nor a failure.
//
// Not parallel: the seal is one switch for the whole process.
func TestVulnerablePackages_AnAirGappedRunIsNoPassAndNoFailure(t *testing.T) {
	airgap.Seal("this is a test")
	t.Cleanup(airgap.Reset)
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module m\ngo 1.26\nrequire example.com/x v1.0.0\n"), 0o600))
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "x"}} {
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	e := &Env{WorkDir: dir, Clock: clock.New(), Getenv: func(string) string { return "" }}
	run := report.Run{Workflows: []report.Workflow{{Verdict: report.VerdictPass}}}
	require.Equal(t, report.VerdictPass, run.Verdict())

	run.Findings = vulnerablePackageFindings(t.Context(), e, report.Policy{}, &run)
	require.Len(t, run.Findings, 1)
	require.Equal(t, "security.supply_chain.known_vuln_not_checked", run.Findings[0].Rule)
	require.Contains(t, run.Findings[0].Detail, "air gapped")
	require.Equal(t, report.VerdictWarn, run.Verdict())
	require.NoError(t, ciExit(run))
}

// The search is worth nothing when af ci does not ask for it, on every way out:
// a project with only checks returns early, and so does one that cannot start.
//
// Not parallel: the seal is one switch for the whole process.
func TestVulnerablePackages_AreInTheReportOfAFCI(t *testing.T) {
	airgap.Seal("this is a test")
	t.Cleanup(airgap.Reset)
	for name, files := range map[string]map[string]string{
		"only checks": {"antifailure.yaml": "version: 1\nname: demo\nchecks:\n  - name: ok\n    command: git\n    args: [\"--version\"]\n"},
		"an environment that cannot start": {
			"Dockerfile":       "FROM scratch\nCOPY not-there /\n",
			"antifailure.yaml": "version: 1\nname: demo\nservices:\n  - name: web\n    path: .\n    port: 3000\n",
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			files["go.mod"] = "module m\ngo 1.26\nrequire example.com/x v1.0.0\n"
			for file, body := range files {
				require.NoError(t, os.WriteFile(filepath.Join(dir, file), []byte(body), 0o600))
			}
			for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"},
				{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false", "commit", "-q", "-m", "x"}} {
				out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
				require.NoError(t, err, string(out))
			}
			md := filepath.Join(t.TempDir(), "report.md")
			var printed bytes.Buffer
			Execute(t.Context(), []string{"ci", "--timeout", "3m", "--report", md}, Options{
				Stdout: &printed, Stderr: &printed, Stdin: strings.NewReader(""),
				Getenv: func(string) string { return "" }, Clock: clock.New(), WorkDir: dir,
			})
			body, err := os.ReadFile(md)
			require.NoError(t, err, "no report was written: %s", printed.String())
			require.Contains(t, string(body), "security.supply_chain.known_vuln_not_checked")
		})
	}
}

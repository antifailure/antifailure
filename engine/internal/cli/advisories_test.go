package cli

import (
	"bytes"
	"context"
	"encoding/json"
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

// The local main branch can lag behind the base GitHub named. No lookup
// is needed for a loose requirement, so the comparison runs offline.
func TestVulnerablePackagesUseThePullRequestBase(t *testing.T) {
	t.Parallel()
	dir := changedRepo(t, map[string]string{"requirements.txt": "old>=1\n"}, map[string]*string{"requirements.txt": to("old>=2\n")})
	env := prosePR(t, dir, gitOut(t, dir, "rev-parse", "HEAD"))
	e := &Env{WorkDir: dir, Clock: clock.New(), Getenv: func(k string) string { return env[k] }}
	run := report.Run{}
	require.Empty(t, vulnerablePackageFindings(t.Context(), e, report.Policy{}, &run))
	require.Contains(t, strings.Join(run.Notes, " "), "here before this change")
}

// One tracked ecosystem means exactly one refused lookup. Counting the
// requests catches duplicate work even if the report drops a duplicate.
func TestVulnerablePackagesOncePerCommand(t *testing.T) {
	const manifest = "version: 1\nname: shop\nchecks:\n  - name: unit\n    command: \"true\"\n    inputs: [\"*.js\"]\n"
	for _, command := range []string{"ci", "test"} {
		for _, path := range []string{"checks", "fork", "invalid", "prose", "startup"} {
			t.Run(command+"/"+path, func(t *testing.T) {
				airgap.Reset()
				airgap.Seal("test")
				t.Cleanup(airgap.Reset)
				files := map[string]string{"antifailure.yaml": manifest, "go.mod": "module m\ngo 1.26\nrequire example.com/x v1.0.0\n", "lib.js": "x\n", "README.md": "# r\n"}
				changes := map[string]*string{"lib.js": to("y\n")}
				switch path {
				case "invalid":
					changes["antifailure.yaml"] = to(manifest + "nonsense: 1\n")
				case "prose":
					changes = map[string]*string{"README.md": to("# s\n")}
				case "startup":
					files["Dockerfile"] = "FROM scratch\nCOPY not-there /\n"
					files["antifailure.yaml"] = "version: 1\nname: demo\nservices:\n  - name: web\n    path: .\n    port: 3000\n"
				}
				dir := changedRepo(t, files, changes)
				env := map[string]string{}
				switch path {
				case "fork":
					env = prEnv(forkEvent(t, dir, "stranger/shop"))
				case "prose":
					env = prosePR(t, dir, gitOut(t, dir, "rev-parse", "main"))
				}
				env["PATH"] = os.Getenv("PATH")
				output := filepath.Join(t.TempDir(), "report.json")
				args := []string{"test", "-o", "json"}
				if command == "ci" {
					args = []string{"ci", "--report-json", output}
				}
				var stdout, stderr bytes.Buffer
				o := Options{Stdout: &stdout, Stderr: &stderr, Stdin: strings.NewReader(""), Getenv: func(k string) string { return env[k] }, Clock: clock.New(), WorkDir: dir}
				if path == "startup" {
					// af test leaves what it started for a person to look at.
					t.Cleanup(func() { Execute(context.Background(), []string{"down"}, o) })
				}
				Execute(t.Context(), args, o)
				calls := 0
				for _, a := range airgap.Refusals() {
					if a.Site == airgap.SiteAdvisories {
						calls++
					}
				}
				require.Equal(t, 1, calls, "database requests")
				raw := stdout.Bytes()
				if command == "ci" {
					var err error
					raw, err = os.ReadFile(output)
					require.NoError(t, err)
				}
				var doc struct {
					Findings []findingJSON
					Phases   []struct{ Phase string }
				}
				require.NoError(t, json.Unmarshal(raw, &doc))
				found, phases := 0, 0
				for _, f := range doc.Findings {
					if f.Rule == "security.supply_chain.known_vuln_not_checked" {
						found++
					}
				}
				require.Equal(t, 1, found, "reported findings")
				for _, p := range doc.Phases {
					if p.Phase == "vulnerable-packages" {
						phases++
					}
				}
				if path == "checks" || path == "startup" {
					require.Equal(t, 1, phases, "recorded phases")
				}
			})
		}
	}
}

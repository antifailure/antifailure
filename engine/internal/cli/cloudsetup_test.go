package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/report"
)

const setupTable = "resource \"aws_dynamodb_table\" \"sessions\" {\n  name     = \"sessions\"\n  hash_key = \"id\"\n}\n"

// Every way a run can go must look at the setup files, once.
func TestCloudSetupOncePerCommand(t *testing.T) {
	const manifest = "version: 1\nname: shop\nchecks:\n  - name: unit\n    command: \"true\"\n    inputs: [\"*.js\"]\n"
	for _, command := range []string{"ci", "test"} {
		for _, path := range []string{"checks", "fork", "invalid"} {
			t.Run(command+"/"+path, func(t *testing.T) {
				changes := map[string]*string{"infra/main.tf": to("# empty\n")}
				if path == "invalid" {
					changes["antifailure.yaml"] = to(manifest + "nonsense: 1\n")
				}
				dir := changedRepo(t, map[string]string{"antifailure.yaml": manifest, "lib.js": "x\n", "infra/main.tf": setupTable}, changes)
				env := map[string]string{}
				if path == "fork" {
					env = prEnv(forkEvent(t, dir, "stranger/shop"))
				}
				env["PATH"] = os.Getenv("PATH")
				output := filepath.Join(t.TempDir(), "report.json")
				args := []string{"test", "-o", "json"}
				if command == "ci" {
					args = []string{"ci", "--report-json", output}
				}
				var stdout, stderr bytes.Buffer
				code := Execute(t.Context(), args, Options{Stdout: &stdout, Stderr: &stderr, Stdin: strings.NewReader(""),
					Getenv: func(k string) string { return env[k] }, Clock: clock.New(), WorkDir: dir})
				require.NotZero(t, code)
				raw := stdout.Bytes()
				if command == "ci" {
					var err error
					raw, err = os.ReadFile(output)
					require.NoError(t, err, stderr.String())
				}
				var doc struct{ Findings []findingJSON }
				require.NoError(t, json.Unmarshal(raw, &doc))
				found := 0
				for _, f := range doc.Findings {
					if f.Rule == "security.cloud_setup.data_loss" {
						found++
						require.Equal(t, "fail", string(f.Level))
					}
				}
				require.Equal(t, 1, found, string(raw))
			})
		}
	}
}

// A run that could not compare must not look like one that found nothing.
func TestCloudSetupSaysWhenItCouldNotCompare(t *testing.T) {
	dir := changedRepo(t, map[string]string{"infra/main.tf": setupTable}, map[string]*string{"infra/main.tf": to("# empty\n")})
	event := filepath.Join(t.TempDir(), "event.json")
	require.NoError(t, os.WriteFile(event, []byte("not json"), 0o600))
	env := map[string]string{"GITHUB_EVENT_NAME": "pull_request", "GITHUB_EVENT_PATH": event}
	e := &Env{WorkDir: dir, Clock: clock.New(), Getenv: func(k string) string { return env[k] }}
	run := report.Run{}
	require.Empty(t, cloudSetupFindings(t.Context(), e, report.Policy{}, &run, "HEAD"))
	require.Contains(t, strings.Join(run.Notes, " "), "the look at the cloud setup files did not finish: ")
}

// The target branch moved after GitHub recorded the base, and the checkout is the
// change merged into the new tip. What others merged is not a part of this change.
func TestBaseWhenTheTargetBranchMoved(t *testing.T) {
	accepted := "allow:\n  - id: GHSA-aaaa-bbbb-cccc\n    package: old\n    expires: " + time.Now().AddDate(0, 0, 9).Format(time.DateOnly) + "\n    reason: no fix yet\n"
	for _, shallow := range []bool{false, true} {
		t.Run(map[bool]string{false: "whole history", true: "two commits"}[shallow], func(t *testing.T) {
			origin := changedRepo(t, map[string]string{"infra/main.tf": setupTable, "lib.js": "x\n"}, map[string]*string{"lib.js": to("y\n")})
			git := func(dir string, args ...string) { t.Helper(); gitOut(t, dir, args...) }
			recorded := gitOut(t, origin, "rev-parse", "main")
			// Somebody else removes the table and accepts an advisory, on main.
			git(origin, "checkout", "-q", "main")
			require.NoError(t, os.WriteFile(filepath.Join(origin, "infra/main.tf"), []byte("# empty\n"), 0o600))
			require.NoError(t, os.WriteFile(filepath.Join(origin, "antifailure-advisories.yaml"), []byte(accepted), 0o600))
			git(origin, "add", "-A")
			git(origin, "commit", "-qm", "somebody else")
			git(origin, "checkout", "-q", "--detach", "main")
			git(origin, "merge", "-q", "--no-ff", "-m", "merge", "attack")
			git(origin, "branch", "merged")

			dir := filepath.Join(t.TempDir(), "checkout")
			clone := []string{"clone", "-q", "--branch", "merged"}
			if shallow {
				clone = append(clone, "--depth", "2")
			}
			git(origin, append(clone, "file://"+filepath.ToSlash(origin), dir)...)
			// A clone with one branch lacks the target. Our workflows name it.
			git(dir, "update-ref", "refs/remotes/origin/main", "HEAD^1")

			env := prosePR(t, dir, recorded)
			e := &Env{WorkDir: dir, Clock: clock.New(), Getenv: func(k string) string { return env[k] }}
			run := report.Run{}
			require.Empty(t, cloudSetupFindings(t.Context(), e, report.Policy{}, &run, "HEAD"))
			for _, f := range vulnerablePackageFindings(t.Context(), e, report.Policy{}, &run) {
				require.NotContains(t, f.Title, "accepts a known vulnerability")
			}
			require.NotContains(t, strings.Join(run.Notes, " "), "did not finish")
		})
	}
}

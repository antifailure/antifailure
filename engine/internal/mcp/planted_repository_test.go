package mcp

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/projectgit/plantedrepo"
)

// The server is started in a folder of a clone that looks like a repository of
// its own to git. The tools speak about the clone, over the real transport.
func TestServe_APlantedRepositoryNeitherRunsNorAnswers(t *testing.T) {
	r := plantedrepo.New(t, map[string]string{
		"antifailure.yaml": "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n"})
	out, logs := &bytes.Buffer{}, &bytes.Buffer{}
	call := func(id, tool, args string) string {
		return `{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call","params":{"name":"` + tool +
			`","arguments":{"project_id":"shop"` + args + `}}}` + "\n"
	}
	require.NoError(t, Serve(context.Background(), Config{
		WorkDir: r.App, Out: out, Log: logs, Version: "test", Getenv: func(string) string { return "" }, RefuseFork: noFork,
		In: bytes.NewBufferString(initFrame + "\n" + call("2", "teardown_environment", `,"branch":"planted"`) +
			call("3", "plan_checks_for_change", `,"base":"HEAD^"`) + call("4", "describe_environment", "") +
			call("5", "read_security_findings", "")),
	}))
	require.Contains(t, out.String(), "that branch's environment", out.String())
	require.Contains(t, out.String(), "app/config", "the change of the clone, which the planted one does not have: %s", out.String())
	r.NothingRan()

	branch, err := currentBranch(r.App)
	require.NoError(t, err)
	require.Equal(t, "main", branch)
	at := checkedOut(context.Background(), r.App)
	require.Equal(t, r.Commit, at.Commit)
	require.Equal(t, "app/", at.prefix)
	require.False(t, at.Edited)
	require.False(t, at.readFrom(context.Background(), r.App, map[string]string{
		"antifailure.yaml": "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n"}).Edited)
	require.True(t, at.readFrom(context.Background(), r.App, map[string]string{"antifailure.yaml": "other"}).Edited)
	plantedrepo.Write(t, r.Top+"/README.md", "new\n")
	require.Equal(t, []string{"README.md"}, checkedOut(context.Background(), r.App).Files)
	r.NothingRan()
}

// The folder is typed in another case than it has on the disk. The files a run
// read there are still those of the commit.
func TestCheckedOut_AFolderTypedInAnotherCaseIsTheSameProject(t *testing.T) {
	top := filepath.Join(t.TempDir(), "Shop")
	plantedrepo.Git(t, filepath.Dir(top), "init", "-q", "-b", "main", top)
	plantedrepo.Write(t, filepath.Join(top, "App", "antifailure.yaml"), "name: shop\n")
	plantedrepo.Git(t, top, "add", "-A")
	plantedrepo.Git(t, top, "commit", "-qm", "first")
	typed := plantedrepo.InAnotherCase(t, filepath.Join(top, "App"))
	at := checkedOut(context.Background(), typed)
	require.Equal(t, "App/", at.prefix)
	at = at.readFrom(context.Background(), typed, map[string]string{"antifailure.yaml": "name: shop\n"})
	require.False(t, at.Edited, "%v", at.Files)
}

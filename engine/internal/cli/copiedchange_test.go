package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestCopiedJourneyChange(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(body), 0600))
	}
	m := orderCopy().m
	m.Services = []schema.Service{{Name: "web", Path: ".", Kind: schema.ServiceWeb}, {Name: "other", Path: "other"}}
	m.Load = &schema.Load{}
	opts := CheckOptions{Scope: "change", Attempts: 1}
	plan, err := decisionPlan(m, opts)
	require.NoError(t, err)
	_, err = selectedAdapter(m, plan)
	require.Error(t, err)
	reject := func() {
		t.Helper()
		_, _, err := copiedChange(t.Context(), root, m)
		require.ErrorContains(t, err, "unverified")
	}
	reject()
	gitOut(t, root, "init", "-b", "main")
	write("app.py", "print(1)\n")
	gitOut(t, root, "add", "app.py")
	gitOut(t, root, "commit", "-m", "baseline")
	reject()
	gitOut(t, root, "mv", "app.py", "renamed.py")
	_, _, err = copiedChange(t.Context(), root, m)
	require.NoError(t, err)
	gitOut(t, root, "mv", "renamed.py", "app.py")
	write("README.md", "order\n")
	reject()
	require.NoError(t, os.Remove(filepath.Join(root, "README.md")))
	require.NoError(t, os.Mkdir(filepath.Join(root, "other"), 0700))
	write("other/file.py", "print(1)\n")
	reject()
	write("app.py", "print(2)\n")
	reject()
	require.NoError(t, os.Remove(filepath.Join(root, "other/file.py")))
	id := func() string {
		t.Helper()
		key, _, err := copiedChange(t.Context(), root, m)
		require.NoError(t, err)
		return key
	}
	plan.pathChange = id()
	name, err := selectedAdapter(m, plan)
	require.NoError(t, err)
	require.Equal(t, "order-bank", name)
	require.Equal(t, "change", plan.Scope)
	require.Equal(t, []string{"order-submit", "order-bank", "order-count", "order-delivery"}, plan.Only)
	require.Equal(t, plan.pathChange, id())
	write("app.py", "print(3)\n")
	require.NotEqual(t, plan.pathChange, id())
	write("app.py", "print(2)\n")
	gitOut(t, root, "commit", "--allow-empty", "-m", "new baseline")
	require.NotEqual(t, plan.pathChange, id())
	m.Load.Enabled = true
	reject()
	m.Load.Enabled = false
	m.Services[1].Path = "."
	reject()
}

func TestCopiedJourneyRequiresSameChangeBeforeStartup(t *testing.T) {
	m := orderCopy().m
	opts := CheckOptions{Scope: "change", Attempts: 1}
	plan, err := decisionPlan(m, opts)
	require.NoError(t, err)
	plan.pathChange = pathID("current")
	saved := journeyFile{Format: copiedFormat, Check: pathID("order-bank"), Scope: pathID(opts.Scope),
		Path: check.CompletedPath{Actions: []string{"submit"}, Observations: []string{pathID("start"), pathID("end")}, Verdict: check.VerdictPass},
		Copy: &copyEvidence{Attempts: 1, Setup: setupID(m), Anchor: pathID("anchor"), Browser: []string{"task " + pathID("order-submit") + " attempt 1", "done expectation-met"},
			copyResult: copyResult{Decisions: pathID("decisions"), Verdict: check.VerdictPass}}}
	require.True(t, saved.validCopy(m, opts, "order-bank"))
	for _, key := range []string{"", pathID("different")} {
		saved.Copy.Change = key
		file := filepath.Join(t.TempDir(), "one")
		require.NoError(t, writeDecisionFile(file, saved))
		target := &journeyTarget{fakeCopy: orderCopy()}
		err := replayCopiedJourney(t.Context(), checkEnv(t, &bytes.Buffer{}), target, m, plan, opts, "order-bank", file)
		require.ErrorContains(t, err, "unverified")
		require.False(t, target.didIt("up"))
	}
}

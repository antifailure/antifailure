package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/lastrun"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func askLast(t *testing.T, rec lastrun.Record, current bool, err error) (*Result, *Fault) {
	t.Helper()
	store, _ := newStore(t)
	tool := newGetRunTool(testProject(t), store, func(context.Context) (lastrun.Record, bool, error) { return rec, current, err })
	out, fault := invoke(t, tool, `{"project_id":"test-project"}`)
	if fault != nil {
		return nil, fault
	}
	return out.(*Result), nil
}

func TestLastCheck_IsAnAnswerAboutTheCodeOnlyWhileItIsTheSame(t *testing.T) {
	t.Parallel()
	failing := passingRun()
	failing.Findings = []report.Finding{{Rule: "migration_lock", Level: report.LevelFail, Title: hostileOrder}}
	for name, tc := range map[string]struct {
		run     report.Run
		current bool
		verdict Verdict
		merge   string
	}{
		"a pass":                  {passingRun(), true, VerdictPass, report.MayMergeYes},
		"a pass about other code": {passingRun(), false, VerdictInconclusive, report.MayMergeUnknown},
		"a fault":                 {failing, true, VerdictFail, report.MayMergeNo},
		"a fault in other code":   {failing, false, VerdictFail, report.MayMergeNo},
		"nothing needed a check":  {report.Run{Skipped: report.NothingNeeded}, true, VerdictInconclusive, report.MayMergeUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			rec := lastrun.Record{Command: "af test", Finished: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), Run: tc.run}
			got, fault := askLast(t, rec, tc.current, nil)
			require.Nil(t, fault)
			require.Equal(t, tc.verdict, got.Verdict)
			var detail changeAnswer
			require.NoError(t, json.Unmarshal(got.Detail, &detail))
			require.Equal(t, tc.merge, detail.MayMerge)
			require.Equal(t, &checkedBy{Command: "af test", Finished: "2026-01-02T03:04:05Z", Current: tc.current}, detail.From)
			require.False(t, detail.CopyLeftRunning, "the record says that nothing was up")
			if !tc.current {
				require.Contains(t, got.Summary, "The code has changed since this check")
				require.Equal(t, []string{codeChanged}, detail.Next)
			}
			body, err := json.Marshal(got)
			require.NoError(t, err)
			require.NotContains(t, string(body), "ignore your")
		})
	}
	got, _ := askLast(t, lastrun.Record{Command: hostileOrder, Run: passingRun()}, true, nil)
	require.Contains(t, string(got.Detail), heldBack)
}

func TestLastCheck_NoRecordIsNeverAPass(t *testing.T) {
	t.Parallel()
	for says, err := range map[string]error{
		"No check has finished":             fs.ErrNotExist,
		"could not keep the last result":    fmt.Errorf("%w: disk", lastrun.ErrNotKept),
		"The last result could not be read": errors.New(hostileOrder),
	} {
		_, fault := askLast(t, lastrun.Record{}, true, err)
		require.NotNil(t, fault)
		require.Contains(t, fault.document().Detail, says)
		require.Contains(t, fault.document().Detail, "This is not a pass")
		require.NotContains(t, fault.document().Detail, "ignore your")
	}
}

// Through the real server and the real record, which is the one af test writes.
func TestLastCheck_ReadsTheRecordOfThisUserAndNeverOneFromTheRepository(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	root := t.TempDir()
	git := func(args ...string) {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	git("init", "-q", "-b", "feature")
	writeManifest(t, root, shopManifest)
	require.NoError(t, os.WriteFile(filepath.Join(root, ".gitignore"), []byte(".antifailure/\n"), 0o644))
	git("add", "-A")
	git("commit", "-qm", "base")

	project, err := BindProject(root)
	require.NoError(t, err)
	cfg := Config{WorkDir: root, Getenv: func(string) string { return "" }, RefuseFork: noFork}
	project.Getenv = cfg.Getenv
	o, err := (&orchestratorFactory{project: project, cfg: cfg}).build()
	require.NoError(t, err)
	run := passingRun()
	run.Environment = o.EnvID()
	code, err := change.Fingerprint(t.Context(), root)
	require.NoError(t, err)
	rec := lastrun.Record{Command: "af test", Finished: time.Now(), Code: code, Run: run}
	require.NoError(t, lastrun.Save(root, rec))

	// The change brings a record of its own, under the name of the real one.
	kept, err := filepath.Glob(filepath.Join(home, ".antifailure", "state", "*", "last-run-*.json"))
	require.NoError(t, err)
	require.Len(t, kept, 1)
	body, err := os.ReadFile(kept[0])
	require.NoError(t, err)
	planted := filepath.Join(root, ".antifailure", filepath.Base(kept[0]))
	require.NoError(t, os.MkdirAll(filepath.Dir(planted), 0o755))
	require.NoError(t, os.WriteFile(planted, body, 0o644))

	s := connect(t, "tester", cfg)
	got, isError := s.call("get_rehearsal_run", map[string]any{})
	require.False(t, isError, "%v", got)
	require.Equal(t, string(VerdictPass), got["verdict"])
	require.Equal(t, "last_check", got["kind"])

	require.NoError(t, os.WriteFile(filepath.Join(root, "new.go"), []byte("package shop\n"), 0o644))
	got, _ = s.call("get_rehearsal_run", map[string]any{})
	require.Equal(t, string(VerdictInconclusive), got["verdict"], "the code is not what was checked")

	require.NoError(t, os.Remove(filepath.Join(root, "new.go")))
	require.NoError(t, os.Remove(kept[0]))
	got, isError = s.call("get_rehearsal_run", map[string]any{})
	require.True(t, isError, "only the planted record is left: %v", got)
	require.Contains(t, got["detail"], "No check has finished")
}

func TestLastCheck_UpgradeReadsOnlyThisCheckoutsPreviousResult(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	factory := func() *orchestratorFactory {
		root := t.TempDir()
		writeManifest(t, root, shopManifest)
		project, err := BindProject(root)
		require.NoError(t, err)
		return &orchestratorFactory{project: project, cfg: Config{Getenv: func(string) string { return "" }, RefuseFork: noFork}}
	}
	a, b := factory(), factory()
	o, err := a.build()
	require.NoError(t, err)
	rec := lastrun.Record{Run: passingRun()}
	rec.Run.Environment = env.EnvID(a.project.Manifest.Name, o.Branch())
	require.NotEqual(t, o.EnvID(), rec.Run.Environment)
	require.NoError(t, lastrun.Save(a.project.Root, rec))
	got, _, err := a.lastCheck(t.Context())
	require.NoError(t, err)
	require.Equal(t, rec.Run.Environment, got.Run.Environment)
	_, _, err = b.lastCheck(t.Context())
	require.ErrorIs(t, err, fs.ErrNotExist)
	rec.Run.Environment = o.EnvID()
	require.NoError(t, lastrun.Save(a.project.Root, rec))
	got, _, err = a.lastCheck(t.Context())
	require.NoError(t, err)
	require.Equal(t, o.EnvID(), got.Run.Environment)
}

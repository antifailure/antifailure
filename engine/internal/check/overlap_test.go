package check

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestRequiredOverlap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket fixture")
	}
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("needs python3")
	}
	root := t.TempDir()
	// The application always claims success and overlap. Only the independent
	// probe varies, including a lost observation on the final fresh copy.
	const script = `import json,os,socket,sys
path=sys.argv[2:]
marker="simulate-contention"
history=[dict(facts=["synthetic","ready",marker],readyActors=[dict(actor=i,permitted=True) for i in [2,1]])]
for i,action in enumerate(path):
    if action=="inspect-views":
        rows=2 if os.path.exists("broken") else 1
        history.append(dict(facts=[marker,"committed"],state=dict(rows=rows,owner=history[1]["state"]["actor"])))
    else:
        history.append(dict(facts=[marker,"accepted" if not i else "rejected"],state=dict(actor=int(action.split("-")[1]))))
if len(path)>=2 and (len(path)<3 or not os.path.exists("skip")):
    with socket.socket(socket.AF_UNIX) as probe:
        probe.connect(os.environ["AF_OVERLAP_PROBE"])
        assert not probe.recv(1)
for step in history: step["overlap"]=True
print(json.dumps(history))
`
	require.NoError(t, os.WriteFile(filepath.Join(root, "app.py"), []byte(script), 0600))
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("AF_OVERLAP_PGDIR", root)
	require.NoError(t, os.Chmod(root, 0700))
	runner := Runner{Root: root}
	spec := Spec{Name: "compete", Command: "python3", Args: []string{"app.py", requireOverlap, "--af-journey-v1"}, Timeout: time.Minute}
	for _, tc := range []struct {
		answer, want, why string
		skip              bool
	}{
		{"wait", VerdictPass, "observed with a lock wait", false},
		{"both", VerdictPass, "observed", false},
		{"one", VerdictBlocked, "not observed", false},
		{"private", VerdictBlocked, "unavailable", false},
		{"wait", VerdictBlocked, "unavailable", true},
	} {
		require.NoError(t, os.WriteFile(filepath.Join(root, "psql"), []byte("#!/bin/sh\necho "+tc.answer+"\n"), 0700))
		if tc.skip {
			require.NoError(t, os.WriteFile(filepath.Join(root, "skip"), nil, 0600))
		}
		got := runner.Run(t.Context(), []Spec{spec})[0]
		require.Equal(t, tc.want, got.Verdict, "%+v", got)
		if tc.want == VerdictPass {
			require.Equal(t, 2, got.Journey.Completed)
		} else {
			require.Equal(t, 2, got.Journey.Interrupted)
		}
		count := 0
		for _, step := range got.Timeline {
			require.NotContains(t, step.Why, "private")
			if strings.Contains(step.Why, "Required PostgreSQL overlap "+tc.why) {
				count++
			}
		}
		require.GreaterOrEqual(t, count, 2)
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "broken"), nil, 0600))
	for _, skip := range []bool{true, false} {
		if !skip {
			require.NoError(t, os.Remove(filepath.Join(root, "skip")))
		}
		for _, number := range []int{1, 2} {
			save := &PathSelection{Number: number}
			runner.journey(t.Context(), spec, Plan{Path: save})
			require.NotNil(t, save.Saved)
			require.Equal(t, VerdictFail, save.Saved.Verdict)
			replay := &PathSelection{Expected: save.Saved}
			got := runner.journey(t.Context(), spec, Plan{Path: replay})
			require.Equal(t, VerdictFail, got.Verdict)
			require.Equal(t, 4, got.Journey.Started)
			require.Equal(t, !skip, replay.Matched)
			if skip {
				require.Contains(t, replay.Difference, "overlap")
			}
		}
	}
}

func TestOverlapRequiresLocalContention(t *testing.T) {
	for _, spec := range []Spec{
		{Service: "app", Args: []string{requireOverlap, "--af-journey-v1"}},
		{Image: "image", Args: []string{requireOverlap, "--af-journey-v1"}},
		{Args: []string{requireOverlap, requireOverlap, "--af-journey-v1"}},
		{Args: []string{requireOverlap, "unexpected", "--af-journey-v1"}},
	} {
		got := (&Runner{}).journey(t.Context(), spec, Plan{})
		require.Equal(t, VerdictBlocked, got.Verdict)
		require.Contains(t, got.Detail, "required overlap")
	}
	verdict, _ := unavailable.assess([]observation{{}}, observation{Verdict: VerdictPass})
	require.Equal(t, VerdictBlocked, verdict)
	verdict, _ = unavailable.assess(make([]observation, 4), observation{Verdict: VerdictFail})
	require.Equal(t, VerdictFail, verdict)
}

func TestOverlapWaitDirection(t *testing.T) {
	require.Contains(t, overlapSQL, "a.pid=ANY(pg_blocking_pids(b.pid))")
	require.Contains(t, overlapSQL, "b.pid=ANY(pg_blocking_pids(a.pid))")
}

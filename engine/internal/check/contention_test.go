package check

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestContentionFreshCopies(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("needs Python 3")
	}
	root := t.TempDir()
	adapter, err := os.ReadFile("../../../examples/stack-journeys/adapter.py")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "adapter.py"), adapter, 0600))
	spec := Spec{Name: "appointment", Command: "python3", Args: []string{"adapter.py", "appointment", "--af-journey-v1"}, Timeout: time.Minute}
	runner := Runner{Root: root}
	run := func(exclusive, observable bool) Result {
		settings, err := json.Marshal(map[string]bool{"exclusive": exclusive, "observable": observable})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(root, "settings.json"), settings, 0600))
		got := runner.Run(t.Context(), []Spec{spec})[0]
		require.NotNil(t, got.Journey, "%+v", got)
		require.Equal(t, 7, got.Journey.Started)
		require.Zero(t, got.Journey.Restored)
		return got
	}
	baseline := run(true, true)
	broken := run(false, true)
	require.Equal(t, VerdictPass, baseline.Verdict, "%+v", baseline)
	require.Equal(t, VerdictFail, broken.Verdict)
	for i, first := range []string{"1", "2"} {
		second := []string{"2", "1"}[i]
		path := "actor-" + first + " / actor-" + second
		require.Contains(t, baseline.Timeline[i+1].Why, "accepted, actor="+first)
		require.Contains(t, baseline.Timeline[i+3].Why, "rejected, actor="+second)
		require.Contains(t, broken.Timeline[i+3].Why, "accepted, actor="+second)
		for _, result := range []Result{baseline, broken} {
			require.Equal(t, 2, result.Journey.Completed)
			require.Equal(t, path+" / inspect-views", result.Timeline[i+5].Action)
		}
		require.Contains(t, baseline.Timeline[i+5].Why, "rows=1, owner="+first)
		require.Contains(t, broken.Timeline[i+5].Why, "rows=2")
		require.Contains(t, broken.Timeline[i+5].Why, "(fail)")
	}
	require.Equal(t, broken.Timeline, run(false, true).Timeline)
	require.Equal(t, baseline.Timeline, run(true, true).Timeline)
	blind := run(true, false)
	require.Equal(t, VerdictBlocked, blind.Verdict)
	require.Equal(t, 2, blind.Journey.Interrupted)
}

func TestContentionUsesReadyActors(t *testing.T) {
	root := observation{Facts: []string{"synthetic", "ready", contention}, ReadyActors: []readyActor{{19, true}, {5, false}, {8, true}}}
	history := []observation{root}
	current, _ := assessContention(history, nil)
	require.Empty(t, current.Verdict)
	next, _ := nextActions(history)
	require.Equal(t, []string{"actor-8", "actor-19"}, next)
	require.Empty(t, root.Offers)
	root.ReadyActors[1].Permitted = true
	reply := observation{Facts: []string{contention, "accepted"}, State: map[string]uint16{"actor": 19}}
	current, _ = assessContention([]observation{root, reply}, []string{"actor-19"})
	require.Empty(t, current.Verdict)
	next, _ = nextActions([]observation{root, reply})
	require.Equal(t, []string{"actor-5", "actor-8"}, next)
	current, _ = assessContention([]observation{root, reply}, []string{"actor-5"})
	require.Equal(t, VerdictBlocked, current.Verdict)
	updated := root
	updated.ReadyActors = []readyActor{{19, true}, {8, true}}
	body, err := json.Marshal([]observation{updated, reply})
	require.NoError(t, err)
	_, why := observe(string(body), branch{path: []string{"actor-19"}, before: history})
	require.Equal(t, "copy changed at step 0", why)
	for _, actors := range [][]readyActor{{{8, true}, {8, true}}, {{0, true}, {8, true}}, {{1, false}, {8, true}}} {
		root.ReadyActors = actors
		current, _ = assessContention([]observation{root}, nil)
		require.Equal(t, VerdictBlocked, current.Verdict)
	}
	root.Facts = []string{"local", "ready", contention}
	root.ReadyActors = []readyActor{{1, true}, {2, true}}
	current, _ = assessContention([]observation{root}, nil)
	require.Equal(t, VerdictBlocked, current.Verdict)
	root.Offers = []string{"submit"}
	require.False(t, root.valid())
}

func TestContentionChecksBothReplies(t *testing.T) {
	history := []observation{
		{Facts: []string{"synthetic", "ready", contention}, ReadyActors: []readyActor{{7, true}, {4, true}}},
		{Facts: []string{contention, "accepted"}, State: map[string]uint16{"actor": 7}},
		{Facts: []string{contention, "rejected"}, State: map[string]uint16{"actor": 4}},
		{Facts: []string{contention, "committed"}, State: map[string]uint16{"rows": 1, "owner": 7}},
	}
	for _, tc := range []struct {
		first, second string
		owner         uint16
		want          string
	}{
		{"accepted", "rejected", 7, VerdictPass},
		{"accepted", "accepted", 7, VerdictFail},
		{"rejected", "rejected", 7, VerdictFail},
		{"accepted", "rejected", 4, VerdictFail},
		{"rejected", "accepted", 4, VerdictFail},
		{"accepted", "rejected", 0, VerdictBlocked},
	} {
		history[1].Facts[1], history[2].Facts[1], history[3].State["owner"] = tc.first, tc.second, tc.owner
		got, _ := assessContention(history, []string{"actor-7", "actor-4", "inspect-views"})
		require.Equal(t, tc.want, got.Verdict, "%+v", tc)
	}
}

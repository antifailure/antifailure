package check

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCompletedPathsCollectSharedPrefixAndBindProgress(t *testing.T) {
	p := &PathSelection{Collect: true, Number: 2}
	for _, path := range [][]string{nil, {"option-1"}, {"option-1", "option-1"}, {"option-1", "option-2"}, {"option-1", "option-3"}} {
		verdict := ""
		if len(path) == 2 {
			verdict = VerdictPass
		}
		p.visit(branch{path: path}, observation{}, nil, Step{}, verdict, nil)
	}
	require.Len(t, p.Endings, 3)
	require.Equal(t, p.Endings[1], *p.Saved)
	for _, ending := range p.Endings {
		require.True(t, ending.Valid())
	}
	p.progress = &checkpoint{dir: t.TempDir(), persisted: true, key: testMACKey(), entry: cacheEntry{V: cacheVersion, Name: "run", Repo: "repo", Key: "browser"}}
	require.True(t, p.SaveCopies("source", []byte("progress")))
	require.Nil(t, p.ResumeCopies("changed"))
	require.Equal(t, []byte("progress"), p.ResumeCopies("source"))
	p.FinishCopies()
	require.Nil(t, p.ResumeCopies("source"))
}

func TestCompletedPathCountsRootAgainstReplayLimit(t *testing.T) {
	digest := strings.Repeat("a", 64)
	path := CompletedPath{Verdict: VerdictPass, Observations: []string{digest}}
	for range maxPrefixes - 1 {
		path.Actions = append(path.Actions, "option-1")
		path.Observations = append(path.Observations, digest)
	}
	if !path.Valid() {
		t.Fatal("one full replay batch should fit")
	}
	path.Actions = append(path.Actions, "option-1")
	path.Observations = append(path.Observations, digest)
	if path.Valid() {
		t.Fatal("replay would need another batch")
	}
}

func TestCompletedContentionTurns(t *testing.T) {
	digest := strings.Repeat("0", 64)
	path := CompletedPath{Actions: []string{"actor-1", "actor-65535", "inspect-views"},
		Observations: []string{digest, digest, digest, digest}, Verdict: VerdictFail}
	if !path.Valid() {
		t.Fatal("generated contention turns must be replayable")
	}
	for _, invalid := range []string{"actor-0", "actor-01", "actor-65536", "1", "actor-first"} {
		path.Actions[0] = invalid
		if path.Valid() {
			t.Errorf("accepted invalid turn %q", invalid)
		}
	}
}

type pathRecovery struct {
	recoveryService
	calls []string
}

func (s *pathRecovery) Exec(ctx context.Context, name string, argv []string, cwd string, timeout time.Duration) (ExecResult, error) {
	s.calls = append(s.calls, strings.Join(argv[2:], " "))
	return s.recoveryService.Exec(ctx, name, argv, cwd, timeout)
}

func TestSingleRecoveryPath(t *testing.T) {
	for personality, choices := range map[string][]string{"1": {"retry", "wait"}, "2": {"wait", "retry"}} {
		for number, choice := range choices {
			t.Run(personality+"/"+choice, func(t *testing.T) {
				run := func(selection *PathSelection, actual string) (Result, []string) {
					service := &pathRecovery{recoveryService: recoveryService{personality: personality}}
					read := func(context.Context) (Outbox, error) {
						id := int64(37)
						n := Notification{Intended: "private-original", Actual: "private-original", Order: &id, Count: 1}
						if len(service.path) == 3 && service.path[1] == choice {
							n.Actual = actual
						}
						return Outbox{Slot: 37, Delivered: 1, Notification: &n}, nil
					}
					r := Runner{Root: t.TempDir(), Service: service, ReadNotification: read}
					results := r.RunPlanned(t.Context(), []Spec{
						{Name: "bank", Service: "web", Command: "inspect", Args: []string{"--af-journey-v1"}, Timeout: time.Minute},
						{Name: "final", Service: "web", Command: "inspect", Args: []string{notificationFlag, "--af-journey-v1"}, Timeout: time.Minute},
					}, Plan{Path: selection})
					if selection.Expected != nil && !selection.Matched {
						require.Equal(t, VerdictBlocked, results[1].Verdict)
						require.Contains(t, results[1].Detail, "earlier service journey")
					}
					return results[0], service.calls
				}
				save := &PathSelection{Number: number + 1}
				got, calls := run(save, "private-other")
				require.Equal(t, VerdictFail, got.Verdict)
				require.Len(t, calls, 8)
				require.NotNil(t, save.Saved)
				require.Equal(t, choice, save.Saved.Actions[1])
				require.Equal(t, VerdictFail, save.Saved.Verdict)
				require.True(t, save.Saved.Valid())
				data, err := json.Marshal(save.Saved)
				require.NoError(t, err)
				require.NotContains(t, string(data), "private-")
				var path CompletedPath
				require.NoError(t, json.Unmarshal(data, &path))
				replay := &PathSelection{Expected: &path}
				got, calls = run(replay, "private-other")
				require.Equal(t, VerdictFail, got.Verdict)
				require.True(t, replay.Matched)
				prefix := "submit " + choice
				require.Equal(t, []string{"", "submit", prefix, prefix + " recover", prefix + " recover inspect-payment"}, calls)
				for actual, want := range map[string]string{"private-original": VerdictPass, "": VerdictBlocked} {
					replay = &PathSelection{Expected: &path}
					got, calls = run(replay, actual)
					require.Equal(t, want, got.Verdict)
					require.Equal(t, "observation at step 3 changed", replay.Difference)
					require.Equal(t, []string{"", "submit", prefix, prefix + " recover"}, calls)
				}
				preferred := &PathSelection{}
				run(preferred, "private-other")
				require.Equal(t, save.Saved, preferred.Saved)
				sibling := &PathSelection{Number: 2 - number}
				run(sibling, "private-other")
				require.Equal(t, VerdictPass, sibling.Saved.Verdict)
				require.NotEqual(t, choice, sibling.Saved.Actions[1])
				missing := &PathSelection{Number: 1}
				got, _ = run(missing, "")
				require.Equal(t, VerdictBlocked, got.Verdict)
				require.NotNil(t, missing.Saved)
				require.NotEqual(t, choice, missing.Saved.Actions[1])
				blocked := &PathSelection{Number: 2}
				run(blocked, "")
				require.Nil(t, blocked.Saved)
				repaired := &PathSelection{Number: number + 1}
				run(repaired, "private-original")
				require.Equal(t, VerdictPass, repaired.Saved.Verdict)
				replay = &PathSelection{Expected: repaired.Saved}
				got, _ = run(replay, "private-original")
				require.True(t, replay.Matched)
				require.Equal(t, VerdictPass, got.Verdict)
			})
		}
	}
}

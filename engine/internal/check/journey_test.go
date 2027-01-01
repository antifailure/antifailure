package check

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestJourneyRebuildsEveryPrefix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX test adapter")
	}
	root := t.TempDir()
	script := `case "$2" in
 "") printf '[{"facts":["ready"],"offers":["wait","retry"]}]' ;;
 retry) printf '[{"facts":["ready"],"offers":["wait","retry"]},{"facts":["duplicate"],"verdict":"fail"}]' ;;
 wait) printf '[{"facts":["ready"],"offers":["wait","retry"]},{"facts":["single"],"verdict":"pass"}]' ;;
 esac`
	require.NoError(t, os.WriteFile(filepath.Join(root, "adapter"), []byte(script), 0600))
	r := Runner{Root: root}
	s := Spec{Name: "orders", Command: "sh", Args: []string{"adapter", "--af-journey-v1"}, Timeout: time.Minute}
	got := r.Run(context.Background(), []Spec{s})[0]
	require.Equal(t, VerdictFail, got.Verdict)
	require.Contains(t, got.Timeline[1].Why, "adapter-reported effects")
	require.Equal(t, "retry", got.Timeline[1].Action)
	require.Equal(t, "wait", got.Timeline[2].Action)
	require.Empty(t, got.Output)
	for _, body := range []string{"private text", `[{"facts":["ready"],"verdict":"pass"}]`, `[{"facts":["unavailable"],"verdict":"blocked"}]`, `[{"facts":["ready"],"offers":["private text"]}]`} {
		require.NoError(t, os.WriteFile(filepath.Join(root, "adapter"), []byte("echo '"+body+"'"), 0600))
		result := r.Run(context.Background(), []Spec{s})[0]
		require.Equal(t, VerdictBlocked, result.Verdict)
		require.NotContains(t, result.Detail, "private")
		require.Empty(t, result.Output)
	}
}

func TestJourneyRejectsChangedCopy(t *testing.T) {
	b := branch{path: []string{"retry"}, before: []observation{{Facts: []string{"timeout"}, Offers: []string{"retry"}}}}
	_, reason := observe(`[{"facts":["accepted"],"offers":["retry"]},{"facts":["single"],"verdict":"pass"}]`, b)
	require.Equal(t, "copy changed at step 0", reason)
}

func TestGatewayJourney(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("needs Python 3")
	}
	root := t.TempDir()
	app, err := os.ReadFile("../../../examples/stack-journeys/adapter.py")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "adapter.py"), app, 0600))
	require.NoError(t, os.WriteFile(filepath.Join(root, "settings.json"), []byte(`{"observable":true}`), 0600))
	r := Runner{Root: root}
	s := Spec{Name: "orders", Command: "python3", Args: []string{"adapter.py", "gateway", "--af-journey-v1"}, Timeout: time.Minute}
	for _, timeout := range []string{"1000", "15", "80", "1000"} {
		require.NoError(t, os.WriteFile(filepath.Join(root, "gateway.auto.tfvars.json"), []byte(`{"timeout_ms":`+timeout+"}"), 0600))
		got := r.Run(context.Background(), []Spec{s})[0]
		t.Log(got.Timeline)
		if timeout != "1000" {
			require.Contains(t, got.Timeline[1].Why, "timeout, no-row")
			require.Contains(t, got.Timeline[2].Why, "committed, late")
			require.Equal(t, VerdictFail, got.Verdict)
			require.Contains(t, got.Detail, "retry")
		} else {
			require.Equal(t, VerdictPass, got.Verdict)
		}
	}
}

func TestMalformedSiblingDoesNotHideFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX adapter")
	}
	r := Runner{Root: t.TempDir()}
	script := `case "$2" in
 "") echo '[{"facts":["pending"],"offers":["retry","wait"]}]' ;;
 retry) echo malformed ;;
 wait) echo '[{"facts":["pending"],"offers":["retry","wait"]},{"facts":["duplicate"],"verdict":"fail"}]' ;;
 esac`
	got := r.Run(t.Context(), []Spec{{Command: "sh", Args: []string{"-c", script, "adapter", "--af-journey-v1"}, Timeout: time.Minute}})[0]
	require.Equal(t, VerdictFail, got.Verdict)
	require.Contains(t, got.Detail, "wait")
}

func TestJourneyCommandFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX adapter")
	}
	r := Runner{Root: t.TempDir()}
	for _, script := range []string{"echo private; exit 7", "kill -TERM $$", "sleep 5"} {
		got := r.Run(t.Context(), []Spec{{Command: "sh", Args: []string{"-c", script, "--af-journey-v1"}, Timeout: 300 * time.Millisecond}})[0]
		require.Equal(t, VerdictFail, got.Verdict)
		require.Empty(t, got.Output)
		require.NotContains(t, got.Detail, "private")
		if script == "sleep 5" {
			require.Equal(t, 1, got.Journey.Pending, "shared journey deadline expired")
		} else {
			require.Zero(t, got.Journey.Pending, "adapter exits are terminal")
		}
	}
}

func TestJourneyHostDiagnostic(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX adapter")
	}
	r := Runner{Root: t.TempDir()}
	script := `echo private >&2
 case "$2" in
 "") echo '[{"facts":["ready"],"offers":["save"]}]' ;;
 save) echo '[{"facts":["ready"],"offers":["save"]},{"facts":["consistent"],"verdict":"pass"}]' ;;
 esac`
	got := r.Run(t.Context(), []Spec{{Command: "sh", Args: []string{"-c", script, "adapter", "--af-journey-v1"}, Timeout: time.Minute}})[0]
	require.Equal(t, VerdictPass, got.Verdict)
	require.Empty(t, got.Output)
}

func TestJourneyDockerDiagnostic(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX adapter")
	}
	r := Runner{Root: t.TempDir(), DockerDown: func(context.Context) bool { return true }}
	script := "echo Cannot connect to the Docker daemon >&2; exit 1"
	got := r.Run(t.Context(), []Spec{{Command: "sh", Args: []string{"-c", script, "--af-journey-v1"}, Timeout: time.Minute}})[0]
	require.Equal(t, VerdictBlocked, got.Verdict)
	require.Contains(t, got.Detail, "Docker could not be reached")
	require.Empty(t, got.Output)
}

func TestJourneyStateAffectsReplay(t *testing.T) {
	original := observation{Facts: []string{"ready"}, Offers: []string{"option-10", "option-2"}, State: map[string]uint16{"tick": 3, "pending": 1}}
	require.True(t, original.valid())
	next, _ := nextActions([]observation{original})
	require.Equal(t, []string{"option-2", "option-10"}, next)
	require.Equal(t, "ready, tick=3, pending=1", original.summary())
	b := branch{path: []string{"option-2"}, before: []observation{original}}
	_, why := observe(`[{"facts":["ready"],"offers":["option-10","option-2"],"state":{"tick":3,"pending":0}},{"facts":["consistent"],"verdict":"pass"}]`, b)
	require.Equal(t, "copy changed at step 0", why)
	original.State = map[string]uint16{"rows": 1, "retries": 1, "posts": 2}
	require.True(t, original.valid())
	require.Equal(t, "ready, posts=2, retries=1, rows=1", original.summary())
	original.State["private"] = 1
	require.False(t, original.valid())
}

type resumeService struct {
	calls     int
	cancel    context.CancelFunc
	fact      string
	malformed bool
}

func (*resumeService) ImageDigest(context.Context, string) (string, error) { return "image", nil }

func (s *resumeService) Exec(_ context.Context, _ string, argv []string, _ string, _ time.Duration) (ExecResult, error) {
	s.calls++
	if s.malformed && s.calls == 2 {
		return ExecResult{Output: "invalid"}, nil
	}
	const root = `{"facts":["ready"],"offers":["wait","retry"]}`
	body := root
	if len(argv) > 2 {
		body += `,{"facts":["` + s.fact + `"],"verdict":"pass"}`
	}
	if s.cancel != nil && s.calls == 3 {
		s.cancel()
	}
	return ExecResult{Output: "[" + body + "]", ImageDigest: "image"}, nil
}

func TestJourneyResumeAfterFailure(t *testing.T) {
	failure := Result{Verdict: VerdictFail, Journey: &JourneyCounts{Completed: 1}}
	anchor := afterService("browser", failure)
	require.NotEmpty(t, anchor)
	require.Equal(t, anchor, afterService("browser", failure))
	failure.Journey.Interrupted++
	require.Empty(t, afterService("browser", failure))
}

func TestJourneyMalformedServiceSibling(t *testing.T) {
	service := &resumeService{fact: "single", malformed: true}
	r := Runner{Root: t.TempDir(), CacheDir: t.TempDir(), RepoID: "test", CacheKey: make([]byte, cacheKeySize), ReadCache: true, NoCache: true, Service: service}
	plan := Plan{DecisionRun: "save", RebuildFrom: "browser"}
	specs := []Spec{{Name: "order", Service: "web", Command: "inspect", Args: []string{"--af-journey-v1"}, Timeout: time.Minute}}
	got := r.RunPlanned(t.Context(), specs, plan)[0]
	require.Equal(t, VerdictBlocked, got.Verdict)
	require.Equal(t, 3, service.calls)
	require.Equal(t, 1, got.Journey.Pending)
	require.Contains(t, got.Journey.Next, "start over")
	require.Equal(t, 1, got.Journey.Completed)
	require.Equal(t, 1, got.Journey.Interrupted)
}

func TestJourneyResumeService(t *testing.T) {
	for _, mode := range []string{"match", "browser changed", "service changed", "missing browser"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			first := &resumeService{cancel: cancel, fact: "single"}
			r := Runner{Root: t.TempDir(), CacheDir: t.TempDir(), RepoID: "test", CacheKey: make([]byte, cacheKeySize), ReadCache: true, NoCache: true, Service: first}
			plan := Plan{DecisionRun: "save", RebuildFrom: "browser"}
			specs := []Spec{{Name: "order", Service: "web", Command: "inspect", Args: []string{"--af-journey-v1"}, Timeout: time.Minute}}
			stopped := r.RunPlanned(ctx, specs, plan)[0]
			require.Equal(t, 1, stopped.Journey.Pending)
			fresh := &resumeService{fact: "single"}
			r.Service = fresh
			switch mode {
			case "browser changed":
				plan.RebuildFrom = "other"
			case "service changed":
				fresh.fact = "duplicate"
			case "missing browser":
				plan.RebuildFrom = ""
			}
			got := r.RunPlanned(t.Context(), specs, plan)[0]
			require.Zero(t, got.Journey.Restored)
			switch mode {
			case "match":
				require.Equal(t, 3, fresh.calls)
				require.Equal(t, 2, got.Journey.Rebuilt)
				require.Equal(t, 1, got.Journey.Started)
				require.Zero(t, got.Journey.Pending)
			case "missing browser":
				require.Zero(t, got.Journey.Rebuilt)
				require.Equal(t, 3, got.Journey.Started)
			default:
				require.Equal(t, VerdictBlocked, got.Verdict)
				require.Positive(t, got.Journey.Pending)
				require.Less(t, fresh.calls, 3)
			}
		})
	}
}

func TestJourneyResume(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX adapter")
	}
	root := t.TempDir()
	script := `echo call >> calls
case "$2" in
 "") echo '[{"facts":["ready"],"offers":["wait"]}]' ;;
 wait) if test -f pause; then exec sleep 8; fi
 if test -f changed; then
 echo '[{"facts":["accepted"],"offers":["wait"]},{"facts":["single"],"verdict":"pass"}]'
 else
 echo '[{"facts":["ready"],"offers":["wait"]},{"facts":["duplicate"],"verdict":"fail"}]'
 fi ;;
esac`
	write := func(name, body string) {
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(body), 0600))
	}
	write("adapter", script)
	r := Runner{Root: root, CacheDir: t.TempDir(), CacheKey: make([]byte, cacheKeySize), RepoID: "test", ReadCache: true}
	s := Spec{Name: "orders", Command: "sh", Args: []string{"adapter", "--af-journey-v1"}, Inputs: []string{"adapter"}, Timeout: time.Minute}
	for _, mode := range []string{"resume", "changed", "input", "fresh", "tampered"} {
		t.Run(mode, func(t *testing.T) {
			write("pause", "")
			r.NoCache = false
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			defer cancel()
			stopped := r.Run(ctx, []Spec{s})[0]
			require.Equal(t, VerdictBlocked, stopped.Verdict)
			require.Equal(t, 1, stopped.Journey.Interrupted)
			require.Equal(t, 1, stopped.Journey.Pending)
			require.NoError(t, os.Remove(filepath.Join(root, "pause")))
			write("calls", "")
			switch mode {
			case "changed":
				write("changed", "")
			case "input":
				write("adapter", script+"\n")
			case "fresh":
				r.NoCache = true
			case "tampered":
				require.NoError(t, os.WriteFile(entryPath(filepath.Join(r.CacheDir, "journey-v1"), s.Name), []byte("{}"), 0600))
			}
			fresh := Runner{Root: root, CacheDir: r.CacheDir, CacheKey: r.CacheKey, RepoID: r.RepoID, ReadCache: true, NoCache: r.NoCache}
			got := fresh.Run(t.Context(), []Spec{s})[0]
			if mode == "changed" {
				require.Equal(t, VerdictBlocked, got.Verdict)
				require.Contains(t, got.Detail, "copy changed at step 0")
				require.NoError(t, os.Remove(filepath.Join(root, "changed")))
			} else {
				require.Equal(t, VerdictFail, got.Verdict)
			}
			calls, err := os.ReadFile(filepath.Join(root, "calls"))
			require.NoError(t, err)
			if mode == "resume" || mode == "changed" {
				require.Equal(t, "call\n", string(calls))
				require.Contains(t, got.CacheNote, "Resumed 1")
			} else {
				require.Equal(t, "call\ncall\n", string(calls))
			}
		})
	}
}

func TestJourneyResumeAcrossBudget(t *testing.T) {
	for _, verdict := range []string{VerdictFail, VerdictBlocked} {
		t.Run(verdict, func(t *testing.T) { resumeAcrossBudget(t, verdict, false) })
	}
	t.Run("exit", func(t *testing.T) { resumeAcrossBudget(t, VerdictFail, true) })
}

func resumeAcrossBudget(t *testing.T, verdict string, processExit bool) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX adapter")
	}
	root := t.TempDir()
	// Eight choices at each of two levels need 73 calls. The first
	// completed path fails or blocks. The remaining nine calls must preserve it.
	script := `node='{"facts":["ready"],"offers":["option-1","option-2","option-3","option-4","option-5","option-6","option-7","option-8"]}'
echo call >> calls
case "$#" in
1) echo "[$node]" ;;
2) echo "[$node,$node]" ;;
3) verdict=pass
   if test "$2/$3" = option-1/option-1; then verdict=` + verdict + `; fi
   printf '[%s,%s,{"facts":["ready"],"verdict":"%s"}]' "$node" "$node" "$verdict" ;;
esac`
	if processExit {
		script = strings.Replace(script, "then verdict=fail", "then exit 7", 1)
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "adapter"), []byte(script), 0600))
	r := Runner{Root: root, CacheDir: t.TempDir(), CacheKey: make([]byte, cacheKeySize), RepoID: "test", ReadCache: true}
	s := Spec{Name: "orders", Command: "sh", Args: []string{"adapter", "--af-journey-v1"}, Inputs: []string{"adapter"}, Timeout: time.Minute}
	run := func() Result {
		fail := Spec{Name: "earlier", Command: "sh", Args: []string{"-c", "exit 1"}, Timeout: time.Minute}
		results := r.RunPlanned(t.Context(), []Spec{fail, s}, Plan{Observe: func(result Result) bool { return result.Verdict != VerdictPass }})
		require.Equal(t, VerdictFail, results[0].Verdict)
		return results[1]
	}
	first := run()
	require.Equal(t, verdict, first.Verdict)
	require.Contains(t, first.Timeline[len(first.Timeline)-1].Why, "9 pending")
	second := run()
	require.Equal(t, verdict, second.Verdict)
	require.Equal(t, first.Detail, second.Detail)
	require.Contains(t, second.CacheNote, "Resumed 64")
	completed := "64 completed paths"
	if processExit {
		require.Equal(t, 7, second.ExitCode)
		require.Equal(t, 1, second.Journey.Interrupted)
	}
	if verdict == VerdictBlocked || processExit {
		completed = "63 completed paths"
	}
	require.Contains(t, second.Timeline[len(second.Timeline)-1].Why, completed)
	calls, err := os.ReadFile(filepath.Join(root, "calls"))
	require.NoError(t, err)
	require.Equal(t, 73, strings.Count(string(calls), "call\n"))
	require.NoFileExists(t, entryPath(filepath.Join(r.CacheDir, "journey-v1"), s.Name))
}

func TestJourneyHardLimitDoesNotRepeatLastCall(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(root, "input"), []byte("v1"), 0600))
	r := Runner{Root: root, CacheDir: t.TempDir(), CacheKey: make([]byte, cacheKeySize), RepoID: "test", ReadCache: true}
	s := Spec{Name: "limit", Command: "unused", Args: []string{"--af-journey-v1"}, Inputs: []string{"input"}, Timeout: time.Minute}
	files, err := inputFiles(root, s.Inputs)
	require.NoError(t, err)
	c := r.checkpoint(s, files, Plan{})
	var path []string
	o := observation{Facts: []string{"ready"}, Offers: []string{"wait"}}
	for i := 0; i < maxJourneyPrefixes-1; i++ {
		c.saved = append(c.saved, savedPrefix{Path: path, Result: o})
		path = append(path, "wait")
	}
	c.save(len(c.saved), savedPrefix{Path: path, Result: o})
	got := r.Run(t.Context(), []Spec{s})[0]
	require.Equal(t, VerdictBlocked, got.Verdict)
	require.Contains(t, got.Detail, "hard limit")
	require.Contains(t, got.Timeline[len(got.Timeline)-1].Why, ", 0 started,")
}

func TestServiceJourneyEvidenceOrder(t *testing.T) {
	s := Spec{Name: "order-receipts", Service: "worker"}
	for _, tc := range []struct {
		writes map[string]bool
		first  string
		reason string
	}{
		{nil, "inspect-write", "default"},
		{map[string]bool{s.Name: false}, "inspect-write", "missed an expected write"},
		{map[string]bool{s.Name: true}, "inspect-worker", "downstream worker first"},
	} {
		actions := []string{"inspect-write", "inspect-worker"}
		why := Plan{Writes: tc.writes}.startService(s, actions, "default")
		require.Contains(t, why, tc.reason)
		require.Equal(t, tc.first, actions[0])
		require.ElementsMatch(t, []string{"inspect-write", "inspect-worker"}, actions)
	}
}

func TestJourneyClockAcrossMissingObservations(t *testing.T) {
	const first = `[{"facts":["ready"],"offers":["wait"],"state":{"tick":10}},`
	const gap = `{"facts":["ready"],"offers":["wait"]},`
	const blocked = `{"facts":["unavailable"],"verdict":"blocked"}]`
	const reversed = `{"facts":["unavailable"],"state":{"tick":0},"verdict":"blocked"}]`
	b := branch{path: []string{"wait"}}
	history, why := observe(first+blocked, b)
	require.Empty(t, why)
	require.Equal(t, VerdictBlocked, history[1].Verdict)
	require.Nil(t, history[1].State)
	_, why = observe(first+reversed, b)
	require.Equal(t, "clock moved backwards at step 1", why)
	b.path = append(b.path, "wait")
	_, why = observe(first+gap+reversed, b)
	require.Equal(t, "clock moved backwards at step 2", why)
}

func TestBankPreferencesKeepBothChoices(t *testing.T) {
	for personality, want := range map[uint16][]string{1: {"retry", "wait"}, 2: {"wait", "retry"}} {
		current := observation{Facts: []string{"pending", "unavailable"}, Offers: []string{"wait", "retry"}, State: map[string]uint16{"personality": personality}}
		next, why := nextActions([]observation{current})
		require.Equal(t, want, next)
		require.Contains(t, why, "first")
		current.Facts = []string{"timeout", "unavailable"}
		next, _ = nextActions([]observation{current})
		require.Equal(t, []string{"retry", "wait"}, next)
		current.Offers = []string{"wait"}
		next, _ = nextActions([]observation{current})
		require.Equal(t, []string{"wait"}, next)
	}
}

func TestDeclaredOncePerEvent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX adapter")
	}
	r := Runner{Root: t.TempDir()}
	for _, tc := range []struct{ fact, state, adapter, want string }{
		{"ordered", `{"rows":2,"posts":2}`, VerdictPass, VerdictBlocked},
		{"ordered", `{"rows":2,"posts":2},"rowEvents":[1,2],"postEvents":[2,1]`, VerdictPass, VerdictPass},
		{"ordered", `{"rows":2,"posts":2},"rowEvents":[1,2],"postEvents":[1,1]`, VerdictPass, VerdictFail},
		{"ordered", `{"rows":2,"posts":2},"rowEvents":[1,2],"postEvents":[1,0]`, VerdictPass, VerdictBlocked},
		{"ordered", `{"rows":2,"posts":3}`, VerdictPass, VerdictFail},
		{"duplicate", `{"rows":2,"posts":2}`, VerdictPass, VerdictFail},
		{"ordered", `{"rows":2}`, VerdictPass, VerdictBlocked},
		{"unavailable", `{"rows":3}`, VerdictBlocked, VerdictFail},
		{"unavailable", `{},"postEvents":[1,2,0]`, VerdictBlocked, VerdictFail},
		{"unavailable", `{"rows":1}`, VerdictBlocked, VerdictBlocked},
		{"duplicate", `{}`, VerdictBlocked, VerdictFail},
	} {
		script := `test "$1" = --af-journey-v1 || exit 1
if test -z "$2"; then
 echo '[{"facts":["ready"],"offers":["deliver"]}]'
else
 echo '[{"facts":["ready"],"offers":["deliver"]},{"facts":["` + tc.fact + `"],"state":` + tc.state + `,"verdict":"` + tc.adapter + `"}]'
fi`
		s := Spec{Name: "delivery", Command: "sh", Args: []string{"-c", script, "adapter", "--af-expect-once=2", "--af-journey-v1"}, Timeout: time.Minute}
		require.Equal(t, tc.want, r.Run(context.Background(), []Spec{s})[0].Verdict)
		s.Args = append(s.Args[:3], "--af-journey-v1")
		require.Equal(t, tc.adapter, r.Run(context.Background(), []Spec{s})[0].Verdict)
	}
}

func TestMaximumEventBatch(t *testing.T) {
	const count = 65535
	slots := make([]uint16, count)
	for i := range slots {
		slots[i] = uint16(i + 1)
	}
	data, err := json.Marshal([]observation{{Facts: []string{"ordered"}, Verdict: VerdictPass,
		State: map[string]uint16{"rows": count, "posts": count}, RowEvents: slots, PostEvents: slots}})
	require.NoError(t, err)
	history, problem := observe(string(data), branch{})
	require.Empty(t, problem)
	verdict, reason := history[0].once(count)
	require.Equal(t, VerdictPass, verdict, reason)
}

func TestRequiredDeliverySink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX test adapter")
	}
	root := t.TempDir()
	r := Runner{Root: root}
	s := Spec{Name: "queue", Command: "sh", Args: []string{"adapter", "--af-require-delivery", "--af-expect-once=2", "--af-journey-v1"}, Timeout: time.Minute}
	for _, tc := range []struct{ sink, verdict string }{
		{"[1,2]", VerdictPass}, {"[2,1]", VerdictPass}, {"[1,1]", VerdictFail}, {"[]", VerdictFail}, {"[1,3]", VerdictFail}, {"", VerdictBlocked}, {"private", VerdictBlocked},
	} {
		script := `if test -z "$2"; then
 echo '[{"facts":["ready"],"offers":["retry"]}]'
 else
 echo '` + tc.sink + `' > "$AF_DELIVERY_SINK"
 echo '[{"facts":["ready"],"offers":["retry"]},{"facts":["ordered"],"state":{"rows":2,"posts":2},"rowEvents":[1,2],"postEvents":[1,2],"verdict":"pass"}]'
 fi`
		require.NoError(t, os.WriteFile(filepath.Join(root, "adapter"), []byte(script), 0600))
		got := r.Run(context.Background(), []Spec{s})[0]
		require.Equal(t, tc.verdict, got.Verdict, "%+v", got)
		require.Contains(t, got.Timeline[1].Why, "delivery sink")
		require.NotContains(t, got.Timeline[1].Why, "private")
	}
}

func TestPersistedOrderWithUnexpectedEffect(t *testing.T) {
	for _, fact := range []string{"missing", "duplicate"} {
		current := observation{Facts: []string{fact}, State: map[string]uint16{"rows": 1}, Offers: []string{"reload", "inspect-history"}}
		actions, why := nextActions([]observation{current})
		require.Equal(t, []string{"inspect-history"}, actions)
		require.Contains(t, why, "write exists")
	}
}

func TestCheckpointPreservesConsumerEvidence(t *testing.T) {
	r := Runner{CacheDir: t.TempDir(), CacheKey: make([]byte, cacheKeySize), RepoID: "test", ReadCache: true}
	s := Spec{Name: "sink", Inputs: []string{"input"}}
	for _, slots := range [][]uint16{nil, {}, {1, 1}, {1, 2}} {
		c := r.checkpoint(s, nil, Plan{})
		c.save(0, savedPrefix{Result: observation{Facts: []string{"ready"}, Verdict: VerdictPass}, Deliveries: slots})
		_, got, ok := r.checkpoint(s, nil, Plan{}).restore(0, branch{})
		require.True(t, ok)
		require.Equal(t, slots, got)
		c.clear()
	}
}

func TestSimulatedPendingFreshCopies(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("needs Python 3")
	}
	root := t.TempDir()
	app, err := os.ReadFile("../../../examples/stack-journeys/adapter.py")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(root, "adapter.py"), app, 0600))
	spec := Spec{Name: "bank", Command: "python3", Args: []string{"adapter.py", "bank", "--af-journey-v1"}, Timeout: time.Minute}
	for _, tc := range []struct {
		personality, permission int
		first, verdict          string
	}{
		{1, 1, "retry", VerdictFail}, {2, 1, "wait", VerdictFail}, {1, 0, "wait", VerdictPass}, {2, 0, "wait", VerdictPass},
	} {
		body, err := json.Marshal(map[string]any{"permission": tc.permission, "personality": tc.personality, "idempotent": false, "observable": true})
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(root, "settings.json"), body, 0600))
		var saved []Step
		for range 2 {
			runner := Runner{Root: root}
			got := runner.Run(t.Context(), []Spec{spec})[0]
			require.Equal(t, tc.verdict, got.Verdict, "%+v", got)
			require.Equal(t, "submit / "+tc.first, got.Timeline[2].Action)
			if tc.permission == 0 {
				require.Contains(t, got.Timeline[1].Why, "cannot retry")
				require.Contains(t, got.Timeline[len(got.Timeline)-1].Why, "1 alternatives skipped")
				for _, step := range got.Timeline {
					require.NotContains(t, step.Action, "retry")
				}
			} else {
				require.Contains(t, got.Detail, "retry / recover / inspect-payment")
				require.Contains(t, got.Timeline[len(got.Timeline)-1].Why, "2 completed paths")
			}
			if saved != nil {
				require.Equal(t, saved, got.Timeline)
			}
			saved = got.Timeline
		}
	}
}

func TestSimulatedPendingNeedsEvidence(t *testing.T) {
	delay := observation{Facts: []string{"unavailable", "pending", "simulate-pending"}, State: map[string]uint16{"actor": 1, "goal": 1, "pending": 1, "permission": 1, "personality": 2}}
	require.True(t, delay.valid())
	for key, value := range delay.State {
		delete(delay.State, key)
		require.False(t, delay.valid(), key)
		delay.State[key] = value
	}
	root := observation{Facts: []string{"synthetic"}, Offers: []string{"submit"}}
	for _, history := range [][]observation{{delay}, {root, delay, delay}, {{Facts: []string{"synthetic", "local"}}, delay}} {
		actions, _ := nextActions(history)
		require.Empty(t, actions)
	}
	delay.Offers = []string{"retry"}
	require.False(t, delay.valid())
}

func TestRepeatedDelayDoesNotLeaveCheckpointHole(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX adapter")
	}
	script := `root='{"facts":["synthetic"],"offers":["submit","option-1","option-2","option-3","option-4","option-5","option-6","option-7","option-8"]}'
delay='{"facts":["simulate-pending","pending","unavailable"],"state":{"actor":1,"goal":1,"pending":1,"permission":0,"personality":1}}'
node='{"facts":["ready"],"offers":["option-1","option-2","option-3","option-4","option-5","option-6","option-7","option-8"]}'
case "$#/$2" in
1/) echo "[$root]" ;;
2/submit) echo "[$root,$delay]" ;;
3/submit) echo "[$root,$delay,$delay]" ;;
2/*) echo "[$root,$node]" ;;
3/*) printf '[%s,%s,{"facts":["ready"],"verdict":"pass"}]' "$root" "$node" ;;
esac`
	r := Runner{Root: t.TempDir(), CacheDir: t.TempDir(), CacheKey: make([]byte, cacheKeySize), RepoID: "test", ReadCache: true}
	require.NoError(t, os.WriteFile(filepath.Join(r.Root, "adapter"), []byte(script), 0600))
	spec := Spec{Name: "pending", Command: "sh", Args: []string{"adapter", "--af-journey-v1"}, Inputs: []string{"adapter"}, Timeout: time.Minute}
	first := r.Run(t.Context(), []Spec{spec})[0]
	require.Contains(t, first.Detail, "still has pending work")
	second := r.Run(t.Context(), []Spec{spec})[0]
	require.Equal(t, VerdictBlocked, second.Verdict)
	require.Contains(t, second.CacheNote, "Resumed 64")
	require.Contains(t, second.Timeline[len(second.Timeline)-1].Why, "64 completed paths")
}

func TestWideJourneyYieldsToOldestSibling(t *testing.T) {
	queue := make([]branch, maxPrefixes)
	queue[0].path = []string{"submit"}
	queue[1].path = []string{"reload"}
	for depth := 1; depth <= 8; depth++ {
		require.Len(t, queue[0].path, depth)
		if depth > 1 {
			require.Equal(t, "wait", queue[0].path[depth-1])
		}
		queue = queue[0].expand(queue[1:], nil, []string{"wait", "retry"})
	}
	require.Equal(t, []string{"reload"}, queue[0].path)
	require.Len(t, queue, maxPrefixes+8)
	require.Equal(t, []string{"submit", "retry"}, queue[maxPrefixes-1].path)
}

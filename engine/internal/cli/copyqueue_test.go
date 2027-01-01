package cli

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/report"
)

type memoryCopies map[string][]byte

func (s memoryCopies) ResumeCopies(key string) []byte { return s[key] }
func (s memoryCopies) SaveCopies(key string, body []byte) bool {
	s[key] = body
	return true
}

func TestCopyQueueThirdRoute(t *testing.T) {
	m := orderCopy().m
	opts := CheckOptions{Scope: "app", Attempts: 1}
	var paths []check.CompletedPath
	for _, action := range []string{"option-1", "option-2", "option-3", "option-4", "option-5"} {
		paths = append(paths, check.CompletedPath{Actions: []string{"option-1", action},
			Observations: []string{pathID("root"), pathID("first"), pathID(action)}, Verdict: check.VerdictPass})
	}
	store := memoryCopies{}
	var calls []string
	confirm := func(f *journeyFile) error {
		action := f.Path.Actions[1]
		calls = append(calls, action)
		f.Format = copiedFormat
		f.Copy = &copyEvidence{Attempts: 1, Setup: setupID(m), Anchor: pathID("anchor"),
			Browser:    []string{"task " + pathID("order-submit") + " attempt 1", "done expectation-met"},
			copyResult: copyResult{Decisions: pathID(action), Verdict: report.VerdictPass, Notifications: []string{"pending", "matched"}}}
		if action == "option-3" {
			f.Copy.Verdict = report.VerdictFail
			f.Copy.Notifications[1] = "wrong recipient"
		}
		return nil
	}
	var full decisionFile
	for i, want := range []struct {
		started, resumed, completed, pending int
		verdict                              string
	}{
		{2, 0, 2, 3, report.VerdictBlocked},
		{2, 2, 4, 1, report.VerdictFail},
		{1, 4, 5, 0, report.VerdictFail},
	} {
		var p copyProgress
		p.run(paths, store, "same", "order-bank", opts, m, confirm)
		full = decisionFile{Verdict: report.VerdictPass}
		p.apply(&full)
		require.Equal(t, want.started, p.Started, i)
		require.Equal(t, want.resumed, p.Resumed)
		require.Equal(t, want.completed, p.Completed)
		require.Equal(t, want.pending, p.Pending)
		require.Equal(t, want.verdict, full.Verdict)
	}
	require.Equal(t, []string{"option-1", "option-2", "option-3", "option-4", "option-5"}, calls)
	require.Empty(t, copyDifference(full.Routes, full.Routes))
	require.NotEmpty(t, copyDifference(full.Routes, full.Routes[:4]))
	historical := full.Routes[2]
	old := *historical.Copy
	historical.Copy = &old
	old.Setup = pathID("old manifest")
	require.True(t, historical.validRoute(opts, "order-bank"))
	require.False(t, historical.validCopy(m, opts, "order-bank"))
	old.Setup = "private"
	require.False(t, historical.validRoute(opts, "order-bank"))
	fixed := full.Routes[2]
	copy := *fixed.Copy
	copy.Verdict = report.VerdictPass
	copy.Notifications = []string{"pending", "matched"}
	fixed.Copy = &copy
	after := append([]journeyFile(nil), full.Routes...)
	after[2] = fixed
	diff := copyDifference(full.Routes, after)
	require.Contains(t, diff, "isolated route 3")
	require.Contains(t, diff, "expected wrong recipient, got matched")
	var uncached copyProgress
	uncached.run(paths, nil, "", "order-bank", opts, m, confirm)
	require.Zero(t, uncached.Pending)
	require.Equal(t, len(paths), uncached.Started)
	require.Equal(t, full.Routes, uncached.Results)
	results := uncached.checks()
	require.Equal(t, check.VerdictFail, results[2].Verdict)
	require.Contains(t, results[2].Detail, "wrong recipient")
	require.Equal(t, check.VerdictPass, results[0].Verdict)
	var changed copyProgress
	changed.run(paths, store, "changed", "order-bank", opts, m, func(*journeyFile) error { return errors.New("interrupted") })
	require.Zero(t, changed.Resumed)
	require.Zero(t, changed.Completed)
	require.Equal(t, 5, changed.Pending)
	require.Equal(t, paths[0], *changed.Unverified)
}

func TestBlockedDelivery(t *testing.T) {
	results := []check.Result{{Verdict: check.VerdictPass}, {Verdict: check.VerdictBlocked}}
	require.True(t, blockedDelivery(results))
	results[1].Verdict = check.VerdictFail
	require.False(t, blockedDelivery(results))
}

func TestOrdinaryDeliveryPlan(t *testing.T) {
	m := orderCopy().m
	for _, command := range []string{"af test", "af ci"} {
		full := everything(m, false)
		isolated, name := deliveryPlan(m, full, checkOptions{command: command})
		require.Equal(t, "order-bank", name)
		require.Equal(t, []string{"order-submit", "order-bank", "order-count", "order-delivery"}, isolated.Only)
		full.Checks = []string{"order-bank"}
		_, name = deliveryPlan(m, full, checkOptions{command: command})
		require.Empty(t, name)
	}
}

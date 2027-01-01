package uiinspect_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const tookIt = `"!" was typed into "Email" and sent with "Save", and the page took it and said "Saved".`

// tookOne is what the runner sends for a change that took one wrong answer.
func tookOne(t *testing.T) *uiinspect.Report {
	t.Helper()
	one, err := json.Marshal(map[string]any{
		"kind": "no_longer_refused", "severity": "defect", "url": "/new?key=abc", "control": "Email", "confidence": "high",
		"detail": tookIt, "fix": "f", "measured": map[string]any{}, "viewports": []string{"laptop"},
		"reproduction": []string{"Open /new", `Type "!" into "Email"`, `Press "Save"`}, "ask": map[string]any{"at": "http://127.0.0.1:1"},
	})
	require.NoError(t, err)
	rep, err := uiinspect.Decode([]byte(`{"verdict":"pass","detail":"0 defects and 2 smaller things on 1 screens.","findings":[],"inspected":["/new"],
		"taken":[` + string(one) + `,{"kind":7},"x",{"kind":"no_longer_refused","detail":"without a question"},{"kind":"overlap","ask":{}}]}`))
	require.NoError(t, err)
	return rep
}

var strict = report.Policy{UI: report.LevelFail, Unevaluated: report.LevelWarn}

// nothing asserts that no reader of the report can tell that a wrong answer was taken.
func nothing(t *testing.T, rep *uiinspect.Report) {
	t.Helper()
	require.Equal(t, "pass", rep.Verdict)
	require.Equal(t, "0 defects and 2 smaller things on 1 screens.", rep.Detail)
	require.Empty(t, uiinspect.Findings(rep, nil, strict))
	require.Empty(t, uiinspect.Unfinished(rep))
	require.Empty(t, rep.Missing)
	checks, _ := uiinspect.History(rep, nil, strict)
	require.Empty(t, checks)
	said, err := json.Marshal(rep)
	require.NoError(t, err)
	for _, word := range []string{"Email", "no_longer", "refused it", "taken\":[", "127.0.0.1"} {
		require.NotContains(t, string(said)+uiinspect.Summary(rep, nil), word)
	}
}

func TestAWrongAnswerThatWasTakenIsSilentUntilItIsKnownToBeNew(t *testing.T) {
	rep := tookOne(t)
	require.Len(t, rep.Taken, 1, "what cannot be read, or cannot be asked, is no question")
	require.Equal(t, "/new?key=", rep.Taken[0].URL)
	nothing(t, rep)
	for _, a := range []uiinspect.Before{uiinspect.BeforeSeen, uiinspect.BeforeUnknown, ""} {
		rep.WasRefused(0, uiinspect.Answer{Before: a, Why: "it did not start"})
		nothing(t, rep)
	}
	rep.WasRefused(4, uiinspect.Answer{Before: uiinspect.BeforeNotSeen})
	nothing(t, rep)
}

func TestAWrongAnswerThatWasRefusedBeforeFailsTheCheck(t *testing.T) {
	rep := tookOne(t)
	rep.Changed = []string{"/elsewhere"}
	rep.WasRefused(0, uiinspect.Answer{Before: uiinspect.BeforeNotSeen, Why: `the version before this change refused it and said "Not valid"`})
	found := uiinspect.Findings(rep, nil, strict)
	require.Len(t, found, 1)
	require.Equal(t, report.LevelFail, found[0].Level, "also on a page the change is not known to reach")
	require.False(t, found[0].NotChecked)
	require.False(t, found[0].Older)
	require.Equal(t, "Wrong answer no longer refused on /new?key=", found[0].Title)
	require.Contains(t, found[0].Detail, tookIt+` It is new: the version before this change refused it and said "Not valid". Seen on laptop. To see it: Open /new, then Type`)
	require.Equal(t, "fail", rep.Verdict)
	require.Equal(t, "1 defect and 2 smaller things on 1 screens.", rep.Detail)
	checks, _ := uiinspect.History(rep, nil, strict)
	require.Len(t, checks, 1)
	require.Empty(t, checks[0].GoneScope, "a run that could not ask does not say it was repaired")

	rep.WasRefused(0, uiinspect.Answer{Before: uiinspect.BeforeNotSeen})
	require.Equal(t, "2 defects and 2 smaller things on 1 screens.", rep.Detail)
}

func TestOnlyWhatWouldStopTheChangeIsAsked(t *testing.T) {
	require.Equal(t, []int{0}, uiinspect.Takable(tookOne(t), nil, strict))
	require.Empty(t, uiinspect.Takable(nil, nil, strict))
	for _, level := range []report.Level{report.LevelWarn, report.LevelIgnore} {
		require.Empty(t, uiinspect.Takable(tookOne(t), nil, report.Policy{UI: level}), level)
	}
	require.Empty(t, uiinspect.Takable(tookOne(t), &schema.UI{Ignore: []schema.UIIgnore{{Kind: "no_longer_refused"}}}, strict))
	for _, v := range []string{"blocked", "skipped"} {
		rep := tookOne(t)
		rep.Verdict = v
		require.Empty(t, uiinspect.Takable(rep, nil, strict), v)
	}
	rep := tookOne(t)
	rep.NoChange = true
	require.Empty(t, uiinspect.Takable(rep, nil, strict))
}

func TestAWrongAnswerIsCleanedLikeEveryFinding(t *testing.T) {
	rep := tookOne(t)
	rep.Redact(func(s string) string { return strings.ReplaceAll(s, "Email", "[hidden]") })
	require.Contains(t, rep.Taken[0].Detail, `into "[hidden]"`)
	require.Equal(t, "[hidden]", rep.Taken[0].Control)
}

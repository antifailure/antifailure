package uiinspect_test

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func answered(kind string, before uiinspect.Before) *uiinspect.Report {
	f := finding(kind, "defect", "/a")
	f.Before = &uiinspect.Answer{Before: before, Why: "the reason"}
	return &uiinspect.Report{Verdict: "fail", Findings: []uiinspect.Finding{f}}
}

func TestOnlyWhatTheTargetBranchShowsTooIsLetOff(t *testing.T) {
	for _, tc := range []struct {
		kind   string
		before uiinspect.Before
		level  report.Level
		says   string
	}{
		{"uncaught_error", uiinspect.BeforeSeen, report.LevelWarn, "It was there before this change"},
		{"low_contrast", uiinspect.BeforeSeen, report.LevelWarn, "It was there before this change"},
		{"uncaught_error", uiinspect.BeforeNotSeen, report.LevelFail, "It is new: the reason."},
		{"low_contrast", uiinspect.BeforeNotSeen, report.LevelFail, "It is new: the reason."},
		{"uncaught_error", uiinspect.BeforeUnknown, report.LevelWarn, "is not known, because the reason."},
		{"control_covered", uiinspect.BeforeUnknown, report.LevelWarn, "is not known, because the reason."},
		{"double_submit", uiinspect.BeforeUnknown, report.LevelWarn, "is not known, because the reason."},
		{"gone_on_phone", uiinspect.BeforeUnknown, report.LevelWarn, "is not known, because the reason."},
		{"low_contrast", uiinspect.BeforeUnknown, report.LevelWarn, "is not known, because the reason."},
		{"page_overflow", uiinspect.BeforeUnknown, report.LevelWarn, "is not known, because the reason."},
	} {
		got := uiinspect.Findings(answered(tc.kind, tc.before), nil, report.Configure(nil))
		require.Len(t, got, 1)
		require.Equal(t, tc.level, got[0].Level, "%s %s", tc.kind, tc.before)
		require.Contains(t, got[0].Detail, tc.says)
		older := tc.before == uiinspect.BeforeSeen
		require.Equal(t, older, got[0].Older, "%s %s", tc.kind, tc.before)
		require.True(t, got[0].FromPage)
		data, err := json.Marshal(got[0])
		require.NoError(t, err)
		require.Equal(t, older, strings.Contains(string(data), `"older":true`))
		require.NotContains(t, string(data), `"older":false`)
		// What does not work, and may be older, has no answer. It is never a pass.
		require.Equal(t, tc.before == uiinspect.BeforeUnknown && tc.kind != "low_contrast" && tc.kind != "page_overflow", got[0].NotChecked, "%s %s", tc.kind, tc.before)
	}
}

// What only looks wrong is a warning. It is open only when another finding holds the change.
func TestWhatLooksWrongAndWasNotComparedIsOpenForOneReason(t *testing.T) {
	first := func(aside uiinspect.Aside, other uiinspect.Before) report.Finding {
		r := answered("low_contrast", uiinspect.BeforeUnknown)
		r.Findings[0].Before.Aside = aside
		f := finding("server_error", "defect", "/b")
		f.Before = &uiinspect.Answer{Before: other, Why: "the other"}
		r.Findings = append(r.Findings, f)
		got := uiinspect.Findings(r, nil, report.Configure(nil))
		require.Len(t, got, 2, "nothing is dropped")
		require.Contains(t, got[0].Detail, "is not known, because the reason.")
		return got[0]
	}
	for _, tc := range []struct {
		aside uiinspect.Aside
		other uiinspect.Before
		open  bool
	}{
		{uiinspect.AsideOther, uiinspect.BeforeNotSeen, true},
		// Nothing in this report is new, so nothing else holds the change.
		{uiinspect.AsideOther, uiinspect.BeforeSeen, false},
		{uiinspect.AsideOther, uiinspect.BeforeUnknown, false},
		{"", uiinspect.BeforeNotSeen, false},
		{"something else", uiinspect.BeforeNotSeen, false},
	} {
		got := first(tc.aside, tc.other)
		require.False(t, got.Older, "%s %s", tc.aside, tc.other)
		require.Equal(t, tc.open, got.NotChecked, "%s %s", tc.aside, tc.other)
		require.Equal(t, report.LevelWarn, got.Level, "%s %s", tc.aside, tc.other)
	}
	// An answer is not set aside, whatever else it says.
	r := answered("uncaught_error", uiinspect.BeforeNotSeen)
	r.Findings[0].Before.Aside = uiinspect.AsideOther
	got := uiinspect.Findings(r, nil, report.Configure(nil))
	require.Equal(t, report.LevelFail, got[0].Level)
	require.False(t, got[0].NotChecked)
}

// The runner is told which findings only look wrong, because those need more to be new.
func TestTheQuestionSaysWhatOnlyLooksWrong(t *testing.T) {
	r := &uiinspect.Report{Findings: []uiinspect.Finding{finding("dead_control", "defect", "/a"), finding("layout_shift", "defect", "/b")}}
	for i, want := range []string{`{"key":"0","ask":{"kind":"x"}}`, `{"key":"1","ask":{"kind":"x"},"looks":true}`} {
		r.Findings[i].Ask = json.RawMessage(`{"kind":"x"}`)
		got, err := json.Marshal(uiinspect.Ask(r, i))
		require.NoError(t, err)
		require.Equal(t, want, string(got))
	}
}

func TestTheReasonForSettingAsideIsRead(t *testing.T) {
	got := uiinspect.DecodeAnswers([]byte(`{"answers":[{"key":"2","answer":"no answer","why":"x","aside":"another is new"},{"key":"3","answer":"no answer","why":"x"}]}`))
	require.Equal(t, uiinspect.AsideOther, got["2"].Aside)
	require.Empty(t, got["3"].Aside)
}

func TestWithoutAComparisonEverythingBlocksAndTheReasonIsSaid(t *testing.T) {
	const reason = "the change touches the manifest"
	notAsked := func(kinds ...string) *uiinspect.Report {
		r := &uiinspect.Report{Verdict: "fail", NotCompared: reason}
		for i, kind := range kinds {
			r.Findings = append(r.Findings, finding(kind, "defect", fmt.Sprintf("/%d", i)))
		}
		return r
	}
	r := notAsked("low_contrast", "uncaught_error", "page_overflow")
	got := uiinspect.Findings(r, nil, report.Configure(nil))
	require.Len(t, got, 3)
	for _, f := range got {
		require.Equal(t, report.LevelFail, f.Level, f.Rule)
		require.False(t, f.Older, f.Rule)
		require.True(t, f.NotChecked, f.Rule)
		require.Contains(t, f.Detail, "Nobody knows whether this change made it, because the target branch was not asked.", f.Rule)
		require.NotContains(t, f.Detail, reason, "the reason holds for all of them, and is said once")
	}
	said := uiinspect.NotAsked(r)
	require.Len(t, said, 1)
	require.Equal(t, report.ComparisonNotMade, said[0].Check)
	require.Contains(t, said[0].Reason, reason+". Look at each problem")
	require.Empty(t, uiinspect.Unfinished(r), "the inspection itself came to its end")

	// Two web services have one target branch, and so one reason. Another is said too.
	r.Also = []*uiinspect.Report{notAsked("low_contrast"), {NotCompared: "the seed does not run"}}
	require.Len(t, uiinspect.NotAsked(r), 2)
	require.Empty(t, uiinspect.NotAsked(nil))

	// The settings of the project, and a run that never compares, are as before.
	r = notAsked("uncaught_error")
	warned := uiinspect.Findings(r, nil, report.Configure(&schema.Policy{UI: schema.PolicyWarn}))
	require.Equal(t, report.LevelWarn, warned[0].Level)
	require.False(t, warned[0].NotChecked)
	require.Empty(t, uiinspect.Findings(r, nil, report.Configure(&schema.Policy{UI: schema.PolicyIgnore})))
	require.Empty(t, uiinspect.Findings(r, &schema.UI{Ignore: []schema.UIIgnore{{Kind: "uncaught_error", Reason: "known"}}}, report.Configure(nil)))
	r.NotCompared = ""
	alone := uiinspect.Findings(r, nil, report.Configure(nil))
	require.Equal(t, report.LevelFail, alone[0].Level)
	require.False(t, alone[0].NotChecked)
	require.NotContains(t, alone[0].Detail, "target branch")
	require.Empty(t, uiinspect.NotAsked(r))
}

func TestAnUncheckedProblemIsNeverOlder(t *testing.T) {
	r := answered("uncaught_error", uiinspect.BeforeSeen)
	r.Unruled = []string{"script.example.test"}
	r.Findings[0].Measured = map[string]any{"without": r.Unruled[0]}
	got := uiinspect.Findings(r, nil, report.Configure(nil))
	require.Len(t, got, 1)
	require.True(t, got[0].NotChecked)
	require.False(t, got[0].Older)
	run := report.Run{InterfaceInspected: true, Findings: got}
	require.Equal(t, report.MayMergeUnknown, run.Answer().MayMerge)
	require.NotContains(t, run.Markdown(), "Older problems")
}

func TestAWarningAloneDoesNotProveTheProblemIsOlder(t *testing.T) {
	r := answered("low_contrast", uiinspect.BeforeSeen)
	r.Findings = append(r.Findings, finding("page_overflow", "defect", "/b"))
	policy := report.Configure(&schema.Policy{UI: schema.PolicyWarn})
	got := uiinspect.Findings(r, nil, policy)
	require.Len(t, got, 2)
	require.True(t, got[0].Older)
	require.False(t, got[1].Older)
	run := report.Run{InterfaceInspected: true, Findings: got}
	require.Equal(t, report.VerdictWarn, run.Verdict())
	require.Contains(t, run.Comment(), "1 warning, 1 older problem")
}

func TestOnlyTheNewProblemStopsTheMerge(t *testing.T) {
	r := answered("low_contrast", uiinspect.BeforeSeen)
	r.Findings = append(r.Findings, answered("dead_control", uiinspect.BeforeNotSeen).Findings[0])
	policy := report.Configure(nil)
	run := report.Run{InterfaceInspected: true, Findings: uiinspect.Findings(r, nil, policy)}
	require.Len(t, run.Findings, 2)
	fail, warn := run.Counts()
	require.Equal(t, 1, fail)
	require.Zero(t, warn)
	require.Equal(t, report.VerdictFail, run.Verdict())
	require.Equal(t, report.MayMergeNo, run.Answer().MayMerge)
	require.Equal(t, "Dead control on /a", run.Headline())
	above, below, ok := strings.Cut(run.Comment(), "<details>")
	require.True(t, ok)
	require.Contains(t, above, "Not ready to merge")
	require.Contains(t, above, "1 problem to fix.")
	require.Contains(t, above, "ui.dead_control")
	require.NotContains(t, above, "ui.low_contrast")
	require.Contains(t, below, "ui.low_contrast")
	require.NotContains(t, below, "ui.dead_control")
	require.NotContains(t, below, "**Warnings**")
}

func TestTheReasonIsCleanedLikeEveryOtherText(t *testing.T) {
	r := &uiinspect.Report{NotCompared: "the change touches hidden.env"}
	r.Redact(func(s string) string { return strings.ReplaceAll(s, "hidden", "[redacted]") })
	require.Equal(t, "the change touches [redacted].env", r.NotCompared)
}

func TestAStoppedInspectionSaysWhy(t *testing.T) {
	r, err := uiinspect.Decode([]byte(`{"verdict":"blocked","detail":"The inspection stopped: the page did not answer within 32 seconds. 0 defects","stopped":"the page did not answer within 32 seconds."}`))
	require.NoError(t, err)
	require.Equal(t, []string{"The inspection of the interface stopped before the end: the page did not answer within 32 seconds"}, uiinspect.Unfinished(r))
	r.Stopped = ""
	require.Equal(t, []string{"The inspection of the interface stopped before the end"}, uiinspect.Unfinished(r))
}

func TestAnAnswerNeverMakesAnythingWorse(t *testing.T) {
	r := answered("uncaught_error", uiinspect.BeforeNotSeen)
	require.Equal(t, report.LevelWarn, uiinspect.Findings(r, nil, report.Configure(&schema.Policy{UI: schema.PolicyWarn}))[0].Level)
}

func TestOnlyWhatWouldFailIsAskedAndWhatBreaksComesFirst(t *testing.T) {
	r := &uiinspect.Report{Verdict: "fail", Changed: []string{"/a"}, Findings: []uiinspect.Finding{
		finding("page_overflow", "defect", "/a"), finding("uncaught_error", "defect", "/a"), finding("low_contrast", "advice", "/a"),
		finding("uncaught_error", "defect", "/elsewhere"), finding("dead_control", "defect", "/a"), finding("blank_page", "defect", "/a"),
	}}
	cfg := &schema.UI{Ignore: []schema.UIIgnore{{Kind: "dead_control", Reason: "known"}}}
	require.Equal(t, []int{1, 5, 0}, uiinspect.Blocking(r, cfg, report.Configure(nil)))
	require.Empty(t, uiinspect.Blocking(r, cfg, report.Configure(&schema.Policy{UI: schema.PolicyWarn})))
	require.Empty(t, uiinspect.Blocking(nil, nil, report.Configure(nil)))
	r.NoChange = true
	require.Empty(t, uiinspect.Blocking(r, cfg, report.Configure(nil)))
}

// The question holds addresses as the page has them, with what they carry.
func TestTheQuestionReachesNoReport(t *testing.T) {
	r, err := uiinspect.Decode([]byte(`{"verdict":"fail","findings":[{"kind":"dead_control","severity":"defect","url":"/a","ask":{"page":"/a?token=not-for-anybody"}}]}`))
	require.NoError(t, err)
	require.JSONEq(t, `{"page":"/a?token=not-for-anybody"}`, string(r.Findings[0].Ask))
	r.Redact(func(s string) string { return s })
	out, err := json.Marshal([]any{r, uiinspect.Findings(r, nil, report.Configure(nil))})
	require.NoError(t, err)
	require.NotContains(t, string(out), "not-for-anybody")
	require.NotContains(t, fmt.Sprintf("%v", uiinspect.Findings(r, nil, report.Configure(nil))), "not-for-anybody")
}

func TestAnAnswerNobodyCanReadIsNone(t *testing.T) {
	got := uiinspect.DecodeAnswers([]byte(`{"answers":[{"key":"0","answer":"seen"},{"key":"1","answer":"not seen","why":"it was gone"},7,{"answer":"seen"},{"key":"2","answer":"perhaps"}]}`))
	require.Equal(t, map[string]uiinspect.Answer{
		"0": {Before: uiinspect.BeforeSeen, Why: "the runner did not say why"},
		"1": {Before: uiinspect.BeforeNotSeen, Why: "it was gone"},
		"2": {Before: uiinspect.BeforeUnknown, Why: "the runner did not say why"},
	}, got)
	require.Empty(t, uiinspect.DecodeAnswers([]byte(`null`)))
	require.Empty(t, uiinspect.DecodeAnswers([]byte(`{"answers":`)))
}

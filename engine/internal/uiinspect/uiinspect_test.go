package uiinspect_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func finding(kind, severity, url string) uiinspect.Finding {
	return uiinspect.Finding{Kind: kind, Severity: severity, URL: url, Detail: "It broke.", Fix: "Mend it."}
}

func levels(r *uiinspect.Report, cfg *schema.UI, policy *schema.Policy) map[string]report.Level {
	out := map[string]report.Level{}
	for _, f := range uiinspect.Findings(r, cfg, report.Configure(policy)) {
		out[f.Rule+" "+f.Where] = f.Level
	}
	return out
}

func TestADefectFailsOnlyWhereTheChangeReaches(t *testing.T) {
	r := &uiinspect.Report{Verdict: "fail", Changed: []string{"/orders/[id]"}, Findings: []uiinspect.Finding{
		finding("text_clipped", "defect", "/orders/17"),
		finding("text_overlap", "defect", "/settings"),
		finding("low_contrast", "advice", "/orders/17"),
	}}
	walked := finding("uncaught_error", "defect", "/billing")
	walked.Measured = map[string]any{"walk": "/orders/:id > Refund > Billing"}
	r.Findings = append(r.Findings, walked)
	want := map[string]report.Level{
		"ui.text_clipped /orders/17": report.LevelFail,
		"ui.text_overlap /settings":  report.LevelWarn,
		"ui.low_contrast /orders/17": report.LevelWarn,
		"ui.uncaught_error /billing": report.LevelFail,
	}
	require.Equal(t, want, levels(r, nil, nil))

	r.Changed = nil
	require.Equal(t, report.LevelFail, levels(r, nil, nil)["ui.text_overlap /settings"], "nothing says what changed, so nothing is excused")
	require.Equal(t, report.LevelWarn, levels(r, nil, &schema.Policy{UI: schema.PolicyWarn})["ui.text_clipped /orders/17"])
	require.Empty(t, levels(r, nil, &schema.Policy{UI: schema.PolicyIgnore}))
}

func TestAnInspectionThatDidNotHappenIsNotAPass(t *testing.T) {
	require.Equal(t, map[string]report.Level{"ui.unverified ": report.LevelFail}, levels(nil, nil, nil))
	require.Equal(t, map[string]report.Level{"ui.unverified ": report.LevelFail}, levels(&uiinspect.Report{Verdict: "blocked"}, nil, nil))
	require.Empty(t, levels(&uiinspect.Report{Verdict: "skipped"}, nil, nil), "an application with no pages owes nobody an interface")
}

// The runner found one defect and was stopped before the rest. The defect is
// accepted, on another page, or real, and in none of these was the change judged.
func TestAnInspectionStoppedBeforeItsEndIsNotAPass(t *testing.T) {
	r, err := uiinspect.Decode([]byte(`{"verdict":"fail","detail":"Too slow.","unfinished":["using /b"],"changed":[],"findings":[{"kind":"text_clipped","severity":"defect","url":"/a"}]}`))
	require.NoError(t, err)
	require.False(t, r.Inspected())
	accepted := &schema.UI{Ignore: []schema.UIIgnore{{Kind: "text_clipped", Reason: "a marquee"}}}
	require.Equal(t, map[string]report.Level{"ui.unverified ": report.LevelFail}, levels(r, accepted, nil))
	require.Equal(t, map[string]report.Level{"ui.unverified ": report.LevelFail, "ui.text_clipped /a": report.LevelFail}, levels(r, nil, nil), "what was seen is still said")
	r.Unfinished = nil
	require.True(t, r.Inspected())
	require.Empty(t, levels(r, accepted, nil), "the control: finished, it passes")
}

// Another machine might not have had the time to find it, so it is shown and
// the check does not turn on it.
func TestWhatOnlyTheTimeLeftOverFoundIsAWarning(t *testing.T) {
	r, err := uiinspect.Decode([]byte(`{"verdict":"pass","findings":[{"kind":"dead_control","severity":"defect","url":"/a","extra":true,"detail":"It is dead."},{"kind":"dead_control","severity":"defect","url":"/b"}]}`))
	require.NoError(t, err)
	require.Equal(t, map[string]report.Level{"ui.dead_control /a": report.LevelWarn, "ui.dead_control /b": report.LevelFail}, levels(r, nil, nil))
	require.Contains(t, uiinspect.Findings(r, nil, report.Configure(nil))[0].Detail, "does not fail this one")
}

func TestAnAcceptedFindingIsQuietAndCounted(t *testing.T) {
	r := &uiinspect.Report{Verdict: "fail", Findings: []uiinspect.Finding{finding("text_clipped", "defect", "/a"), finding("text_clipped", "defect", "/b")}}
	cfg := &schema.UI{Ignore: []schema.UIIgnore{{Kind: "text_clipped", Path: "/a", Reason: "a marquee"}}}
	require.Equal(t, map[string]report.Level{"ui.text_clipped /b": report.LevelFail}, levels(r, cfg, nil))
	require.Contains(t, uiinspect.Summary(r, cfg), "1 accepted by the manifest")
}

func TestOneUnreadableFindingDoesNotTakeTheOthers(t *testing.T) {
	r, err := uiinspect.Decode(json.RawMessage(`{"verdict":"fail","map":{"states":3},"findings":[{"kind":"text_clipped","severity":"defect","url":"/a"},{"kind":7},{"kind":"dead_control","severity":"defect","url":"/b"}]}`))
	require.NoError(t, err)
	require.Len(t, r.Findings, 2)
	require.Equal(t, 3, r.Map.States)
	require.Contains(t, r.Missing[0], "1 findings")
	none, err := uiinspect.Decode(nil)
	require.NoError(t, err)
	require.Nil(t, none)
}

func TestNoFieldCarriesASecretAddress(t *testing.T) {
	const link = "http://127.0.0.1:4000/callback?token=s3cr3t-value"
	q := func(s string) string { return `"` + s + `"` }
	raw := `{"verdict":"fail","detail":` + q(link) + `,"pages":[` + q(link) + `],"missing":[` + q(link) + `],"unfinished":[` + q(link) + `],"leftOut":` + q(link) + `,
	  "map":{"flows":[` + q(link) + `],"unreached":[` + q(link) + `],"refused":[` + q(link) + `]},"walks":{"ended":` + q(link) + `},
	  "findings":[{"kind":"x","url":` + q(link) + `,"control":` + q(link) + `,"condition":` + q(link) + `,"detail":` + q(link) + `,"fix":` + q(link) + `,
	    "viewports":[` + q(link) + `],"reproduction":[` + q(link) + `],"measured":{"walk":` + q(link) + `,"n":3,"nested":{"a":` + q(link) + `}}}]}`
	r, err := uiinspect.Decode(json.RawMessage(raw))
	require.NoError(t, err)
	out, err := json.Marshal(r)
	require.NoError(t, err)
	require.NotContains(t, string(out), "s3cr3t-value")
	require.Contains(t, string(out), "/callback", "the page is still named")
	require.EqualValues(t, 3, r.Findings[0].Measured["n"])
}

func TestAChangeIsFollowedToThePagesThatUseIt(t *testing.T) {
	root := t.TempDir()
	for name, body := range map[string]string{
		"app/layout.tsx":              `import "./globals.css"; export default function L() {}`,
		"app/globals.css":             `body{}`,
		"app/orders/page.tsx":         `import { Table } from "@/components/table"`,
		"app/team/layout.tsx":         `import Side from "./side"`,
		"app/team/side.tsx":           `export default 1`,
		"app/team/page.tsx":           `export default 1`,
		"app/team/roles/page.tsx":     `export default 1`,
		"components/table.tsx":        `import { Cell } from './cell.js'`,
		"components/cell.ts":          `export const Cell = 1`,
		"node_modules/x/app/page.tsx": `import "../../../components/cell"`,
	} {
		p := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	}
	page := func(pattern, source string) coverage.Route {
		return coverage.Route{Kind: coverage.KindPage, Method: "GET", Pattern: pattern, Source: source}
	}
	routes := []coverage.Route{page("/orders", "app/orders/page.tsx"), page("/team", "app/team/page.tsx"), page("/team/roles", "app/team/roles/page.tsx")}
	for changed, want := range map[string][]string{
		"components/cell.ts":  {"/orders"},
		"app/team/side.tsx":   {"/team", "/team/roles"},
		"app/team/page.tsx":   {"/team"},
		"app/globals.css":     {"/orders", "/team", "/team/roles"},
		"server/billing.py":   nil,
		"components/gone.tsx": nil,
	} {
		got, note := uiinspect.ChangedRoutes(root, []string{changed}, routes)
		require.Equalf(t, want, got, "%s", changed)
		require.Equalf(t, want == nil, note != "", "%s: a change tied to no page says so", changed)
	}
}

func TestAKindIsNamedInWords(t *testing.T) {
	for kind, want := range map[string]string{
		"enter_does_another": "Enter presses the wrong button on /profile",
		"dead_control":       "Dead control on /profile",
	} {
		require.Equal(t, want, uiinspect.Title(finding(kind, "defect", "/profile")))
	}
}

// A button can be named with a terminal's own commands, and a report is printed
// in one.
func TestNoFieldCarriesATerminalCommand(t *testing.T) {
	evil := `Save\u001b[2J\u001b]0;owned\u0007\u202e now`
	r, err := uiinspect.Decode([]byte(`{"verdict":"fail","detail":"` + evil + `","missing":["` + evil + `"],"findings":[{"kind":"dead_control","severity":"defect","url":"/a","control":"` + evil + `","detail":"` + evil + `","fix":"` + evil + `","reproduction":["` + evil + `"]}]}`))
	require.NoError(t, err)
	require.Len(t, r.Findings, 1)
	f := r.Findings[0]
	for _, got := range append([]string{r.Detail, f.Control, f.Detail, f.Fix}, append(r.Missing, f.Reproduction...)...) {
		require.Contains(t, got, "Save")
		require.NotRegexp(t, "[\x00-\x1f\x7f\u202e]", got)
	}
}

// Stripe is blocked here on purpose. An application that says so is right, and
// one that falls over is not, and neither is told that nothing was in its way.
func TestAnErrorWhileACallWasKeptInSaysSo(t *testing.T) {
	at := time.UnixMilli(1_766_000_000_000)
	level := func(status int, refused ...uiinspect.Refusal) (report.Level, string) {
		f := finding("server_error", "defect", "/plan")
		f.Detail = "POST /pay answered, with nothing made to fail on purpose."
		f.Measured = map[string]any{"status": float64(status), "at": float64(at.UnixMilli())}
		got := uiinspect.Findings(&uiinspect.Report{Verdict: "fail", Refused: refused, Findings: []uiinspect.Finding{f}}, nil, report.Configure(nil))
		require.Len(t, got, 1)
		return got[0].Level, got[0].Detail
	}
	before := uiinspect.Refusal{Host: "api.stripe.com", At: at.Add(-time.Second)}

	l, detail := level(502, before)
	require.Equal(t, report.LevelWarn, l)
	require.Contains(t, detail, "api.stripe.com")
	require.NotContains(t, detail, "nothing made to fail")

	l, detail = level(500, before)
	require.Equal(t, report.LevelFail, l, "falling over is still a defect")
	require.Contains(t, detail, "api.stripe.com")

	for name, r := range map[string][]uiinspect.Refusal{
		"none": nil, "later": {{Host: "x", At: at.Add(time.Second)}}, "long before": {{Host: "x", At: at.Add(-time.Minute)}},
	} {
		l, detail = level(502, r...)
		require.Equal(t, report.LevelFail, l, name)
		require.Contains(t, detail, "nothing made to fail", name)
	}
}

// Every word a page can put in a report is cleaned, whoever asked for it. The
// report is compared whole, so a field added later and forgotten is found.
func TestNoFieldKeepsASecret(t *testing.T) {
	const secret = "hunter2-hunter2"
	r, err := uiinspect.Decode([]byte(`{"verdict":"fail","detail":"S","missing":["S"],"unfinished":["S"],"leftOut":"S","coreOnly":["S"],"pages":["S"],"map":{"flows":["S"],"unreached":["S"],"refused":["S"]},"walks":{"ended":"S"},"findings":[{"kind":"dead_control","severity":"defect","url":"/S","control":"S","condition":"S","detail":"S","fix":"S","measured":{"action":"S"},"reproduction":["S"]}]}`))
	require.NoError(t, err)
	fill := func(string) string { return secret }
	r.Redact(fill)
	before, err := json.Marshal(r)
	require.NoError(t, err)
	require.Equal(t, 17, strings.Count(string(before), secret), "the control: every field was reached")
	r.Redact(func(s string) string { return strings.ReplaceAll(s, secret, "[redacted]") })
	after, err := json.Marshal(r)
	require.NoError(t, err)
	require.NotContains(t, string(after), secret)
	(*uiinspect.Report)(nil).Redact(fill)

	// The host is put into a finding's words after the report is read.
	at := time.UnixMilli(1_766_000_000_000)
	failed := finding("server_error", "defect", "/plan")
	failed.Measured = map[string]any{"status": float64(500), "at": float64(at.UnixMilli())}
	r = &uiinspect.Report{Verdict: "fail", Findings: []uiinspect.Finding{failed}, Refused: []uiinspect.Refusal{{Host: secret + ".example", At: at}}}
	said := func() string { return uiinspect.Findings(r, nil, report.Configure(nil))[0].Detail }
	require.Contains(t, said(), secret, "the control: the host is in the words")
	r.Redact(func(s string) string { return strings.ReplaceAll(s, secret, "[redacted]") })
	require.NotContains(t, said(), secret)
}

func TestTheSummaryCountsEveryLinkedPlace(t *testing.T) {
	var r uiinspect.Report
	require.NoError(t, json.Unmarshal([]byte(`{"verdict":"pass","map":{"states":3,"linked":5,"opened":3,"notOpened":[{"why":"nobody can see their link","places":1},{"why":"their link does nothing","places":1}]}}`), &r))
	require.Contains(t, uiinspect.Summary(&r, nil), "Linked places: 5, opened 3, not opened 2 (1 because nobody can see their link, 1 because their link does nothing).")
	require.NotContains(t, uiinspect.Summary(&r, nil), "add up")
	r.Map.Linked = 6
	require.Contains(t, uiinspect.Summary(&r, nil), "do not add up: 1 are unexplained")
}

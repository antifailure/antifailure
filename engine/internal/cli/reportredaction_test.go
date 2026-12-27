package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// fakeSecret is a made up credential and the pieces of it that must not be
// seen. A piece holds no character that Markdown or JSON escapes, so it is
// found in escaped text and in text that was cut short.
type fakeSecret struct {
	name, value string
	pieces      []string
}

// fakeSecrets are put together here so that no file holds one whole.
func fakeSecrets() []fakeSecret {
	return []fakeSecret{
		{"a GitHub token", "gh" + "p_" + "FAKEqwer" + "tyuiFAKE" + "asdfghjk" + "zxcvbnmFAKE",
			[]string{"FAKEqwer", "tyuiFAKE", "asdfghjk"}},
		{"a Stripe key", "sk" + "_live_" + "FAKEpoiu" + "ytrewqFAKE" + "lkjhgfds",
			[]string{"FAKEpoiu", "ytrewqFAKE", "lkjhgfds"}},
		// No pattern knows this one. Only the run's own redactor does.
		{"a value with no known shape", "Violet7" + "_" + "Kettle9" + "*" + "Marble3" + "&" + "Lantern5",
			[]string{"Violet7", "Kettle9", "Marble3", "Lantern5"}},
	}
}

// runOutputs writes run the way af ci does and returns every place it went.
func runOutputs(t *testing.T, run report.Run, secrets ...string) map[string]string {
	t.Helper()
	return reportOutputs(t, secrets, func(e *Env, comment, asJSON string) { writeReport(e, run, comment, asJSON) })
}

// reportOutputs calls write once for text and once for JSON on the terminal. The
// redactor it gives knows the fake secrets and the ones in secrets.
func reportOutputs(t *testing.T, secrets []string, write func(e *Env, comment, asJSON string)) map[string]string {
	t.Helper()
	dir := t.TempDir()
	r := redact.New()
	for _, s := range fakeSecrets() {
		secrets = append(secrets, s.value)
	}
	for _, s := range secrets {
		require.True(t, r.Register(s), "too short to be registered")
	}
	out := map[string]string{}
	for _, format := range []Format{FormatText, FormatJSON} {
		var terminal bytes.Buffer
		summary := filepath.Join(dir, "summary-"+string(format))
		e := &Env{Out: NewOutput(&terminal, &terminal), Redactor: r, Getenv: func(k string) string {
			if k == "GITHUB_STEP_SUMMARY" {
				return summary
			}
			return ""
		}}
		e.Out.Format = format
		write(e, filepath.Join(dir, "comment"), filepath.Join(dir, "json"))
		out["terminal, "+string(format)] = terminal.String()
		out["job summary"] = readBack(t, summary)
	}
	out["comment"] = readBack(t, filepath.Join(dir, "comment"))
	out["report JSON"] = readBack(t, filepath.Join(dir, "json"))
	for name, text := range out {
		require.NotEmpty(t, text, "nothing was written to the %s", name)
	}
	return out
}

func readBack(t *testing.T, path string) string {
	t.Helper()
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	return string(body)
}

// shows reports whether any piece of the secret is in text.
func (s fakeSecret) shows(text string) bool {
	for _, piece := range s.pieces {
		if strings.Contains(text, piece) {
			return true
		}
	}
	return false
}

// The two places the fault was found: why the load could not run, and a note.
func TestAnErrorsSecretIsNotWrittenToTheReport(t *testing.T) {
	for _, s := range fakeSecrets() {
		cause := "connecting: the server refused " + s.value + " for this user"
		for place, run := range map[string]report.Run{
			"load": {Load: &report.Load{Unavailable: cause}},
			"note": {Notes: []string{"the database checks did not run: " + cause}},
		} {
			for output, text := range runOutputs(t, run) {
				if s.shows(text) {
					t.Errorf("%s in the %s text is in the %s", s.name, place, output)
				}
				if !strings.Contains(text, "the server refused") {
					t.Errorf("the rest of the %s text is missing from the %s", place, output)
				}
			}
		}
	}
}

// eachText fills a report, so that every part of it has something to say, and
// calls visit once for each text in it. set changes that one text. It leaves
// out the fields that are written as they are.
func eachText(report any, asWritten []string, visit func(path string, set func(string))) {
	var fill func(v reflect.Value)
	fill = func(v reflect.Value) {
		switch v.Kind() {
		case reflect.Bool:
			v.SetBool(true)
		case reflect.Int, reflect.Int64:
			v.SetInt(1)
		case reflect.Uint64:
			v.SetUint(1)
		case reflect.Float64:
			v.SetFloat(1)
		case reflect.Pointer:
			v.Set(reflect.New(v.Type().Elem()))
			fill(v.Elem())
		case reflect.Slice:
			if v.Type().Elem().Kind() == reflect.Uint8 {
				return // the raw body of a response, which no report prints
			}
			v.Set(reflect.MakeSlice(v.Type(), 1, 1))
			fill(v.Index(0))
		case reflect.Struct:
			for i := range v.NumField() {
				// A failed run is the one that prints the most.
				if !v.Type().Field(i).IsExported() {
					continue
				}
				if name := v.Type().Field(i).Name; name == "Verdict" || name == "Level" {
					v.Field(i).SetString("fail")
					continue
				}
				fill(v.Field(i))
			}
		}
	}
	fill(reflect.ValueOf(report).Elem())

	var walk func(path string, v reflect.Value)
	walk = func(path string, v reflect.Value) {
		switch v.Kind() {
		case reflect.String:
			if slices.Contains(asWritten, path) {
				return
			}
			usual := v.String()
			visit(path, v.SetString)
			v.SetString(usual)
		case reflect.Pointer:
			walk(path, v.Elem())
		case reflect.Slice:
			if v.Len() > 0 {
				walk(path+"[]", v.Index(0))
			}
		case reflect.Struct:
			for i := range v.NumField() {
				if v.Type().Field(i).IsExported() {
					walk(path+"."+v.Type().Field(i).Name, v.Field(i))
				}
			}
		}
	}
	walk("", reflect.ValueOf(report).Elem())
}

// aroundTheCuts puts a secret where a report cuts a text: at 120, 160 or 500
// characters, or at 3000 counted from the end.
var aroundTheCuts = []func(secret string) string{
	func(s string) string { return "it said " + s },
	func(s string) string { return strings.Repeat("a", 105) + " " + s },
	func(s string) string { return strings.Repeat("a", 145) + " " + s },
	func(s string) string { return strings.Repeat("a", 485) + " " + s },
	func(s string) string { return s + " " + strings.Repeat("a", 2985) },
}

// noTextShows puts each secret in each text of a report in turn and looks for
// it in every output. raw renders the same report with nothing removed, so that
// the test cannot pass by filling fields the report never prints.
func noTextShows(t *testing.T, report any, asWritten []string, outputs func() map[string]string,
	raw func() (markdown string, asJSON []byte, err error),
) (texts, inMarkdown, inJSON int) {
	t.Helper()
	eachText(report, asWritten, func(path string, set func(string)) {
		texts++
		for _, s := range fakeSecrets() {
			for i, text := range aroundTheCuts {
				set(text(s.value))
				for output, got := range outputs() {
					if s.shows(got) {
						t.Errorf("%s in %s, text %d, is in the %s", s.name, path, i, output)
					}
				}
			}
		}
		s := fakeSecrets()[0]
		set(aroundTheCuts[0](s.value))
		markdown, asJSON, err := raw()
		require.NoError(t, err)
		if s.shows(markdown) {
			inMarkdown++
		}
		if s.shows(string(asJSON)) {
			inJSON++
		}
	})
	t.Logf("%d texts, of which %d reach the Markdown and %d the JSON", texts, inMarkdown, inJSON)
	return texts, inMarkdown, inJSON
}

func TestASecretInAnyTextOfTheRunIsNotWritten(t *testing.T) {
	var run report.Run
	texts, inMarkdown, inJSON := noTextShows(t, &run,
		[]string{
			".Environment", ".Commit", ".DocsBase", ".Branch", ".Findings[].Rule", ".Findings[].Level",
			".Workflows[].Verdict", ".Checks[].Verdict",
			".Conclusion.Answer", ".Conclusion.CheckFailed", ".Conclusion.Unevaluated",
			".Exploration.Results[].Outcome.Verdict", ".AccessProbe.Results[].Outcome.Verdict",
		},
		func() map[string]string { return runOutputs(t, run) },
		func() (string, []byte, error) {
			body, err := json.Marshal(run)
			return run.Markdown(), body, err
		})
	require.Greater(t, texts, 100)
	require.Greater(t, inMarkdown, 20)
	require.Greater(t, inJSON, 100)
}

// A development password is often a plain word: the name of the application, or
// one that is also the name of a rule. It is removed from text, and the fields
// a program matches on stay as they are.
func TestAPlainPasswordDoesNotChangeWhatAProgramMatchesOn(t *testing.T) {
	const app, rule = "orders-store", "check_failed"
	run := report.Run{
		Environment: app + "-main-9c1a2b", Commit: "0f1e2d3c4b5a69788796a5b4c3d2e1f001234567",
		Branch: "fix/" + app, DocsBase: "https://docs." + app + ".test/docs",
		Notes:     []string{"signing in with " + app + " was refused"},
		Workflows: []report.Workflow{{Name: "pay", Verdict: report.VerdictPass}},
		Findings: []report.Finding{{Rule: rule, Level: report.LevelWarn, Title: "A check failed",
			Detail: "the password " + rule + " was refused"}},
	}
	run.Conclusion = run.Conclude(report.Policy{CheckFailed: report.LevelWarn})
	var got report.Run
	outputs := runOutputs(t, run, app, rule)
	require.NoError(t, json.Unmarshal([]byte(outputs["report JSON"]), &got))
	require.Equal(t, []string{"signing in with " + redact.Marker + " was refused"}, got.Notes)
	require.Equal(t, "the password "+redact.Marker+" was refused", got.Findings[0].Detail)
	got.Notes, got.Findings[0].Detail = run.Notes, run.Findings[0].Detail
	require.Equal(t, run, got, "a field a program matches on was changed")
	for output, text := range outputs {
		require.NotContains(t, text, "signing in with "+app, "the note in the %s", output)
	}
}

// The local report retains its evidence. Only shared outputs omit it.
func TestAReportWithNoSecretIsNotChanged(t *testing.T) {
	run := report.Run{
		Environment: "af-orders-main-9c1a", URL: "http://127.0.0.1:46001", Branch: "feature/token-refresh",
		Commit: "0f1e2d3c4b5a69788796a5b4c3d2e1f001234567", Golden: "af_golden_01JAB3CD4EF5GH6JK7MN8PQ9RS",
		DocsBase: "https://antifailure.dev/docs", Duration: "4m12s", Declared: 2,
		Workflows: []report.Workflow{
			{Name: "reset-the-password", Verdict: report.VerdictPass, Trace: "artifacts/reset-the-password/trace.zip"},
			{Name: "sign-in", Verdict: report.VerdictFail, Cause: "assertion",
				Detail: `the page said "Your password is wrong"`, Steps: []string{"typed the password", "pressed Sign in"}},
		},
		Checks:     []report.Check{{Name: "unit", Verdict: report.VerdictPass, Command: "npm test -- --run", Service: "web"}},
		Invariants: []report.Invariant{{Name: "no orphan tokens", Columns: []string{"id"}, Rows: [][]string{{"3f2b8c1e-6a0d-4e57-9b1c-2d7f5e8a9c10"}}}},
		Findings: []report.Finding{
			{Rule: "check_failed", Level: report.LevelFail, Title: "A check failed", Detail: "unit exited 1", Where: "unit"},
			{Rule: "security.canary_leak.secret", Level: report.LevelWarn, Title: "A secret was rendered", Where: "GET /account"},
		},
		Migration: &report.Migration{Tool: "prisma", Pending: 1, Slowest: []report.Statement{
			{SQL: "ALTER TABLE sessions ADD COLUMN refresh_token text NOT NULL DEFAULT ''", MS: 12, Rewrote: []string{"sessions"}}}},
		Egress: &report.Egress{Allowed: 3, Surprises: []string{"api.stripe.com:443"}},
		Notes:  []string{"no baseline, so query counts are not compared. Save one on the base branch"},
	}
	// writeReport adds the answer to a run that has none.
	want := run
	want.Invariants = []report.Invariant{{Name: "no orphan tokens", WithheldRows: 1}}
	want.Conclusion = run.Conclude(report.Policy{})
	wantJSON, err := json.MarshalIndent(want, "", "  ")
	require.NoError(t, err)

	got := runOutputs(t, run)
	require.Equal(t, run.Comment(), got["comment"])
	require.Equal(t, want.Markdown(), got["job summary"])
	require.NotContains(t, got["comment"], run.Invariants[0].Rows[0][0])
	require.Equal(t, "\n"+run.Markdown(), got["terminal, "+string(FormatText)])
	require.Equal(t, string(wantJSON)+"\n", got["report JSON"])
}

// A command built without a redactor still removes what has a known shape.
func TestAReportIsRedactedWithoutARedactor(t *testing.T) {
	s := fakeSecrets()[0]
	got := redactedReport(&Env{}, report.Run{Notes: []string{"refused " + s.value}})
	require.Equal(t, []string{"refused " + redact.Marker}, got.Notes)
}

// A redactor that cuts a long text first would lose what was cut and keep half
// of a secret that lies across the cut.
func TestALongTextIsNotCutBeforeItIsRedacted(t *testing.T) {
	s := fakeSecrets()[2]
	const mebibyte = 1 << 20
	before := strings.Repeat("a line of output\n", mebibyte/17)
	before += strings.Repeat("a", mebibyte-10-len(before))
	run := report.Run{Notes: []string{before + s.value + " and the end"}}
	asJSON := runOutputs(t, run)["report JSON"]
	require.False(t, s.shows(asJSON), "part of the secret is in the report JSON")
	require.Contains(t, asJSON, "and the end")
}

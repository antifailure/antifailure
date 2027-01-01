package report_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// fillValue gives every slice, map and pointer under v one element, every text
// "word", every number 1 and every flag true. It fails on a field it cannot
// see into, because Redacted could not see into it either.
func fillValue(t *testing.T, path string, v reflect.Value) {
	t.Helper()
	switch v.Kind() {
	case reflect.String:
		v.SetString("word")
	case reflect.Bool:
		v.SetBool(true)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		v.SetInt(1)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		v.SetUint(1)
	case reflect.Float32, reflect.Float64:
		v.SetFloat(1)
	case reflect.Pointer:
		v.Set(reflect.New(v.Type().Elem()))
		fillValue(t, path, v.Elem())
	case reflect.Slice:
		require.NotEqual(t, reflect.Uint8, v.Type().Elem().Kind(),
			"%s holds bytes, and Redacted reads only strings", path)
		v.Set(reflect.MakeSlice(v.Type(), 1, 1))
		fillValue(t, path+"[]", v.Index(0))
	case reflect.Array:
		for i := range v.Len() {
			fillValue(t, path+"[]", v.Index(i))
		}
	case reflect.Map:
		key, value := reflect.New(v.Type().Key()).Elem(), reflect.New(v.Type().Elem()).Elem()
		fillValue(t, path+" key", key)
		fillValue(t, path+"{}", value)
		v.Set(reflect.MakeMap(v.Type()))
		v.SetMapIndex(key, value)
	case reflect.Struct:
		for i := range v.NumField() {
			f := v.Type().Field(i)
			require.True(t, f.IsExported(),
				"%s.%s is not exported, so Redacted cannot reach the text in it", path, f.Name)
			fillValue(t, path+"."+f.Name, v.Field(i))
		}
	default:
		t.Fatalf("%s is a %s, and Redacted does not look inside one", path, v.Kind())
	}
}

// everyText calls visit with each string under v.
func everyText(path string, v reflect.Value, visit func(path, text string)) {
	switch v.Kind() {
	case reflect.String:
		visit(path, v.String())
	case reflect.Pointer:
		if !v.IsNil() {
			everyText(path, v.Elem(), visit)
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			everyText(path+"[]", v.Index(i), visit)
		}
	case reflect.Map:
		for it := v.MapRange(); it.Next(); {
			everyText(path+" key", it.Key(), visit)
			everyText(path+"{}", it.Value(), visit)
		}
	case reflect.Struct:
		for i := range v.NumField() {
			everyText(path+"."+v.Type().Field(i).Name, v.Field(i), visit)
		}
	}
}

func TestRedacted_ReachesEveryTextAndChangesNothingElse(t *testing.T) {
	var run report.Run
	fillValue(t, "Run", reflect.ValueOf(&run).Elem())
	before, err := json.Marshal(run)
	require.NoError(t, err)

	got := run.Redacted(func(s string) string { return "(" + s + ")" })

	// The whole list of what is left alone. Each one is a decision, with its
	// reason in redacted.go.
	kept := map[string]bool{
		"Run.Environment": false, "Run.Commit": false, "Run.DocsBase": false, "Run.Branch": false,
		"Run.Findings[].Rule": false, "Run.Findings[].Level": false,
		"Run.Workflows[].Verdict": false, "Run.Checks[].Verdict": false,
		"Run.Conclusion.Answer": false, "Run.Conclusion.CheckFailed": false, "Run.Conclusion.Unevaluated": false,
		"Run.Exploration.Results[].Outcome.Verdict": false, "Run.AccessProbe.Results[].Outcome.Verdict": false,
	}
	seen := 0
	everyText("Run", reflect.ValueOf(got), func(path, text string) {
		seen++
		if _, ok := kept[path]; ok {
			kept[path] = true
			require.Equal(t, "word", text, "%s was changed, and a program matches on it", path)
			return
		}
		require.Equal(t, "(word)", text, "%s did not go through the function once", path)
	})
	for path, met := range kept {
		require.True(t, met, "%s is not a field of the run any more", path)
	}
	require.Greater(t, seen, 100, "the walk found too few texts to have seen the whole run")

	after, err := json.Marshal(run)
	require.NoError(t, err)
	require.Equal(t, string(before), string(after), "the run it was called on was changed")

	// Putting the words back has to give the same run, so numbers, flags and
	// lengths are the ones that went in.
	back := got.Redacted(func(string) string { return "word" })
	require.Equal(t, run, back)
}

// Change one field at a time. In particular, a verdict or a flag must not
// hide the section whose words we are checking.
func TestReportWordsStayText(t *testing.T) {
	var base report.Run
	fillValue(t, "Run", reflect.ValueOf(&base).Elem())
	base.Skipped, base.Stopped, base.Chaos.Skipped = "", "", ""
	base.Chaos.Faults[0].Error = ""
	base.Verification.Unavailable, base.Verification.Clean = "", false
	base.Invariants[0].Error, base.Invariants[0].Held = "", false
	base.Workflows[0].Verdict, base.Checks[0].Verdict = report.VerdictFail, report.VerdictFail
	base.Findings[0].Level = report.LevelFail
	// This takes the place of the lines to add. TestWordsInShortReports has it.
	base.AccessNotTested.Reason = ""
	base.Findings[0].FromPage, base.Findings[0].NotChecked = false, false
	var paths []string
	everyText("Run", reflect.ValueOf(base), func(path, _ string) { paths = append(paths, path) })
	require.Greater(t, len(paths), 100)
	const words = "@aa [link](https://bad.test) ![image](pic) </details>"
	const input = "before` | " + words + "\nnext"
	// A check's output or a stopped run is fenced. A literal code span
	// around this input needs two backticks and must keep the pipe in its cell.
	safe := strings.NewReplacer(" on `before' | "+words+" next`", "", "```\n"+input+"\n```\n", "",
		"| ``before` \\| "+words+" next`` |", "",
		"``before` | "+strings.ReplaceAll(words, "@", "@\u200b")+" next``", "")
	for n, path := range paths {
		t.Run(path, func(t *testing.T) {
			index := 0
			r := redact.Copy(base, func(s string) string {
				index++
				if index == n+1 {
					return input
				}
				return s
			}, nil)
			text := safe.Replace(r.Comment())
			// Outside a table the pipe is literal.
			var lines []string
			for _, line := range strings.Split(text, "\n") {
				if !strings.HasPrefix(line, "|") {
					line = strings.ReplaceAll(line, "``before` | "+words+" next``", "")
				}
				lines = append(lines, line)
			}
			text = strings.Join(lines, "\n")
			for _, live := range []string{"@aa", "[link](", "![image](", "</details> next", "</details>\nnext", "https://bad.test"} {
				if strings.Contains(text, live) {
					t.Errorf("live %q in %s", live, path)
				}
			}
		})
	}
}

func TestWordsInShortReports(t *testing.T) {
	const words = "@aa [link](https://bad.test) ![image](pic) </details>"
	f := report.Finding{Rule: "sample", Level: report.LevelFail, Title: words, Detail: "Example. To see it: " + words}
	r := report.Run{Findings: []report.Finding{f}}
	for name, text := range map[string]string{
		"headline": r.Headline(),
		"steps":    r.Comment(),
		"nothing":  (report.Run{NothingToCheck: words}).Comment(),
		"access":   (report.Run{AccessNotTested: &report.AccessNotTested{Reason: words}}).Comment(),
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(text, report.AsText(words)) || strings.Contains(text, words) {
				t.Errorf("expected literal words in %s", text)
			}
		})
	}
}

func TestAccessExampleKeepsItsFence(t *testing.T) {
	r := report.Run{AccessNotTested: &report.AccessNotTested{Block: "one\n```\n@aa"}}
	require.Contains(t, r.Comment(), "  ````yaml\n  one\n  ```\n  @aa\n  ````\n")
}

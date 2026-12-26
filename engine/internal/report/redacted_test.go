package report_test

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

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

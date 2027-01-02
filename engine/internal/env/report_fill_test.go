package env

import (
	"encoding/json"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/antifailure/antifailure/engine/internal/explore"
)

// Every string a runner result carries is walked here, not a hand picked list,
// so a string field added to a result type later is filled with the sentinel by
// this test without anyone remembering to add it. The test fills every string
// leaf of a fully populated sample, runs the sample through the decode path that
// stores it, and fails if the sentinel comes out in any field that is not
// deliberately exempt below.

// exemptField is a string the decode path deliberately leaves alone. Each carries
// the value the sample gives it, which is valid for the decoder, and the reason it
// is not free text a page or a sign in wrote.
type exemptField struct {
	value  string
	reason string
}

// exemptFields is keyed by the JSON path of the field, with "[]" for every slice
// element. A new string field is not on this list, so it must be scrubbed to pass.
var exemptFields = map[string]exemptField{
	"results[].workflow":                   {"sign in", "the workflow's name, written from the manifest the engine handed the runner"},
	"results[].personality":                {"neutral", "a personality id from the fixed catalog, not something a page wrote"},
	"results[].outcome.verdict":            {"pass", "an enum the engine checks against a closed set"},
	"results[].outcome.cause":              {"succeeded", "an enum the engine checks against a closed set"},
	"results[].startedAt":                  {"2026-12-12T00:00:00Z", "a timestamp the runner wrote in RFC 3339"},
	"results[].finishedAt":                 {"2026-12-12T00:00:01Z", "a timestamp the runner wrote in RFC 3339"},
	"results[].evidence.video":             {"artifacts/run.webm", "a file path the runner wrote under the artifacts directory"},
	"results[].evidence.trace":             {"artifacts/run.zip", "a file path the runner wrote under the artifacts directory"},
	"results[].evidence.screenshot":        {"artifacts/run.png", "a file path the runner wrote under the artifacts directory"},
	"results[].requests[].method":          {"GET", "an HTTP method token, a closed vocabulary"},
	"explorations[].name":                  {"checkout", "the goal's name, written from the manifest"},
	"explorations[].goal":                  {"find the details", "the goal's own words, written from the manifest"},
	"explorations[].seed":                  {"seed-1", "the seed the engine chose for the goal, not something a page wrote"},
	"explorations[].persona":               {"member", "the persona's name, written from the manifest"},
	"explorations[].startPath":             {"/", "the start path, written from the manifest"},
	"explorations[].outcome.verdict":       {"pass", "an enum the engine checks against a closed set"},
	"explorations[].outcome.cause":         {"explored", "an enum the engine checks against a closed set"},
	"explorations[].journey[].kind":        {"goto", "a closed vocabulary of moves"},
	"explorations[].findings[].kind":       {"dead_end", "a closed vocabulary of finding kinds"},
	"explorations[].findings[].confidence": {"high", "one of two closed values"},
	"explorations[].evidence.video":        {"artifacts/run.webm", "a file path the runner wrote under the artifacts directory"},
	"explorations[].evidence.trace":        {"artifacts/run.zip", "a file path the runner wrote under the artifacts directory"},
	"explorations[].evidence.screenshot":   {"artifacts/run.png", "a file path the runner wrote under the artifacts directory"},
	"explorations[].requests[].method":     {"GET", "an HTTP method token, a closed vocabulary"},
	"explorations[].viewport.name":         {"desktop", "one of phone, tablet, desktop or custom, from the steer code"},
	"results[].usage.source":               {"provider", "a closed enum the runner sets from its own call accounting: provider, cassette or mixed (runner/src/usage.ts), never page text"},
	"explorations[].observations[].method": {"GET", "an HTTP method token, a closed vocabulary"},
	// The identity fields come from the manifest, never from a page: the runner
	// reads actor* from the persona the engine declared (runner/src/access.ts
	// actor.persona), owner* from the AccessOwnerDoc the engine resolved from the
	// manifest, and objectClass from the declared access object. A manifest value
	// is author config the engine sends down, not text a page or a sign in wrote.
	// They are not scrubbed, so a manifest that named an address here would be
	// echoed; that is an authoring error the manifest validator owns.
	"explorations[].observations[].actorRole":   {"member", "a persona role from the manifest the engine sent the runner (access.ts actor.persona.role), not page text"},
	"explorations[].observations[].actorTenant": {"tenant-a", "a persona tenant from the manifest (access.ts actor.persona.tenant), not page text"},
	"explorations[].observations[].actorUser":   {"user-a", "a persona name from the manifest (access.ts actor.persona.name), not page text"},
	"explorations[].observations[].objectClass": {"order", "an object class label from the manifest's declared access objects (access.ts obj.objectClass), not page text"},
	"explorations[].observations[].ownerRole":   {"member", "an owner role resolved by the engine from the manifest (access.ts obj.owner.role), not page text"},
	"explorations[].observations[].ownerTenant": {"tenant-a", "an owner tenant resolved by the engine from the manifest (access.ts obj.owner.tenant), not page text"},
	"explorations[].observations[].ownerUser":   {"user-b", "an owner user resolved by the engine from the manifest (access.ts obj.owner.user), not page text"},
}

// fillStrings sets every string leaf under v to the sentinel-bearing value, or to
// the exempt value for a path on the list, and records each path it filled. A
// slice gets one element and a pointer gets one value, so every shape is reached.
func fillStrings(v reflect.Value, path string) {
	switch v.Kind() {
	case reflect.String:
		if e, ok := exemptFields[path]; ok {
			v.SetString(e.value)
			return
		}
		v.SetString(plantedText)
	case reflect.Struct:
		t := v.Type()
		for i := 0; i < v.NumField(); i++ {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			name := strings.Split(f.Tag.Get("json"), ",")[0]
			if name == "-" {
				continue
			}
			if name == "" {
				name = f.Name
			}
			child := name
			if path != "" {
				child = path + "." + name
			}
			fillStrings(v.Field(i), child)
		}
	case reflect.Slice:
		s := reflect.MakeSlice(v.Type(), 1, 1)
		fillStrings(s.Index(0), path+"[]")
		v.Set(s)
	case reflect.Pointer:
		p := reflect.New(v.Type().Elem())
		fillStrings(p.Elem(), path)
		v.Set(p)
	}
}

// plantedText is the sentinel inside an address and inside a sentence, so every
// reduction rule and the free text scrub have something to remove.
var plantedText = "see https://x.test/v/" + sentinel + "?token=" + sentinel + "#access_token=" + sentinel + " now"

// stringPaths walks a decoded JSON document and returns the normalised path of
// every string leaf that holds the sentinel. Array positions become "[]", so the
// paths match the allow list whatever the element index.
func stringPaths(value any, path string, out map[string]bool) {
	switch v := value.(type) {
	case string:
		if strings.Contains(v, sentinel) {
			out[path] = true
		}
	case []any:
		for _, item := range v {
			stringPaths(item, path+"[]", out)
		}
	case map[string]any:
		for k, item := range v {
			child := k
			if path != "" {
				child = path + "." + k
			}
			stringPaths(item, child, out)
		}
	}
}

func leakedPaths(t *testing.T, body []byte) []string {
	t.Helper()
	var decoded any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	stringPaths(decoded, "", found)
	var leaked []string
	for path := range found {
		if _, exempt := exemptFields[path]; !exempt {
			leaked = append(leaked, path)
		}
	}
	sort.Strings(leaked)
	return leaked
}

// Every workflow result: the sentinel is filled into every string leaf, decoded,
// and must come out only in the fields the engine does not scrub on purpose.
func TestEveryWorkflowResultStringIsScrubbed(t *testing.T) {
	type document struct {
		Results []WorkflowResult `json:"results"`
	}
	var sample document
	fillStrings(reflect.ValueOf(&sample).Elem(), "")
	raw, err := json.Marshal(sample)
	if err != nil {
		t.Fatal(err)
	}
	report, err := decodeTestReport(raw)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if leaked := leakedPaths(t, body); len(leaked) > 0 {
		t.Fatalf("the sentinel reached a workflow result field that is not exempt: %v", leaked)
	}
}

// Every exploration: the same walk over the exploration type, through the decode
// path and the scrub that the exploration report goes through.
func TestEveryExplorationStringIsScrubbed(t *testing.T) {
	type document struct {
		Explorations []explore.Exploration `json:"explorations"`
	}
	var sample document
	fillStrings(reflect.ValueOf(&sample).Elem(), "")
	raw, err := json.Marshal(sample)
	if err != nil {
		t.Fatal(err)
	}
	report, err := decodeExplorationReport(raw)
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if leaked := leakedPaths(t, body); len(leaked) > 0 {
		t.Fatalf("the sentinel reached an exploration field that is not exempt: %v", leaked)
	}
	// DOM and responses are read in process by the security families and never
	// stored, so the marshalled evidence must not carry either key at all. The
	// sentinel check above would also catch them, but an absent key is the
	// property itself, so it is asserted directly.
	var stored struct {
		Explorations []struct {
			Evidence map[string]json.RawMessage `json:"evidence"`
		} `json:"explorations"`
	}
	if err := json.Unmarshal(body, &stored); err != nil {
		t.Fatal(err)
	}
	for i, x := range stored.Explorations {
		for _, key := range []string{"dom", "responses"} {
			if _, present := x.Evidence[key]; present {
				t.Fatalf("exploration %d evidence marshalled %q, which must stay in process only", i, key)
			}
		}
	}
}

// The runner names the status of each approved choice. A word outside the known
// set must read as blocked, and the known ones must arrive as they were sent.
func TestAnUnknownChoiceStatusIsBlocked(t *testing.T) {
	report, err := decodeTestReport([]byte(`{"results":[{"workflow":"order",
		"controlVerdicts":["pass","fail","flaky","unverified","PRIVATE"],
		"controlLeaves":[{"status":"pass"},{"status":"changed"},{"status":"not-run"},{"status":"PRIVATE"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	verdicts := report.Results[0].ControlVerdicts
	if want := []string{"pass", "fail", "flaky", "unverified", "blocked"}; !reflect.DeepEqual(verdicts, want) {
		t.Errorf("choice verdicts are %v, want %v", verdicts, want)
	}
	var leaves []string
	for _, leaf := range report.Results[0].ControlLeaves {
		leaves = append(leaves, leaf.Status)
	}
	if want := []string{"pass", "changed", "not-run", "blocked"}; !reflect.DeepEqual(leaves, want) {
		t.Errorf("path statuses are %v, want %v", leaves, want)
	}
}

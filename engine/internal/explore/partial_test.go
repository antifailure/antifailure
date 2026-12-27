package explore

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPartialExplorationNeverCountsBlockedGoalsAsObserved(t *testing.T) {
	for _, name := range []string{"clean", "findings"} {
		t.Run(name, func(t *testing.T) {
			good, bad := Exploration{}, Exploration{}
			good.Outcome.Verdict = "pass"
			bad.Outcome.Verdict = "blocked"
			if name == "findings" {
				good.Findings = []Finding{{Kind: KindNoEffect}}
			}
			headline := (Report{Explorations: []Exploration{good, bad}}).Headline()
			t.Run("observed", func(t *testing.T) {
				if !strings.HasPrefix(headline, "1 exploration ") {
					t.Fatalf("miscounted execution: %s", headline)
				}
			})
			t.Run("blocked", func(t *testing.T) {
				if !strings.Contains(headline, "1 exploration could not run") {
					t.Fatalf("missing blocked goals: %s", headline)
				}
			})
		})
	}
}

// Where a captured text came from is read by the security families and is not
// written back out, like the text itself.
func TestTheSourceOfCapturedTextIsReadAndNeverWritten(t *testing.T) {
	var e EvidenceRecord
	raw := `{"dom":["a"],"responses":["b"],"domFrom":[{"url":"/me"}],"responsesFrom":[{"method":"GET","url":"/api/me?id="}]}`
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		t.Fatal(err)
	}
	if len(e.DOMFrom) != 1 || e.DOMFrom[0] != (Source{URL: "/me"}) {
		t.Fatalf("domFrom was read as %+v", e.DOMFrom)
	}
	if len(e.ResponsesFrom) != 1 || e.ResponsesFrom[0] != (Source{Method: "GET", URL: "/api/me?id="}) {
		t.Fatalf("responsesFrom was read as %+v", e.ResponsesFrom)
	}
	out, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	for _, kept := range []string{"domFrom", "responsesFrom", "/me"} {
		if strings.Contains(string(out), kept) {
			t.Fatalf("%s was written: %s", kept, out)
		}
	}
}

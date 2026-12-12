package env

import (
	"encoding/json"
	"strings"
	"testing"
)

// planted is an address that carries the sentinel in every place an address
// can hold one: a query value, a fragment, a minted path segment and a query
// name taken from the value. Free text fields carry it inside a sentence, the
// way a page or a sign in leaves it.
var planted = "see https://x.test/v/" + sentinel + "?token=" + sentinel + "#access_token=" + sentinel + " now"

// runnerWholeDocument is a runner result document with the sentinel planted in
// every field that can hold an address or page text. Only the fields the runner
// writes free text into are listed: a name or a verdict is not where a value of
// a sign in is ever written.
const runnerWholeDocument = `{
  "results": [{
    "workflow": "sign in",
    "outcome": {
      "verdict": "fail", "cause": "expectation-not-met",
      "detail": "PLANTED",
      "reproduction": ["1. PLANTED", "Got: PLANTED"]
    },
    "steps": ["Sign in as member: PLANTED", "Open PLANTED"],
    "evidence": {"console": [], "failed": ["PLANTED"]},
    "visited": ["PLANTED"],
    "requests": [{"method": "GET", "path": "PLANTED"}]
  }],
  "passed": 0, "failed": 1
}`

// explorationWholeDocument is the same for an exploration: its journey, findings,
// missing notes, steps and failed requests carry the sentinel.
const explorationWholeDocument = `{"explorations": [{
  "name": "checkout",
  "focus": "PLANTED",
  "outcome": {"verdict": "pass", "cause": "explored", "detail": "PLANTED",
    "reproduction": ["PLANTED"]},
  "reached": false,
  "steps": ["PLANTED"],
  "journey": [{"kind": "goto", "url": "PLANTED"}, {"kind": "click", "control": "Go"}],
  "findings": [{"kind": "dead_end", "url": "PLANTED", "step": 1, "confidence": "high",
    "detail": "PLANTED", "fix": "PLANTED"}],
  "visited": ["PLANTED"],
  "missing": ["PLANTED"],
  "evidence": {"console": [], "failed": ["PLANTED"]},
  "requests": [{"method": "POST", "path": "PLANTED"}]
}]}`

func plantEverywhere(doc string) string {
	return strings.ReplaceAll(doc, "PLANTED", planted)
}

// The whole runner result document, with the sentinel in every field that can
// hold it, marshals with no sentinel anywhere in it.
func TestRunnerWholeDocumentLeavesNoSentinel(t *testing.T) {
	report, err := decodeTestReport([]byte(plantEverywhere(runnerWholeDocument)))
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), sentinel) {
		t.Fatalf("a planted value reached the marshalled runner report: %s", body)
	}
	// The address keeps its shape: the origin, the minted segment as a token,
	// and the query name without its value.
	if !strings.Contains(string(body), "https://x.test/v/:token?token=") {
		t.Fatalf("the address lost its shape: %s", body)
	}
}

// The whole exploration document, with the sentinel in every field that can
// hold it, marshals with no sentinel anywhere in it.
func TestExplorationWholeDocumentLeavesNoSentinel(t *testing.T) {
	report, err := decodeExplorationReport([]byte(plantEverywhere(explorationWholeDocument)))
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), sentinel) {
		t.Fatalf("a planted value reached the marshalled exploration report: %s", body)
	}
	if !strings.Contains(string(body), "https://x.test/v/:token?token=") {
		t.Fatalf("the journey address lost its shape: %s", body)
	}
}

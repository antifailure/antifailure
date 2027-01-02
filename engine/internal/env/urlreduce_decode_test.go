package env

import (
	"encoding/json"
	"strings"
	"testing"
)

// sentinel is a value a sign in carried. It is shaped like a minted value (a
// run of letters and digits of twenty characters or more) so the path segment
// that carries it is recognised as a token, and it is planted in every place an
// address can hold one: a query value, a fragment, a path segment and a request
// path. It must reach no marshalled report.
const sentinel = "Zx9Qw3Lp7Rt2Mv8Nb5Kc4"

// runnerWorkflowDocument is what the runner writes for one workflow whose
// addresses carry the sentinel, the shape a sign in leg and a page after it
// would leave behind.
const runnerWorkflowDocument = `{
  "results": [{
    "workflow": "sign in",
    "outcome": {"verdict": "pass", "cause": "succeeded", "detail": "ok"},
    "visited": [
      "https://x.test/auth/confirm?token=` + sentinel + `&type=magiclink#access_token=` + sentinel + `",
      "https://x.test/v/` + sentinel + `"
    ],
    "requests": [
      {"method": "GET", "path": "/auth/confirm?token=` + sentinel + `"},
      {"method": "POST", "path": "/api/session/` + sentinel + `"}
    ]
  }],
  "passed": 1
}`

const runnerExplorationDocument = `{"explorations": [{
  "name": "checkout",
  "outcome": {"verdict": "pass", "cause": "explored"},
  "visited": ["https://x.test/auth/confirm?token=` + sentinel + `#access_token=` + sentinel + `"],
  "requests": [
    {"method": "GET", "path": "/auth/confirm?token=` + sentinel + `"},
    {"method": "POST", "path": "/api/session/` + sentinel + `"}
  ]
}]}`

// The decode path drops the sentinel everywhere it can sit in an address, and
// keeps the shape: names only in a query, no fragment, and the path otherwise.
func TestRunnerResultDecodeLeavesNoValueInAnyAddress(t *testing.T) {
	report, err := decodeTestReport([]byte(runnerWorkflowDocument))
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), sentinel) {
		t.Fatalf("a sign in value reached the marshalled report: %s", body)
	}

	r := report.Results[0]
	wantVisited := []string{"/auth/confirm?token=&type=", "/v/:token"}
	if strings.Join(r.Visited, "|") != strings.Join(wantVisited, "|") {
		t.Fatalf("visited = %q, want %q", r.Visited, wantVisited)
	}
	wantRequests := []string{"GET /auth/confirm?token=", "POST /api/session/:token"}
	var got []string
	for _, q := range r.Requests {
		got = append(got, q.Method+" "+q.Path)
	}
	if strings.Join(got, "|") != strings.Join(wantRequests, "|") {
		t.Fatalf("requests = %q, want %q", got, wantRequests)
	}
}

// The exploration's decode path reduces the same way, and a passing exploration
// that reached nothing keeps its nil observation nil.
func TestExplorationDecodeLeavesNoValueInAnyAddress(t *testing.T) {
	report, err := decodeExplorationReport([]byte(runnerExplorationDocument))
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), sentinel) {
		t.Fatalf("a sign in value reached the marshalled exploration: %s", body)
	}
	x := report.Explorations[0]
	if len(x.Visited) != 1 || x.Visited[0] != "/auth/confirm?token=" {
		t.Fatalf("visited = %q", x.Visited)
	}
	if len(x.Requests) != 2 || x.Requests[1].Path != "/api/session/:token" {
		t.Fatalf("requests = %+v", x.Requests)
	}
}

func TestReduceObservedRequestsKeepsAnAbsentObservationAbsent(t *testing.T) {
	if got := reduceObservedRequests(nil); got != nil {
		t.Fatalf("nil requests came back as %#v", got)
	}
	if got := reduceExploredRequests(nil); got != nil {
		t.Fatalf("nil exploration requests came back as %#v", got)
	}
}

// A page that failed is reported by its address, which can hold what a sign in minted.
func TestDecodeTestReport_ReducesTheAddressOfAPageThatFailed(t *testing.T) {
	report, err := decodeTestReport([]byte(`{"results":[{"workflow":"reports","serverErrors":[
		{"page":"/reports","status":500},
		{"page":"/reset/3f2504e0-4f89-41d3-9a0c-0305e82c3301?key=3f2504e0-4f89-41d3-9a0c-0305e82c3301","status":502},
		{"page":"","status":503}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	got := report.Results[0].ServerErrors
	if len(got) != 3 || got[0] != (ServerError{Page: "/reports", Status: 500}) || !strings.HasPrefix(got[1].Page, "/reset/:token") ||
		strings.Contains(got[1].Page, "3f2504e0") || got[2] != (ServerError{Page: "/:token", Status: 503}) {
		t.Fatalf("%+v", got)
	}
}

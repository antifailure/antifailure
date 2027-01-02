package env

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

type finalReportSink struct {
	mu     sync.Mutex
	events []events.Event
}

func (*finalReportSink) Name() string { return "final-report-test" }
func (*finalReportSink) Close() error { return nil }
func (s *finalReportSink) Deliver(_ context.Context, e events.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
	return nil
}

// Exercise Test itself, including its runtime HTTP client, subprocess document,
// proxy log decoding and reporting session. No Docker resources are created.
// The shell substitutes only the browser runner, which already returned pass
// before the engine learned that the application used a synthesized response.
func finalReportingRun(t *testing.T, synthesized bool, service string) (*TestReport, []events.Event) {
	t.Helper()
	o, runner := standInRun(t, synthesized, "", &schema.Manifest{
		Name: "reporting", Services: []schema.Service{{Name: service, Kind: schema.ServiceWeb}}, Workflows: []schema.Workflow{{Name: "checkout"}},
	})
	sink := &finalReportSink{}
	o.AddSink(sink)
	report, err := o.Test(t.Context(), TestOptions{RunnerPath: runner})
	if err != nil {
		t.Fatal(err)
	}
	return report, sink.events
}

// standInRun is an orchestrator whose Docker and whose runner are stand-ins.
// during is shell that the runner executes before it answers, which is the time
// the workflows take.
func standInRun(t *testing.T, synthesized bool, during string, m *schema.Manifest) (*Orchestrator, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in runner is a shell script")
	}
	daemon := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		// What af asks before it knows the name of the copy.
		case strings.HasSuffix(r.URL.Path, "/_ping"):
		case strings.HasSuffix(r.URL.Path, "/volumes"):
			fmt.Fprint(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/containers/json"):
			fmt.Fprint(w, `[{"Id":"web","State":"running","Labels":{"dev.antifailure.kind":"service","dev.antifailure.service":"web","dev.antifailure.service-kind":"web"}},{"Id":"forwarder","Labels":{"dev.antifailure.kind":"sidecar","dev.antifailure.service":"web"},"Ports":[{"PublicPort":46000}]}]`)
		case strings.HasSuffix(r.URL.Path, "/networks"):
			fmt.Fprint(w, `[]`)
		case strings.HasSuffix(r.URL.Path, "/logs"):
			fmt.Fprintf(w, "{\"event\":\"decision\",\"at\":\"2026-09-04T12:00:01Z\",\"host\":\"payments.example\",\"synthesized\":%t}\n", synthesized)
		case strings.HasSuffix(r.URL.Path, "/json"):
			fmt.Fprint(w, `{"Id":"proxy","Config":{"Tty":true}}`)
		default:
			t.Errorf("unexpected Docker request: %s %s", r.Method, r.URL.Path)
			http.Error(w, "unexpected request", http.StatusNotFound)
		}
	}))
	t.Cleanup(daemon.Close)
	t.Setenv("DOCKER_HOST", "tcp://"+strings.TrimPrefix(daemon.URL, "http://"))
	t.Setenv("DOCKER_API_VERSION", "1.47")
	t.Setenv("DOCKER_TLS_VERIFY", "")
	root := t.TempDir()
	runner := filepath.Join(root, "runner.ts")
	if err := os.WriteFile(runner, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	document := `{"passed":1,"gate":{"used":true},"results":[{"workflow":"checkout","outcome":{"verdict":"pass"},"startedAt":"2026-09-04T12:00:00Z","finishedAt":"2026-09-04T12:00:02Z"}]}`
	if err := os.WriteFile(filepath.Join(bin, "node"), []byte("#!/bin/sh\ncat > /dev/null\n"+during+"\nprintf '%s' '"+document+"'\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	o, err := New(Options{
		Root: root, Branch: "final-report", Getenv: func(string) string { return "" },
		Manifest: m,
	})
	if err != nil {
		t.Fatal(err)
	}
	return o, runner
}

func TestReportingUsesTheFinalWorkflowVerdict(t *testing.T) {
	for _, cell := range []struct {
		name        string
		synthesized bool
		// service is the one the manifest has. The environment runs web.
		service, want string
	}{
		{"a response was made up", true, "web", "unverified"},
		{"everything was real", false, "web", "pass"},
		{"the manifest does not have the opened service", false, "shop", "unverified"},
	} {
		t.Run(cell.name, func(t *testing.T) {
			report, emitted := finalReportingRun(t, cell.synthesized, cell.service)
			want := cell.want
			for _, field := range []string{"value", "passed", "unverified", "state"} {
				t.Run(field, func(t *testing.T) {
					kind := events.AgentFinished
					var expected any = "complete"
					switch field {
					case "value":
						kind, expected = events.AgentVerdict, want
					case "passed":
						expected = report.Passed
					case "unverified":
						expected = report.Unverified
					}
					var values []any
					for _, e := range emitted {
						if e.Type == kind {
							values = append(values, e.Data[field])
						}
					}
					gotJSON, _ := json.Marshal(values)
					wantJSON, _ := json.Marshal([]any{expected})
					if string(gotJSON) != string(wantJSON) {
						t.Errorf("%s: got %s, want %s", field, gotJSON, wantJSON)
					}
				})
			}
		})
	}
}

func TestHostedPlanVerdict(t *testing.T) {
	for _, id := range []string{"", "browser-id"} {
		o := reportingOrchestrator(t, "", "")
		sink := &finalReportSink{}
		o.AddSink(sink)
		started := o.opts.Clock.Now()
		o.opts.Repository = "acme/shop"
		h := report.History{Complete: true, Checks: []report.HistoryCheck{{Kind: "check", Name: "ledger", Key: "check|ledger", Result: "fail"}}}
		o.ReportTaskPlan(t.Context(), TaskPlan{ID: id, Scope: "app", Verdict: "fail", Summary: "Scope: app.", Started: started, Repeat: "Choose Whole app.", History: h})
		got := sink.events
		if id == "" {
			if len(got) != 4 || got[0].Type != events.AgentStarted || got[3].Type != events.AgentFinished {
				t.Fatalf("checks-only events: %v", got)
			}
			id = got[0].Data["run_id"].(string)
			got = got[1:3]
		}
		if len(got) != 2 || got[1].Type != events.ChecksFinished || got[1].Data["run_id"] != id || got[1].Data["repository"] != "acme/shop" || got[1].Data["started_at"] != started.UTC().Format(time.RFC3339Nano) || !strings.Contains(fmt.Sprint(got[1].Data["checks"]), "ledger") {
			t.Fatalf("history: %v", got)
		}
		var steps []string
		if err := json.Unmarshal([]byte(fmt.Sprint(got[0].Data["reproduction"])), &steps); err != nil || len(steps) != 2 || steps[0] != "Choose Whole app." || !strings.Contains(steps[1], "not the saved decisions") {
			t.Fatalf("steps: %v", steps)
		}
		if got[0].Type != events.AgentVerdict || got[0].Data["run_id"] != id || got[0].Data["value"] != "fail" || got[0].Data["summary"] != "Scope: app." || got[0].Data["workflow"] != "Overall checks (app)" {
			t.Fatalf("verdict: %v", got)
		}
	}
}

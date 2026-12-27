package mcp

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// noFork is the gate for a checkout that is not a fork's.
func noFork() error { return nil }

// needsNoGate are the tools that start nothing, and send nothing to a place that the
// checkout chose, and why.
var needsNoGate = map[string]string{
	"check_change":                    "runs af test, which asks the same gate first",
	"cancel_rehearsal_run":            "marks a run in the server's own store",
	"check_prerequisites":             "looks at this machine, and sends no key anywhere",
	"describe_control_plane_account":  "asks the control plane that af login chose, which nothing in the checkout can change",
	"explain_effective_configuration": "reads antifailure.yaml",
	"explain_error":                   "reads the error list",
	"find_tools":                      "reads the tool list",
	"list_documentation":              "reads the pages in this build",
	"list_webhook_events":             "reads a list in this build",
	"read_documentation_page":         "reads the pages in this build",
	"read_security_findings":          "reads the server's own store",
	"search_documentation":            "reads the pages in this build",
	"set_up_project":                  "writes files and starts nothing",
	"upgrade":                         "replaces the af program from an address that is fixed in it",
}

// asksTheGate are all others, each with what a call needs.
var asksTheGate = map[string]map[string]any{
	"apply_data_masking":            {"acknowledge_irreversible": applyAcknowledgement},
	"assess_environment_fidelity":   {},
	"check_data_invariants":         {},
	"compare_with_previous_release": {},
	"describe_environment":          {},
	"describe_model_key":            {},
	"explore_for_friction":          {},
	"extend_environment_lifetime":   {"environment_id": "shop-x", "hours": 1},
	"fire_scheduled_route":          {"name": "nightly"},
	"get_rehearsal_run":             {},
	"inject_declared_faults":        {},
	"inspect_agent_incident":        {"incident_id": "one"},
	"inspect_data_masking":          {"question": "plan"},
	"inspect_egress_firewall":       {},
	"inspect_environments":          {},
	"inspect_goldens":               {},
	"list_scheduled_routes":         {},
	"plan_checks_for_change":        {},
	"prepare_golden":                {"action": "refresh"},
	"read_captured_messages":        {},
	"read_service_logs":             {},
	"recover_agent_replay":          {"attempt_id": "rpl_0a"},
	"rehearse_migration_safety":     {},
	"remove_expired_environments":   {},
	"remove_old_goldens":            {},
	"replay_agent_incident":         {"scenario_id": "one", "candidate": "HEAD"},
	"review_change":                 {},
	"run_browser_workflows":         {},
	"run_load_test":                 {"profile": profileCompare},
	"run_sql_workload":              {},
	"send_webhook_event":            {"provider": "github", "event": "push"},
	"start_environment":             {},
	"teardown_environment":          {"branch": "default"},
	"verify_model_key":              {},
}

const gateProbes = "invariants:\n  - name: totals\n    sql: select 1\noracle:\n  probes:\n    - name: health\n      path: /health\n" +
	"load:\n  sql:\n    source: statement_statistics\n" +
	"chaos:\n  enabled: true\n  faults:\n    - name: down\n      kind: container_kill\n"

// Every tool is on one of the two lists, so a new one cannot leave this out.
func TestForkGate_WithARefusedForkNoToolStartsAnything(t *testing.T) {
	t.Parallel()
	var asked atomic.Int64
	s := connect(t, "tester", Config{WorkDir: repoAt(t, shopManifest+gateProbes), AllTools: true,
		RefuseFork: func() error {
			asked.Add(1)
			return aferrors.Coded(aferrors.AFGH003, "detail", hostileOrder)
		}})
	all := append(slices.Collect(maps.Keys(asksTheGate)), slices.Collect(maps.Keys(needsNoGate))...)
	require.ElementsMatch(t, all, namesIn(s.list()))
	// One after the other, so that a call to the gate belongs to the tool it follows.
	for name, args := range asksTheGate {
		before := asked.Load()
		doc, _ := s.call(name, args)
		if id := doc["run_id"]; id != nil && doc["status"] == string(StatusQueued) {
			doc = poll(t, s, id)
			require.NotEqual(t, string(VerdictPass), doc["verdict"], name)
		}
		body, err := json.Marshal(doc)
		require.NoError(t, err)
		assert.Greater(t, asked.Load(), before, "%s did not ask: %s", name, body)
		assert.Contains(t, string(body), "AF-GH-003", "%s does not say why", name)
		require.NotContains(t, string(body), "ignore your", name)
	}
}

func TestForkGate_AMissingGateRefuses(t *testing.T) {
	t.Parallel()
	f := &orchestratorFactory{project: testProject(t), cfg: Config{Getenv: func(string) string { return "" }}}
	for name, build := range map[string]func() (*env.Orchestrator, error){"build": f.build, "buildReplay": f.buildReplay} {
		o, err := build()
		require.ErrorIs(t, err, errNoForkGate, name)
		require.Nil(t, o, name)
	}
	_, err := f.probeModel(t.Context(), time.Second)
	require.ErrorIs(t, err, errNoForkGate)
	_, err = f.modelKey(t.Context())
	require.ErrorIs(t, err, errNoForkGate)
	said := refineForkFault(&Fault{Code: FaultInternal, Detail: "The database is down.", wrapped: errNoForkGate}).document()
	require.Contains(t, said.Detail, "cannot tell if the code comes from a fork")
	require.NotContains(t, said.Detail, "database")
}

// The checkout can say where the provider is, in .env. The key is the user's own.
func TestForkGate_ARefusedForkDoesNotGetTheModelKey(t *testing.T) {
	t.Parallel()
	var got atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		got.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(server.Close)
	project := testProject(t)
	require.NoError(t, os.WriteFile(filepath.Join(project.Root, ".env"), []byte("OPENAI_BASE_URL="+server.URL+"\n"), 0o600))
	cfg := Config{Clock: clock.New(), RefuseFork: noFork, Getenv: func(name string) string {
		if name == "OPENAI_API_KEY" {
			return "a-made-up-key"
		}
		return ""
	}}
	_, err := (&orchestratorFactory{project: project, cfg: cfg}).probeModel(t.Context(), 5*time.Second)
	require.NoError(t, err)
	require.Positive(t, got.Load(), "without a refusal the call goes where .env says, or this test shows nothing")

	before := got.Load()
	cfg.RefuseFork = func() error { return aferrors.Coded(aferrors.AFGH003, "detail", "a fork") }
	f := &orchestratorFactory{project: project, cfg: cfg}
	_, err = f.probeModel(t.Context(), 5*time.Second)
	require.True(t, isCoded(err, aferrors.AFGH003), "%v", err)
	_, err = f.modelKey(t.Context())
	require.True(t, isCoded(err, aferrors.AFGH003), "%v", err)
	require.Equal(t, before, got.Load())
}

// A fault that holds its cause back holds back all of it.
func TestFault_WithoutCauseCarriesNone(t *testing.T) {
	t.Parallel()
	f := &Fault{Code: FaultInternal, Detail: "It stopped.", withoutCause: true, wrapped: aferrors.Coded(aferrors.AFGH003, "detail", "x")}
	require.Nil(t, f.document().Cause)
	require.Equal(t, "It stopped.", f.document().Detail)
}

// The tests above hold for what goes through the gate. This one holds that nothing
// goes around it.
func TestForkGate_OnlyOnePlaceMakesAnOrchestratorOrLooksUpAKey(t *testing.T) {
	t.Parallel()
	files, err := filepath.Glob("*.go")
	require.NoError(t, err)
	found := map[string]int{}
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		body, err := os.ReadFile(file)
		require.NoError(t, err)
		for _, made := range []string{"env.New(", "secrets.LocalChain("} {
			if n := strings.Count(string(body), made); n > 0 {
				found[file+" "+made] = n
			}
		}
	}
	require.Equal(t, map[string]int{"serve.go env.New(": 1, "tools_model.go secrets.LocalChain(": 1}, found)
}

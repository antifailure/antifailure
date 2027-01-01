package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/state"
)

// maxDefaultListTokens is the ceiling on what a client loads when it connects,
// at four bytes for each token. The whole list was 29,000 when this was set.
const maxDefaultListTokens = 6000

// toolsBefore are the names that were served before the list was shortened.
// Clients, scripts and saved prompts use them.
var toolsBefore = []string{
	"apply_data_masking", "assess_environment_fidelity", "cancel_rehearsal_run", "check_data_invariants",
	"check_prerequisites", "compare_with_previous_release", "describe_control_plane_account",
	"describe_environment", "describe_model_key", "explain_effective_configuration", "explain_error",
	"explore_for_friction", "extend_environment_lifetime", "fire_scheduled_route", "get_rehearsal_run",
	"inject_declared_faults", "inspect_agent_incident", "inspect_data_masking", "inspect_egress_firewall",
	"inspect_environments", "inspect_goldens", "list_documentation", "list_scheduled_routes",
	"list_webhook_events", "plan_checks_for_change", "prepare_golden", "read_captured_messages",
	"read_documentation_page", "read_security_findings", "read_service_logs", "recover_agent_replay",
	"rehearse_migration_safety", "remove_expired_environments", "remove_old_goldens",
	"replay_agent_incident", "review_change", "run_browser_workflows", "run_load_test",
	"run_sql_workload", "search_documentation", "send_webhook_event", "start_environment",
	"teardown_environment", "upgrade", "verify_model_key",
}

const shopManifest = "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n"

// repoAt is a git repository, with a manifest when one is given.
func repoAt(t *testing.T, manifest string) string {
	t.Helper()
	root := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(root, ".git"), 0o755))
	if manifest != "" {
		writeManifest(t, root, manifest)
	}
	return root
}

func writeManifest(t *testing.T, root, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(root, "antifailure.yaml"), []byte(body), 0o644))
}

// session is a client connected to the real Serve, one frame at a time, so that
// a test can change the disk between two calls.
type session struct {
	t      *testing.T
	in     *io.PipeWriter
	out    *bufio.Reader
	served chan error
	// notes are the notifications read so far.
	notes []string
	init  map[string]any
}

func connect(t *testing.T, client string, cfg Config) *session {
	t.Helper()
	inRead, inWrite := io.Pipe()
	outRead, outWrite := io.Pipe()
	cfg.In, cfg.Out, cfg.Version = inRead, outWrite, "test"
	if cfg.RefuseFork == nil {
		cfg.RefuseFork = noFork
	}
	s := &session{t: t, in: inWrite, out: bufio.NewReader(outRead), served: make(chan error, 1)}
	go func() {
		err := Serve(context.Background(), cfg)
		// Closed on both sides, so that a server that stopped fails the test at
		// once and does not block it.
		_ = inRead.Close()
		_ = outWrite.Close()
		s.served <- err
	}()
	t.Cleanup(func() {
		_ = inWrite.Close()
		select {
		case <-s.served:
		case <-time.After(30 * time.Second):
			t.Error("the server did not stop")
		}
	})
	s.init = s.ask("initialize", map[string]any{"protocolVersion": "2025-06-18",
		"clientInfo": map[string]any{"name": client, "version": "1"}})
	return s
}

func (s *session) ask(method string, params any) map[string]any {
	s.t.Helper()
	body, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 7, "method": method, "params": params})
	require.NoError(s.t, err)
	_, err = s.in.Write(append(body, '\n'))
	require.NoError(s.t, err)
	for {
		line, err := s.out.ReadString('\n')
		require.NoError(s.t, err, "the server stopped answering")
		var frame map[string]any
		require.NoError(s.t, json.Unmarshal([]byte(line), &frame))
		if note, ok := frame["method"].(string); ok {
			s.notes = append(s.notes, note)
			continue
		}
		require.Nil(s.t, frame["error"])
		return frame["result"].(map[string]any)
	}
}

func (s *session) call(name string, args map[string]any) (doc map[string]any, isError bool) {
	s.t.Helper()
	res := s.ask("tools/call", map[string]any{"name": name, "arguments": args})
	return res["structuredContent"].(map[string]any), res["isError"].(bool)
}

func (s *session) list() map[string]map[string]any {
	s.t.Helper()
	out := map[string]map[string]any{}
	for _, raw := range s.ask("tools/list", map[string]any{})["tools"].([]any) {
		tool := raw.(map[string]any)
		out[tool["name"].(string)] = tool
	}
	return out
}

func (s *session) instructions() string { return s.init["instructions"].(string) }

func namesIn[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for name := range m {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

func TestDefaultTools_AreFewAndSmall(t *testing.T) {
	t.Parallel()
	s := connect(t, "tester", Config{WorkDir: repoAt(t, shopManifest)})
	raw, err := json.Marshal(s.ask("tools/list", map[string]any{}))
	require.NoError(t, err)

	want := append([]string{}, defaultTools...)
	sort.Strings(want)
	require.Equal(t, want, namesIn(s.list()))
	require.Contains(t, want, "check_change")
	t.Logf("the default list is %d tools, %d bytes, about %d tokens", len(want), len(raw), len(raw)/4)
	require.LessOrEqual(t, len(raw)/4, maxDefaultListTokens,
		"the tools a client loads when it connects are too big. Shorten a description, or make the tool a specialist")
}

func TestDefaultTools_AFullListIsAboveTheCeiling(t *testing.T) {
	t.Parallel()
	// The ceiling has to be able to say no: the list it was written against is
	// still well above it.
	s := connect(t, "tester", Config{WorkDir: repoAt(t, shopManifest), AllTools: true})
	raw, err := json.Marshal(s.ask("tools/list", map[string]any{}))
	require.NoError(t, err)
	t.Logf("the full list is %d bytes, about %d tokens", len(raw), len(raw)/4)
	require.Greater(t, len(raw)/4, 2*maxDefaultListTokens)
}

func TestOldNames_StillAnswerADirectCall(t *testing.T) {
	t.Parallel()
	s := connect(t, "tester", Config{WorkDir: repoAt(t, shopManifest)})
	require.Len(t, toolsBefore, 45)
	for _, name := range toolsBefore {
		// Another project's name is refused before a handler does anything, so this
		// reaches the tool and starts nothing.
		doc, isError := s.call(name, map[string]any{"project_id": "another"})
		require.True(t, isError, name)
		code := doc["code"]
		if code == string(FaultInvalidArgument) {
			// It has a required argument of its own, so the schema answered.
			require.NotEqual(t, "project_id", doc["field"], name)
			continue
		}
		require.Equal(t, string(FaultProjectMismatch), code, "%s: %v", name, doc)
	}
	// One old specialist all the way through, without opening it first.
	doc, isError := s.call("list_documentation", map[string]any{"project_id": "shop"})
	require.False(t, isError)
	require.Equal(t, "documentation_index", doc["kind"])

	doc, _ = s.call("no_such_tool", nil)
	require.Equal(t, string(FaultUnsupported), doc["code"], "an unknown name must be told apart from an old one")
}

func TestFindTools_OpensASpecialistUnderItsOwnNameAndTellsTheClient(t *testing.T) {
	t.Parallel()
	s := connect(t, "tester", Config{WorkDir: repoAt(t, shopManifest)})
	require.Equal(t, true, s.init["capabilities"].(map[string]any)["tools"].(map[string]any)["listChanged"])
	before := s.list()
	require.NotContains(t, before, "teardown_environment")
	require.Empty(t, s.notes)

	doc, isError := s.call("find_tools", map[string]any{"question": "teardown_environment"})
	require.False(t, isError)
	require.Equal(t, []string{"notifications/tools/list_changed"}, s.notes)
	opened := doc["opened"].([]any)
	require.Len(t, opened, 1)
	require.Equal(t, true, opened[0].(map[string]any)["destructive"])

	after := s.list()
	require.Len(t, after, len(before)+1)
	require.Contains(t, after, "teardown_environment")
	require.Equal(t, true, after["teardown_environment"]["annotations"].(map[string]any)["destructiveHint"])

	// Asked again with nothing new, the client is not told the list changed.
	doc, _ = s.call("find_tools", map[string]any{"question": "teardown_environment"})
	require.Len(t, s.notes, 1)
	require.Contains(t, doc["next_step"], "own name", "this client did read the list again")
}

func TestFindTools_SaysSoWhenTheClientNeverReadTheListAgain(t *testing.T) {
	t.Parallel()
	s := connect(t, "tester", Config{WorkDir: repoAt(t, shopManifest)})
	s.list()
	s.call("find_tools", map[string]any{"question": "read_service_logs"})
	doc, _ := s.call("find_tools", map[string]any{"question": "read_service_logs"})
	require.Contains(t, doc["next_step"], "af mcp --tools all")
	require.Contains(t, doc["summary"], "has not read the tool list")
}

func TestFindTools_WithNoMatchNamesEverySpecialistAndOpensNone(t *testing.T) {
	t.Parallel()
	s := connect(t, "tester", Config{WorkDir: repoAt(t, shopManifest)})
	for _, args := range []map[string]any{{}, {"question": "zzqx"}} {
		doc, isError := s.call("find_tools", args)
		require.False(t, isError)
		require.Empty(t, doc["opened"])
		require.Len(t, doc["others"], 48-len(defaultTools))
	}
	require.Empty(t, s.notes)
	require.Len(t, s.list(), len(defaultTools))
}

// The rule that matters more than the count. A person approves a destructive
// call because the client sees its own name and its own hint.
func TestNoGeneralToolCanRunAnother(t *testing.T) {
	t.Parallel()
	ran := 0
	p := &Project{ID: "test-project"}
	srv := NewServer(p.ID, nil, nil)
	srv.Register(newFindToolsTool(p, srv))
	srv.Register(&Tool{
		Name: "delete_everything", Description: "Delete it all.", Destructive: true,
		Input: &Schema{Type: "object", Properties: map[string]*Schema{"project_id": projectIDSchema()}},
		Handler: func(context.Context, *Call, map[string]any) (any, *Fault) {
			ran++
			return map[string]any{}, nil
		},
	})
	srv.ShowOnly([]string{"find_tools"})

	require.Equal(t, []string{"project_id", "question"}, sortedKeys(srv.tools["find_tools"].Input.Properties),
		"find_tools must have no way to carry another tool's arguments")
	got := converse(t, srv, initFrame,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"find_tools","arguments":{"question":"delete_everything"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"find_tools","arguments":{"question":"delete_everything","arguments":{}}}}`)
	require.Zero(t, ran, "opening a tool ran it")
	last := got[len(got)-1]["result"].(map[string]any)["structuredContent"].(map[string]any)
	require.Equal(t, string(FaultUnknownField), last["code"])
}

func TestHints_ADestructiveToolIsNeverADefaultAndKeepsItsHint(t *testing.T) {
	t.Parallel()
	s := connect(t, "tester", Config{WorkDir: repoAt(t, shopManifest), AllTools: true})
	var destructive, readOnly []string
	for name, tool := range s.list() {
		hints := tool["annotations"].(map[string]any)
		if hints["destructiveHint"].(bool) {
			destructive = append(destructive, name)
			require.NotContains(t, defaultTools, name)
			require.Equal(t, false, hints["readOnlyHint"], name)
		}
		if hints["readOnlyHint"].(bool) {
			readOnly = append(readOnly, name)
		}
	}
	require.ElementsMatch(t, []string{"apply_data_masking", "remove_expired_environments",
		"remove_old_goldens", "teardown_environment"}, destructive)
	for _, changes := range []string{"check_change", "set_up_project", "cancel_rehearsal_run"} {
		require.NotContains(t, readOnly, changes)
	}
}

func TestClientsThatIgnoreListChanged_GetEveryToolAtFirst(t *testing.T) {
	t.Parallel()
	for client, all := range map[string]bool{"codex-mcp-client": true, "Cursor": true, "cursor-vscode": false, "": false, "claude-code": false, "a-new-client": false} {
		s := connect(t, client, Config{WorkDir: repoAt(t, shopManifest)})
		got := s.list()
		if !all {
			require.Len(t, got, len(defaultTools), client)
			continue
		}
		require.Len(t, got, 48, client)
		require.Equal(t, true, got["teardown_environment"]["annotations"].(map[string]any)["destructiveHint"])
		doc, _ := s.call("find_tools", map[string]any{"question": "read_service_logs"})
		require.Len(t, doc["opened"], 1, "the search still answers")
		require.Empty(t, s.notes, "nothing changed, so nothing is announced")
	}
}

func TestFindTools_AnswersPlainQuestions(t *testing.T) {
	t.Parallel()
	s := connect(t, "tester", Config{WorkDir: repoAt(t, shopManifest)})
	for question, want := range map[string]string{
		"will my migration lock the orders table":         "rehearse_migration_safety",
		"read the email the app sent":                     "read_captured_messages",
		"get the sign in code from the inbox":             "read_captured_messages",
		"send traffic and see how slow it gets":           "run_load_test",
		"stop and delete the running copy of the app":     "teardown_environment",
		"see the logs of the web service":                 "read_service_logs",
		"which outside hosts did the app call":            "inspect_egress_firewall",
		"refresh the masked copy of production":           "prepare_golden",
		"trigger the nightly cron job":                    "fire_scheduled_route",
		"simulate a Stripe webhook":                       "send_webhook_event",
		"what happens when the database crashes":          "inject_declared_faults",
		"is docker installed on this machine":             "check_prerequisites",
		"free disk space from old copies":                 "remove_old_goldens",
		"start the app so I can click around":             "start_environment",
		"did any personal data leak through masking":      "inspect_data_masking",
		"list the security problems of the last run":      "read_security_findings",
		"is my anthropic api key working":                 "verify_model_key",
		"run the browser tests for the login form":        "run_browser_workflows",
		"update antifailure to the newest version":        "upgrade",
		"what url is the app running at":                  "describe_environment",
		"does the new version behave like the old one":    "compare_with_previous_release",
		"many concurrent queries on one table":            "run_sql_workload",
		"check that no order total is negative in the db": "check_data_invariants",
	} {
		doc, _ := s.call("find_tools", map[string]any{"question": question})
		var got []string
		for _, o := range doc["opened"].([]any) {
			got = append(got, o.(map[string]any)["name"].(string))
		}
		require.LessOrEqual(t, len(got), maxToolsOpened, question)
		require.Contains(t, got, want, question)
	}
}

// The texts call things by plain names. An agent that knows the names the settings
// and the tools use still has to find the same tool with them.
func TestFindTools_TheNamesInTheSettingsStillFindTheSameTool(t *testing.T) {
	t.Parallel()
	for question, want := range map[string]string{
		"golden":               "inspect_goldens",
		"refresh the golden":   "prepare_golden",
		"old goldens":          "remove_old_goldens",
		"masked copy":          "inspect_goldens",
		"masking":              "apply_data_masking",
		"sanitized data":       "apply_data_masking",
		"workflow":             "run_browser_workflows",
		"egress":               "inspect_egress_firewall",
		"oracle":               "explain_effective_configuration",
		"fidelity":             "assess_environment_fidelity",
		"manifest":             "explain_effective_configuration",
		"environment":          "assess_environment_fidelity",
		"start an environment": "start_environment",
		"extend environment":   "extend_environment_lifetime",
		"invariant":            "check_data_invariants",
		"persona":              "explore_for_friction",
		"rehearse":             "rehearse_migration_safety",
		"fault":                "inject_declared_faults",
		"task":                 "run_browser_workflows",
		"data rule":            "check_data_invariants",
		"app copy":             "start_environment",
		"safe database copy":   "inspect_goldens",
		"outside calls":        "inspect_egress_firewall",
		"compare two versions": "compare_with_previous_release",
		"expired environments": "remove_expired_environments",
	} {
		s := connect(t, "tester", Config{WorkDir: repoAt(t, shopManifest)})
		doc, _ := s.call("find_tools", map[string]any{"question": question})
		opened := doc["opened"].([]any)
		require.NotEmpty(t, opened, question)
		require.Equal(t, want, opened[0].(map[string]any)["name"], question)
	}
}

func TestToolWords_NameToolsThatExist(t *testing.T) {
	t.Parallel()
	s := connect(t, "tester", Config{WorkDir: repoAt(t, shopManifest), AllTools: true})
	all := s.list()
	for name := range toolWords {
		require.Contains(t, all, name)
	}
	for name := range worksWithoutProject {
		require.Contains(t, all, name)
	}
}

func TestProjectID_MayBeLeftOutAndAWrongOneIsRefused(t *testing.T) {
	t.Parallel()
	s := connect(t, "tester", Config{WorkDir: repoAt(t, shopManifest), AllTools: true})
	for name, tool := range s.list() {
		schema := tool["inputSchema"].(map[string]any)
		required, _ := schema["required"].([]any)
		require.NotContains(t, required, "project_id", name)
		require.Contains(t, schema["properties"], "project_id", name)
		require.Contains(t, tool["description"], `"shop"`, name)
	}
	doc, isError := s.call("explain_effective_configuration", map[string]any{})
	require.False(t, isError, "%v", doc)
	doc, isError = s.call("explain_effective_configuration", map[string]any{"project_id": "shop"})
	require.False(t, isError, "%v", doc)
	doc, isError = s.call("explain_effective_configuration", map[string]any{"project_id": "another"})
	require.True(t, isError)
	require.Equal(t, string(FaultProjectMismatch), doc["code"])
}

func TestProjectID_LeftOutOrNamedIsTheSameRequest(t *testing.T) {
	t.Parallel()
	s := connect(t, "tester", Config{WorkDir: repoAt(t, shopManifest),
		CheckChange: func(context.Context, CheckOptions) (report.Run, error) { return passingRun(), nil }})
	first, _ := s.call("check_change", map[string]any{"idempotency_key": "k"})
	again, isError := s.call("check_change", map[string]any{"idempotency_key": "k", "project_id": "shop"})
	require.False(t, isError, "%v", again)
	require.Equal(t, first["run_id"], again["run_id"])
	require.Equal(t, true, again["existing_run"])
}

// Setting a project up and checking it can happen in any order, and the file can
// come from the tool, a person or an editor.
func TestNoManifest_TheServerStartsAndSaysWhatIsMissing(t *testing.T) {
	t.Parallel()
	root := repoAt(t, "")
	s := connect(t, "tester", Config{WorkDir: root,
		CheckChange: func(context.Context, CheckOptions) (report.Run, error) { return passingRun(), nil }})
	require.Contains(t, s.instructions(), "no antifailure.yaml")
	require.Contains(t, s.instructions(), "set_up_project")
	require.Len(t, s.list(), len(defaultTools), "the list is the same before and after set up")

	// Check first.
	doc, isError := s.call("check_change", map[string]any{})
	require.True(t, isError)
	require.Equal(t, string(FaultNotSetUp), doc["code"])
	require.Contains(t, doc["detail"], "set_up_project")
	for _, name := range []string{"get_rehearsal_run", "teardown_environment", "inspect_environments"} {
		args := map[string]any{}
		if name == "get_rehearsal_run" {
			args["run_id"] = "run_00000000000000000000000000000000"
		}
		if name == "teardown_environment" {
			args["branch"] = "main"
		}
		doc, _ = s.call(name, args)
		require.Equal(t, string(FaultNotSetUp), doc["code"], name)
	}
	require.NoDirExists(t, filepath.Join(root, state.DirName), "a refused call must leave no trace")

	// The tools that need no project answer.
	doc, isError = s.call("explain_error", map[string]any{"code": "AF-MAN-001"})
	require.False(t, isError, "%v", doc)
	doc, isError = s.call("search_documentation", map[string]any{"query": "database source"})
	require.False(t, isError, "%v", doc)

	// A person writes the file, and the same session goes on.
	writeManifest(t, root, shopManifest)
	doc, isError = s.call("check_change", map[string]any{})
	require.False(t, isError, "%v", doc)
	require.Equal(t, []string{"notifications/tools/list_changed"}, s.notes)
	require.Contains(t, s.list()["check_change"]["description"], `"shop"`)
	doc, _ = s.call("check_change", map[string]any{"project_id": "another"})
	require.Equal(t, string(FaultProjectMismatch), doc["code"])
}

func TestNoManifest_SetUpThenEditThenCheckUsesTheEditedFile(t *testing.T) {
	t.Parallel()
	root := repoAt(t, "")
	s := connect(t, "tester", Config{WorkDir: root,
		SetUp: func(context.Context, map[string]string) (SetUpOutcome, error) {
			writeManifest(t, root, shopManifest)
			return SetUpOutcome{Project: "shop", Written: []string{"antifailure.yaml"}}, nil
		},
		CheckChange: func(context.Context, CheckOptions) (report.Run, error) { return passingRun(), nil }})
	doc, isError := s.call("set_up_project", map[string]any{})
	require.False(t, isError, "%v", doc)
	require.Equal(t, "shop", doc["project_id"])

	// Reading the documentation in between must not fix the draft in place.
	_, isError = s.call("search_documentation", map[string]any{"query": "services", "project_id": "shop"})
	require.False(t, isError)
	writeManifest(t, root, strings.Replace(shopManifest, "name: shop\n", "name: store\n", 1))
	_, isError = s.call("check_change", map[string]any{"project_id": "store"})
	require.False(t, isError, "the edited name is the project's name")

	// Set up a second time.
	doc, _ = s.call("set_up_project", map[string]any{})
	require.Equal(t, string(FaultAlreadySetUp), doc["code"])
}

func TestBrokenManifest_TheServerStartsAndNamesTheProblem(t *testing.T) {
	t.Parallel()
	root := repoAt(t, "version: 1\nname: shop\nservices: 4\n")
	s := connect(t, "tester", Config{WorkDir: root,
		CheckChange: func(context.Context, CheckOptions) (report.Run, error) { return passingRun(), nil }})
	require.Contains(t, s.instructions(), "AF-MAN-")
	require.NotContains(t, s.instructions(), "Call set_up_project")
	doc, _ := s.call("check_change", map[string]any{})
	require.Equal(t, string(FaultNotSetUp), doc["code"])
	require.Contains(t, doc["detail"], "AF-MAN-", "the code says which problem it is")

	doc, _ = s.call("set_up_project", map[string]any{})
	require.Equal(t, string(FaultAlreadySetUp), doc["code"], "a broken file is still somebody's file")

	writeManifest(t, root, shopManifest)
	_, isError := s.call("check_change", map[string]any{})
	require.False(t, isError)
}

func TestServe_AProblemThatIsNotTheManifestStillStopsTheServer(t *testing.T) {
	t.Parallel()
	root := repoAt(t, shopManifest)
	require.NoError(t, os.WriteFile(filepath.Join(root, state.DirName), []byte("a file, not a folder"), 0o644))
	require.Error(t, Serve(context.Background(), Config{WorkDir: root, In: strings.NewReader(""), Out: io.Discard}))
}

func TestNoManifest_AProblemThatIsNotTheManifestIsNotBlamedOnIt(t *testing.T) {
	t.Parallel()
	root := repoAt(t, "")
	s := connect(t, "tester", Config{WorkDir: root})
	writeManifest(t, root, shopManifest)
	require.NoError(t, os.WriteFile(filepath.Join(root, state.DirName), []byte("a file, not a folder"), 0o644))
	doc, _ := s.call("inspect_environments", map[string]any{})
	require.Equal(t, string(FaultSafetyUnavailable), doc["code"])
	require.NotContains(t, doc["detail"], "antifailure.yaml")
}

func TestNoProjectFault_AnErrorWithACodeThatIsNotTheManifests(t *testing.T) {
	t.Parallel()
	doc := noProjectFault(aferrors.Coded(aferrors.AFRUN003, "pid", "7")).document()
	require.Equal(t, string(FaultSafetyUnavailable), doc.Code)
	require.NotContains(t, doc.Detail, "antifailure.yaml")
}

package cli_test

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
)

// agentAdds is what the shop needs so that every tool that tests an application has
// something to test. The rule with methods makes the sidecar read inside TLS, which is
// what once replaced every service on every start.
const agentAdds = `
personas:
  - name: visitor
    login: none
workflows:
  - name: read-the-page
    description: Open the shop and read that it is open.
    persona: visitor
    start_path: /index.html
    expect: ["The shop is open"]
explore:
  enabled: true
  goals:
    - name: is-it-open
      goal: Find that the shop is open
      persona: visitor
      start_path: /index.html
      budget: {steps: 4}
egress:
  default: block
  rules:
    - host: api.example.com
      mode: allow
      methods: [GET]
load:
  enabled: true
  source: none
  safe_routes: ["GET /index.html"]
  sql: {source: declared, script: workload.yaml, clients: 2, duration: 2s}
chaos:
  enabled: true
  faults:
    - {name: app-stops, kind: container_kill, target: service, service: api, after: 1s, hold: 1s}
`

const agentWorkload = `sql_workload: shop
transactions:
  - transaction: read
    weight: 1
    statements:
      - label: orders
        sql: SELECT count(*) FROM orders
`

const callsOut = `#!/bin/sh
echo "Content-Type: text/plain"
echo
wget -q -T 5 -O - http://blocked.example.com/ 2>&1 || true
echo called
`

// agent is a coding agent that talks to af mcp in a process of its own.
type agent struct {
	t       *testing.T
	in      io.WriteCloser
	out     *bufio.Reader
	project string
	id      int
}

type agentCopy struct {
	Code    string
	Rebuilt []string
	Note    string
}

type agentAnswer struct {
	Status      string
	Verdict     string
	Summary     string
	RunID       string `json:"run_id"`
	Copy        *agentCopy
	Containment *struct {
		Decisions int `json:"decisions_read"`
	}
	Error *struct{ Code, Detail string }

	raw string
}

// An answer has only the parts it can speak for. A run that was refused names no copy,
// so a part that is missing stops the test with the whole answer, which has the reason.
func part[T any](t require.TestingT, got agentAnswer, name string, p *T) T {
	if p == nil {
		require.FailNow(t, "the answer has no "+name, got.raw)
	}
	return *p
}

func (got agentAnswer) copied(t require.TestingT) agentCopy { return part(t, got, "copy", got.Copy) }

func (got agentAnswer) decisions(t require.TestingT) int {
	return part(t, got, "containment", got.Containment).Decisions
}

func (got agentAnswer) detail(t require.TestingT) string {
	return part(t, got, "error", got.Error).Detail
}

func startAgent(s *shop, af string) *agent {
	s.t.Helper()
	cmd := exec.Command(af, "mcp", "--tools", "all")
	cmd.Dir = s.dir
	in, err := cmd.StdinPipe()
	require.NoError(s.t, err)
	out, err := cmd.StdoutPipe()
	require.NoError(s.t, err)
	log, err := os.Create(filepath.Join(s.t.TempDir(), "mcp.log"))
	require.NoError(s.t, err)
	cmd.Stderr = log
	require.NoError(s.t, cmd.Start())
	a := &agent{t: s.t, in: in, out: bufio.NewReaderSize(out, 1<<20)}
	s.t.Cleanup(func() {
		_ = in.Close()
		_ = cmd.Wait()
		_ = log.Close()
		if s.t.Failed() {
			body, _ := os.ReadFile(log.Name())
			s.t.Logf("af mcp said: %s", body)
		}
	})
	for _, line := range strings.Split(string(must(os.ReadFile(filepath.Join(s.dir, "antifailure.yaml")))), "\n") {
		if name, ok := strings.CutPrefix(line, "name: "); ok {
			a.project = name
		}
	}
	a.send("initialize", map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "test", "version": "1"}})
	a.read()
	return a
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func (a *agent) send(method string, params any) {
	a.t.Helper()
	a.id++
	raw, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": a.id, "method": method, "params": params})
	require.NoError(a.t, err)
	_, err = a.in.Write(append(raw, '\n'))
	require.NoError(a.t, err)
}

func (a *agent) read() json.RawMessage {
	a.t.Helper()
	for {
		line, err := a.out.ReadBytes('\n')
		require.NoError(a.t, err)
		var frame struct {
			ID     int
			Result json.RawMessage
			Error  json.RawMessage
		}
		require.NoError(a.t, json.Unmarshal(line, &frame), string(line))
		if frame.ID == a.id {
			require.Empty(a.t, string(frame.Error))
			return frame.Result
		}
	}
}

// ask calls one tool and gives its first answer.
func (a *agent) ask(tool string, args map[string]any) agentAnswer {
	a.t.Helper()
	all := map[string]any{"project_id": a.project}
	for k, v := range args {
		all[k] = v
	}
	a.send("tools/call", map[string]any{"name": tool, "arguments": all})
	var body struct{ StructuredContent json.RawMessage }
	raw := a.read()
	require.NoError(a.t, json.Unmarshal(raw, &body), string(raw))
	var got agentAnswer
	require.NoError(a.t, json.Unmarshal(body.StructuredContent, &got), string(raw))
	got.raw = string(body.StructuredContent)
	if got.Error == nil && got.Verdict == "" && got.Copy == nil && got.RunID == "" {
		a.t.Logf("%s answered %s", tool, raw)
	}
	return got
}

// wait polls a run to its end.
func (a *agent) wait(runID string) agentAnswer {
	a.t.Helper()
	require.NotEmpty(a.t, runID)
	for end := time.Now().Add(6 * time.Minute); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		got := a.ask("get_rehearsal_run", map[string]any{"run_id": runID})
		if got.Status != "queued" && got.Status != "running" && got.Status != "submitted" {
			a.t.Logf("%s %s copy=%+v %.400s %+v", got.Status, got.Verdict, got.Copy, got.Summary, got.Error)
			return got
		}
	}
	a.t.Fatal("the run did not end")
	return agentAnswer{}
}

func (a *agent) run(tool string, args map[string]any) agentAnswer {
	a.t.Helper()
	a.t.Log(tool)
	return a.wait(a.ask(tool, args).RunID)
}

// address is where the copy answers now.
func (s *shop) address() string {
	s.t.Helper()
	code, out, errs := s.af(s.t.Context(), "status", "-o", "json")
	require.Zero(s.t, code, out+errs)
	var doc struct{ URL string }
	require.NoError(s.t, json.Unmarshal([]byte(out), &doc))
	require.NotEmpty(s.t, doc.URL, out)
	return doc.URL
}

func (s *shop) page(path string) string {
	s.t.Helper()
	res, err := http.Get(s.address() + path)
	require.NoError(s.t, err)
	defer func() { _ = res.Body.Close() }()
	body, err := io.ReadAll(res.Body)
	require.NoError(s.t, err)
	return string(body)
}

// lasting are the containers that are not a service of the application, which nothing here
// may replace.
func (s *shop) lasting() map[string]string {
	s.t.Helper()
	out := map[string]string{}
	for name, c := range s.containers() {
		if c.kind != dockerutil.KindService {
			out[name] = c.id
		}
	}
	return out
}

type stopped struct{ said string }

func (s *stopped) Errorf(format string, args ...any) { s.said += fmt.Sprintf(format, args...) }
func (s *stopped) FailNow()                          { runtime.Goexit() }

// The second of two tools was refused because the first held the branch. Its answer has
// no copy, and the test died of a nil pointer before it could say so.
func TestAgentAnswer_AMissingPartStopsWithTheReason(t *testing.T) {
	const refused = `{"status":"failed","verdict":"INCONCLUSIVE","error":{"code":"BRANCH_LOCKED","detail":"AF-RUN-003"}}`
	for name, read := range map[string]func(require.TestingT, agentAnswer){
		"copy":        func(t require.TestingT, got agentAnswer) { got.copied(t) },
		"containment": func(t require.TestingT, got agentAnswer) { got.decisions(t) },
		"error":       func(t require.TestingT, got agentAnswer) { got.Error = nil; got.detail(t) },
	} {
		got := agentAnswer{raw: refused}
		require.NoError(t, json.Unmarshal([]byte(refused), &got))
		s, done, panicked := &stopped{}, make(chan struct{}), any(nil)
		go func() {
			defer close(done)
			defer func() { panicked = recover() }()
			read(s, got)
		}()
		<-done
		require.Nil(t, panicked, name)
		require.Contains(t, s.said, "the answer has no "+name)
		require.Contains(t, s.said, "BRANCH_LOCKED", "the reason")
	}
}

// The agent edits the code and asks a specialist again. Only check_change used to bring
// the copy up to date, so every other tool gave a verdict about the code before the edit.
func TestLive_EveryToolTestsTheCodeAsItIsNow(t *testing.T) {
	s := newShop(t)
	af := filepath.Join(t.TempDir(), "af")
	build := exec.Command("go", "build", "-o", af, "github.com/antifailure/antifailure/engine/cmd/af")
	out, err := build.CombinedOutput()
	require.NoError(t, err, string(out))
	require.NoError(t, os.Symlink(filepath.Dir(filepath.Dir(s.runner)), filepath.Join(s.dir, "runner")))
	manifest := string(must(os.ReadFile(filepath.Join(s.dir, "antifailure.yaml"))))
	s.write("antifailure.yaml", manifest+agentAdds)
	s.write("workload.yaml", agentWorkload)
	s.write("cgi-bin/call", callsOut)
	s.write("Dockerfile", strings.Replace(orderDockerfile, "COPY index.html /www/index.html\n",
		"COPY index.html /www/index.html\nCOPY cgi-bin /www/cgi-bin\n", 1))
	s.write(".gitignore", ".antifailure/\nrunner\n")
	s.commit("an application for every tool")
	a := startAgent(s, af)

	// Nothing is up, and no tool here starts anything.
	require.NotEqual(t, "PASS", a.run("run_browser_workflows", nil).Verdict)
	require.Empty(t, s.containers())

	up := a.run("start_environment", nil)
	require.Equal(t, "PASS", up.Verdict, "%+v", up)
	lasting := s.lasting()
	require.NotEmpty(t, lasting)

	n := 0
	edit := func() string {
		n++
		s.write("index.html", fmt.Sprintf("The shop is open, edition %d\n", n))
		return fmt.Sprintf("edition %d", n)
	}
	// The command line uses the copy as it is, and says so on the error stream.
	_, _, errs := s.af(t.Context(), "load", "smoke", "-o", "json")
	require.NotContains(t, errs, "older than the code")
	edit()
	_, body, errs := s.af(t.Context(), "load", "smoke", "-o", "json")
	require.Contains(t, errs, "older than the code on disk (api changed since)")
	require.True(t, json.Valid([]byte(body)), body)

	for _, one := range []struct {
		tool string
		args map[string]any
	}{
		{"run_browser_workflows", nil}, {"explore_for_friction", nil}, {"run_load_test", nil},
		{"run_sql_workload", nil}, {"inject_declared_faults", nil},
	} {
		words := edit()
		// A tool that only reads says it and changes nothing.
		was := s.containers()
		seen := a.ask("describe_environment", nil)
		require.Equal(t, "older", seen.copied(t).Code, "%+v", seen)
		require.Contains(t, seen.Summary, "api changed")
		require.Equal(t, was, s.containers())

		got := a.run(one.tool, one.args)
		require.Equal(t, "finished", got.Status, one.tool)
		require.Equal(t, []string{"api"}, got.copied(t).Rebuilt, one.tool)
		require.Equal(t, "current", got.copied(t).Code, one.tool)
		require.Contains(t, s.page("/index.html"), words, one.tool)
		require.Equal(t, lasting, s.lasting(), "the database and the sidecar stay: "+one.tool)
	}
	require.Equal(t, "current", a.ask("describe_environment", nil).copied(t).Code)

	// The two that answer at once.
	edit()
	got := a.ask("check_data_invariants", nil)
	require.Equal(t, []string{"api"}, got.copied(t).Rebuilt)
	require.Equal(t, "INCONCLUSIVE", got.Verdict, "the new code has written nothing: "+got.Summary)
	got = a.ask("check_data_invariants", nil)
	require.Equal(t, "PASS", got.Verdict, got.Summary)

	require.Contains(t, s.page("/cgi-bin/call"), "called")
	before := a.ask("inspect_egress_firewall", nil)
	require.Empty(t, before.copied(t).Rebuilt)
	require.NotZero(t, before.decisions(t), before.Summary)
	// A call in the two seconds before the update still counts, for clocks that differ.
	time.Sleep(3 * time.Second)
	edit()
	got = a.ask("inspect_egress_firewall", nil)
	require.Equal(t, []string{"api"}, got.copied(t).Rebuilt)
	require.Equal(t, "INCONCLUSIVE", got.Verdict, got.Summary)
	require.Contains(t, got.Summary, "has not been used yet")
	require.Contains(t, s.page("/cgi-bin/call"), "called")
	got = a.ask("inspect_egress_firewall", nil)
	require.NotContains(t, got.Summary, "has not been used yet")
	require.NotZero(t, got.decisions(t), got.Summary)
	require.LessOrEqual(t, got.decisions(t), before.decisions(t), "calls of the old code are left out")
	require.Equal(t, lasting, s.lasting())

	// The verdict itself is about the edit: a page that no longer says it is open fails.
	s.write("index.html", "Closed today\n")
	got = a.run("run_browser_workflows", nil)
	require.Equal(t, "FAIL", got.Verdict, got.Summary)
	edit()
	got = a.run("run_browser_workflows", nil)
	require.Equal(t, "PASS", got.Verdict, got.Summary)

	// Nothing changed.
	was := s.containers()
	start := time.Now()
	got = a.ask("check_data_invariants", nil)
	took := time.Since(start)
	t.Logf("nothing changed: check_data_invariants took %s", took)
	require.Equal(t, "PASS", got.Verdict)
	require.Empty(t, got.copied(t).Rebuilt)
	require.Equal(t, was, s.containers())
	require.Less(t, took, 3*time.Second)

	// Two at once: one rebuilds, the other waits for it and tests the same code.
	words := edit()
	first := a.ask("run_browser_workflows", nil)
	second := a.ask("run_load_test", nil)
	one, two := a.wait(first.RunID), a.wait(second.RunID)
	// A tool waits 15 seconds for the branch. On a slow machine the rebuild takes longer,
	// and the tool that waited is refused and says to ask again.
	again := func(tool string, got agentAnswer) agentAnswer {
		if got.Error == nil || got.Error.Code != "BRANCH_LOCKED" {
			return got
		}
		require.Equal(t, "INCONCLUSIVE", got.Verdict, got.raw)
		return a.run(tool, nil)
	}
	one, two = again("run_browser_workflows", one), again("run_load_test", two)
	require.Contains(t, s.page("/index.html"), words)
	for _, r := range []agentAnswer{one, two} {
		if r.Verdict == "PASS" {
			require.Equal(t, "current", r.copied(t).Code)
		}
	}
	require.Equal(t, 1, len(one.copied(t).Rebuilt)+len(two.copied(t).Rebuilt), "it is rebuilt once")

	// An edit while a tool runs.
	during := a.ask("run_load_test", map[string]any{"duration_seconds": 15})
	time.Sleep(8 * time.Second)
	edit()
	got = a.wait(during.RunID)
	require.Equal(t, "INCONCLUSIVE", got.Verdict, got.Summary)
	require.Equal(t, "older", got.copied(t).Code)
	require.Contains(t, got.Summary, "was edited while this ran")

	// A build that fails tests nothing, and the old copy keeps running.
	good := string(must(os.ReadFile(filepath.Join(s.dir, "Dockerfile"))))
	s.write("Dockerfile", good+"RUN exit 7\n")
	was = s.containers()
	got = a.run("run_browser_workflows", nil)
	require.Equal(t, "failed", got.Status)
	require.Equal(t, "INCONCLUSIVE", got.Verdict)
	require.Contains(t, got.detail(t), "nothing was tested")
	require.Equal(t, was, s.containers())

	// So does code that builds and does not start, and the next edit mends it.
	s.write("Dockerfile", good+"RUN rm /usr/sbin/httpd /bin/busybox-extras\n")
	got = a.run("run_browser_workflows", nil)
	require.NotEqual(t, "PASS", got.Verdict)
	s.write("Dockerfile", good)
	got = a.run("run_browser_workflows", nil)
	require.Equal(t, "PASS", got.Verdict, got.Summary)
	require.Equal(t, lasting, s.lasting(), "the database and the sidecar stay")

	// Settings the server does not have.
	s.write("antifailure.yaml", manifest+agentAdds+"# changed\n")
	got = a.run("run_browser_workflows", nil)
	require.Equal(t, "failed", got.Status)
	require.Contains(t, got.detail(t), "Restart the server")
}

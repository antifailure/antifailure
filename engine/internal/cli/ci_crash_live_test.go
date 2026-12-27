package cli_test

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/cli"
	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// The two crashes that every other check walks past, each planted in a small
// project and judged by the whole of af ci. On main before this, both runs said
// that the check passed.

const crashManifest = `version: 1
name: crash-live-test
services:
  - name: api
    kind: web
    path: .
    port: 3000
    health_path: /index.html
    command: exec httpd -f -p 3000 -h /www
    build: {strategy: dockerfile, dockerfile: Dockerfile}
  - name: worker
    kind: worker
    path: .
    command: exec sh /app/worker.sh
    build: {strategy: dockerfile, dockerfile: Dockerfile}
terminal_workflows:
  - name: orders-answer
    description: Ask for the orders and read that there are none.
    command: sh
    args: ["-c", "sleep 4; curl -s $AF_BASE_URL/cgi-bin/orders"]
    expect: ['"no orders"']
ui: {enabled: false}
`

const crashDockerfile = `FROM busybox:1.36
COPY orders account /www/cgi-bin/
COPY worker.sh /app/worker.sh
RUN echo ok > /www/index.html && chmod +x /www/cgi-bin/*
`

const (
	healthyOrders = "#!/bin/sh\necho 'served with 0 errors, no panic' >/proc/1/fd/2\nprintf 'content-type: text/plain\\r\\n\\r\\nno orders\\n'\n"
	healthyWorker = "while true; do echo 'polled, error count 0'; sleep 1; done\n"
	panicOrders   = "#!/bin/sh\nprintf 'panic: assignment to entry in nil map\\n\\ngoroutine 34 [running]:\\nmain.list()\\n' >/proc/1/fd/2\n" +
		"printf 'content-type: text/plain\\r\\n\\r\\nno orders\\n'\n"
	dyingWorker = "sleep 2; echo 'lost the queue connection'; exit 1\n"
	// It dies when a check that comes after the workflows tells it to, which the
	// base branch is never told.
	diesWhenTold = "while [ ! -e /tmp/die ]; do sleep 1; done; echo 'Error: told to stop'; exit 3\n"
	tellsIt      = "checks:\n  - {name: tells-it, service: worker, command: touch, args: [/tmp/die]}\n"
	// Only the access probe opens an account, as nobody. The base is probed too.
	healthyAccount = "#!/bin/sh\nprintf 'content-type: text/plain\\r\\n\\r\\nsign in first\\n'\n"
	panicAccount   = "#!/bin/sh\nprintf 'panic: no session\\n\\ngoroutine 7 [running]:\\nmain.account()\\n' >/proc/1/fd/2\n" +
		"printf 'content-type: text/plain\\r\\n\\r\\nsign in first\\n'\n"
	probesIt = "security:\n  access:\n    objects:\n      - {route: '/cgi-bin/account/{id}', id: '1', owner: {tenant: other, user: ann}, " +
		"object_class: another customer's account, canary: af-canary-ann-4711}\n"
	// Its last line is a key too short for the redactor. It sleeps because a service
	// that is dead before the copy is up stops the run, and nothing is watched then.
	pinKey     = "8k2qz1"
	printsKey  = "sleep 2; echo 'Error: no queue'; echo \"$QUEUE_PIN\"; exit 1\n"
	declaresIt = "    env: [{name: QUEUE_PIN}]\n"
	otherDeath = "sleep 2; echo 'could not read the orders table'; exit 1\n"
)

const (
	notReady     = "Not ready to merge"
	couldNotTell = "Could not tell if this is ready to merge"
)

type crashReport struct {
	Findings []struct {
		Rule, Level, Title, Detail, Quoted, Where string
		NotChecked                                bool `json:"not_checked"`
	} `json:"findings"`
}

func TestCI_ACrashNobodyLookedAtIsAFinding(t *testing.T) {
	needDaemon(t)
	runner, err := filepath.Abs(filepath.Join("..", "..", "..", "runner", "src", "main.ts"))
	require.NoError(t, err)
	if _, err := exec.LookPath("node"); err != nil && os.Getenv("AF_REQUIRE_RUNNER") == "" {
		t.Skip("skipped: node is not on PATH; set AF_REQUIRE_RUNNER to make this a failure")
	}
	// These runs are on somebody's own computer, also when a CI job runs the test.
	markers := map[string]bool{}
	env.InCI(func(k string) string { markers[k] = true; return "" })
	run := func(dir string, args ...string) (int, string) {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
		defer cancel()
		// The base twin reports its progress from a goroutine of its own.
		var out syncBuffer
		code := cli.Execute(ctx, args, cli.Options{
			Stdout: &out, Stderr: &out, Stdin: strings.NewReader(""),
			Getenv: func(name string) string {
				if name == "QUEUE_PIN" {
					return pinKey
				}
				if markers[name] {
					return ""
				}
				return os.Getenv(name)
			}, Clock: clock.New(), WorkDir: dir,
		})
		return code, out.String()
	}
	// The runs share one golden, which af down leaves for the next run.
	home := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(home, "antifailure.yaml"), []byte(crashManifest), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(home, "Dockerfile"), []byte(crashDockerfile), 0o600))
	t.Cleanup(func() {
		if code, out := run(home, "golden", "gc", "--all", "--yes"); code != 0 {
			t.Errorf("the golden this test made could not be removed: %s", out)
		}
	})
	cases := []struct {
		name                  string
		baseWorker            string
		orders, worker, extra string
		code                  int
		rule, level, says     string
		// wrote is what the service said, which only this computer shows.
		wrote string
		// answer is the first line of the report, where the crash alone decides it.
		// This small project has other checks that cannot run, such as the one for
		// injection, so without a crash the report never says ready here.
		answer string
		// manifest is added to the manifest. noBase runs on the main branch, where
		// there is nothing to compare with.
		manifest string
		noBase   bool
		// workerNeeds is added to the worker in the manifest.
		workerNeeds string
		// account and baseAccount answer the access probe. Empty is healthy.
		account, baseAccount string
	}{
		{name: "a worker that exits during the run", baseWorker: healthyWorker,
			orders: healthyOrders, worker: dyingWorker, code: 8,
			rule: "service.crashed", level: "fail", says: "The base branch did not do this.", wrote: "It wrote: lost the queue connection", answer: notReady},
		{name: "an api that logs a panic and answers 200", baseWorker: healthyWorker,
			orders: panicOrders, worker: healthyWorker, code: 8,
			rule: "service.logged_crash", level: "fail", says: "logged a crash and kept running", wrote: "assignment to entry in nil map", answer: notReady},
		{name: "a worker that died before the change as well", baseWorker: dyingWorker,
			orders: healthyOrders, worker: dyingWorker, extra: "# a comment\n", code: 0,
			rule: "service.crashed", level: "warn", says: "as it does on the base branch"},
		{name: "a worker that died before the change and now dies of something else", baseWorker: dyingWorker,
			orders: healthyOrders, worker: otherDeath, code: 8,
			rule: "service.crashed", level: "fail", says: "The base branch did not do this.", wrote: "could not read the orders table", answer: notReady},
		{name: "a worker that dies in a part the base is not driven through", baseWorker: diesWhenTold,
			orders: healthyOrders, worker: diesWhenTold, extra: "# a comment\n", manifest: tellsIt, code: 0,
			rule: "service.crashed", level: "warn", says: "was not driven through that part", answer: couldNotTell},
		{name: "a worker that dies with no base to compare with", baseWorker: dyingWorker, noBase: true,
			orders: healthyOrders, worker: dyingWorker, code: 8,
			rule: "service.crashed", level: "fail", says: "The base branch was not measured", answer: notReady},
		{name: "an api that logs a panic when the access probe comes", baseWorker: healthyWorker,
			orders: healthyOrders, worker: healthyWorker, account: panicAccount, manifest: probesIt, code: 8,
			rule: "service.logged_crash", level: "fail", says: "The base branch did not do this.", wrote: "It wrote: panic: no session", answer: notReady},
		{name: "an api that logged that panic before the change as well", baseWorker: healthyWorker,
			orders: healthyOrders, worker: healthyWorker, account: panicAccount, baseAccount: panicAccount, extra: "# a comment\n",
			manifest: probesIt, code: 0,
			rule: "service.logged_crash", level: "warn", says: "as it does on the base branch"},
		{name: "a worker that prints its key and dies", baseWorker: healthyWorker,
			orders: healthyOrders, worker: printsKey, workerNeeds: declaresIt, code: 8,
			rule: "service.crashed", level: "fail", says: "crashed with exit code 1", wrote: "It wrote: Error: no queue / [redacted]", answer: notReady},
		{name: "a worker that crashed and now finishes", baseWorker: dyingWorker,
			orders: healthyOrders, worker: "sleep 2; exit 0\n", code: 0},
		{name: "a change that crashes nothing", baseWorker: healthyWorker,
			orders: healthyOrders, worker: healthyWorker, extra: "# a comment\n", code: 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			write := func(name, body string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
			}
			git := func(args ...string) {
				cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...)
				out, err := cmd.CombinedOutput()
				require.NoError(t, err, string(out))
			}
			git("init", "-q", "-b", "main")
			write("antifailure.yaml", strings.Replace(crashManifest, "terminal_workflows:", c.workerNeeds+"terminal_workflows:", 1)+c.manifest)
			write("Dockerfile", crashDockerfile)
			write("orders", healthyOrders)
			write("worker.sh", c.baseWorker)
			write("account", cmp.Or(c.baseAccount, healthyAccount))
			git("add", "-A")
			git("commit", "-qm", "base")
			if !c.noBase {
				git("checkout", "-qb", "feature")
				write("orders", c.orders+c.extra)
				write("worker.sh", c.worker+c.extra)
				write("account", cmp.Or(c.account, healthyAccount))
				git("commit", "-qam", "change")
			}

			file := filepath.Join(t.TempDir(), "report.json")
			code, out := run(dir, "ci", "--runner", runner, "--report-json", file)
			raw, err := os.ReadFile(file)
			require.NoError(t, err, out)
			var rep crashReport
			require.NoError(t, json.Unmarshal(raw, &rep))

			require.NotContains(t, string(raw)+out, pinKey, "not in the report, the output or the comment")
			var rules []string
			for _, f := range rep.Findings {
				if !strings.HasPrefix(f.Rule, "service.") {
					continue
				}
				rules = append(rules, f.Rule)
				require.Equal(t, c.level, f.Level, out)
				require.Contains(t, f.Title+" "+f.Detail, c.says)
				require.Contains(t, []string{"", "Run af ci locally on this commit to see what it wrote or answered."}, f.Quoted)
				require.Equal(t, c.answer == couldNotTell, f.NotChecked, out)
			}
			require.Contains(t, out, report.AsText(c.wrote))
			require.NotContains(t, string(raw), "It wrote: ", "the report leaves the machine")
			if c.rule == "" {
				require.Empty(t, rules, out)
			} else {
				require.Equal(t, []string{c.rule}, rules, out)
			}
			require.Equal(t, c.code, code, out)
			if c.answer == notReady {
				require.Contains(t, out, "### Antifailure: "+notReady+"\n")
			} else {
				require.NotContains(t, out, notReady)
			}
		})
	}
}

// af test leaves its copy up. The worker that died in the first run is started
// again by the second, and dies again in it, so both say the same.
func TestLive_AfTestFindsAWorkerThatDiedAndFindsItAgain(t *testing.T) {
	env.InCI(func(k string) string { t.Setenv(k, ""); return "" })
	s := newShop(t)
	s.git("checkout", "-q", "main")
	name := fmt.Sprintf("af-crash-live-%d", time.Now().UnixNano()%1_000_000_000)
	s.write("antifailure.yaml", strings.Replace(crashManifest, "crash-live-test", name, 1))
	s.write("Dockerfile", crashDockerfile)
	s.write("orders", healthyOrders)
	s.write("account", healthyAccount)
	s.write("worker.sh", healthyWorker)
	s.commit("a worker")
	s.git("checkout", "-qB", "feature")
	s.write("worker.sh", dyingWorker)
	for _, started := range []bool{true, false} {
		code, doc := s.test()
		require.Equal(t, started, doc.Started)
		require.Equal(t, 1, doc.Passed, "the page still answers: %+v", doc)
		require.Equal(t, "Not ready to merge", doc.Answer)
		require.Equal(t, 8, code, "%+v", doc)
		var crashes []liveFinding
		for _, f := range doc.Findings {
			if strings.HasPrefix(f.Rule, "service.") {
				crashes = append(crashes, f)
			}
		}
		require.Len(t, crashes, 1, "%+v", doc)
		require.Equal(t, "service.crashed", crashes[0].Rule)
		require.Equal(t, "fail", crashes[0].Level)
		require.Contains(t, crashes[0].Detail, "The base branch did not do this. It wrote: lost the queue connection")
	}
}

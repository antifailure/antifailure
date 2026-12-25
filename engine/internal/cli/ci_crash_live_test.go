package cli_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/cli"
	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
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
COPY orders /www/cgi-bin/orders
COPY worker.sh /app/worker.sh
RUN echo ok > /www/index.html && chmod +x /www/cgi-bin/orders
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
	otherDeath   = "sleep 2; echo 'could not read the orders table'; exit 1\n"
)

const (
	notReady     = "Not ready to merge"
	couldNotTell = "Could not tell if this is ready to merge"
)

type crashReport struct {
	Findings []struct {
		Rule, Level, Title, Detail, Where string
		NotChecked                        bool `json:"not_checked"`
	} `json:"findings"`
}

func TestCI_ACrashNobodyLookedAtIsAFinding(t *testing.T) {
	requireDaemon(t)
	runner, err := filepath.Abs(filepath.Join("..", "..", "..", "runner", "src", "main.ts"))
	require.NoError(t, err)
	if _, err := exec.LookPath("node"); err != nil && os.Getenv("AF_REQUIRE_RUNNER") == "" {
		t.Skip("skipped: node is not on PATH; set AF_REQUIRE_RUNNER to make this a failure")
	}
	run := func(dir string, args ...string) (int, string) {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
		defer cancel()
		// The base twin reports its progress from a goroutine of its own.
		var out syncBuffer
		code := cli.Execute(ctx, args, cli.Options{
			Stdout: &out, Stderr: &out, Stdin: strings.NewReader(""),
			Getenv: os.Getenv, Clock: clock.New(), WorkDir: dir,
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
		// answer is the first line of the report, where the crash alone decides it.
		// This small project has other checks that cannot run, such as the one for
		// injection, so without a crash the report never says ready here.
		answer string
		// manifest is added to the manifest. noBase runs on the main branch, where
		// there is nothing to compare with.
		manifest string
		noBase   bool
	}{
		{name: "a worker that exits during the run", baseWorker: healthyWorker,
			orders: healthyOrders, worker: dyingWorker, code: 8,
			rule: "service.crashed", level: "fail", says: "The base branch did not do this. It wrote: lost the queue connection", answer: notReady},
		{name: "an api that logs a panic and answers 200", baseWorker: healthyWorker,
			orders: panicOrders, worker: healthyWorker, code: 8,
			rule: "service.logged_crash", level: "fail", says: "assignment to entry in nil map", answer: notReady},
		{name: "a worker that died before the change as well", baseWorker: dyingWorker,
			orders: healthyOrders, worker: dyingWorker, extra: "# a comment\n", code: 0,
			rule: "service.crashed", level: "warn", says: "as it does on the base branch"},
		{name: "a worker that died before the change and now dies of something else", baseWorker: dyingWorker,
			orders: healthyOrders, worker: otherDeath, code: 8,
			rule: "service.crashed", level: "fail", says: "could not read the orders table", answer: notReady},
		{name: "a worker that dies in a part the base is not driven through", baseWorker: diesWhenTold,
			orders: healthyOrders, worker: diesWhenTold, extra: "# a comment\n", manifest: tellsIt, code: 0,
			rule: "service.crashed", level: "warn", says: "was not driven through that part", answer: couldNotTell},
		{name: "a worker that dies with no base to compare with", baseWorker: dyingWorker, noBase: true,
			orders: healthyOrders, worker: dyingWorker, code: 8,
			rule: "service.crashed", level: "fail", says: "The base branch was not measured", answer: notReady},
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
			write("antifailure.yaml", crashManifest+c.manifest)
			write("Dockerfile", crashDockerfile)
			write("orders", healthyOrders)
			write("worker.sh", c.baseWorker)
			git("add", "-A")
			git("commit", "-qm", "base")
			if !c.noBase {
				git("checkout", "-qb", "feature")
				write("orders", c.orders+c.extra)
				write("worker.sh", c.worker+c.extra)
				git("commit", "-qam", "change")
			}

			file := filepath.Join(t.TempDir(), "report.json")
			code, out := run(dir, "ci", "--runner", runner, "--report-json", file)
			raw, err := os.ReadFile(file)
			require.NoError(t, err, out)
			var rep crashReport
			require.NoError(t, json.Unmarshal(raw, &rep))

			var rules []string
			for _, f := range rep.Findings {
				if !strings.HasPrefix(f.Rule, "service.") {
					continue
				}
				rules = append(rules, f.Rule)
				require.Equal(t, c.level, f.Level, out)
				require.Contains(t, f.Title+" "+f.Detail, c.says)
				require.Equal(t, c.answer == couldNotTell, f.NotChecked, out)
			}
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

// requireDaemon skips without a daemon, and fails where one is promised.
func requireDaemon(t *testing.T) {
	t.Helper()
	missing := t.Skipf
	if os.Getenv("AF_REQUIRE_DOCKER") != "" {
		missing = t.Fatalf
	}
	if os.Getenv("AF_SKIP_DOCKER") != "" {
		t.Skip("skipped: AF_SKIP_DOCKER is set")
	}
	docker, err := dockerutil.Client()
	if err != nil {
		missing("no Docker daemon: %v", err)
	}
	defer func() { _ = docker.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if _, err := docker.Ping(ctx, client.PingOptions{}); err != nil {
		missing("the Docker daemon did not answer: %v", err)
	}
}

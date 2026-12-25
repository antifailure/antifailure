package env

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

const cronManifest = `
version: 1
name: crons
services:
  - name: web
    kind: web
    command: node server.js
    port: 3000
  - name: tick
    kind: cron
    schedule: "* * * * *"
    health_path: /api/cron/tick
    depends_on: [web]
  - name: sync
    kind: cron
    schedule: "0 * * * *"
    health_path: /api/sync
    method: POST
  - name: sweep
    kind: cron
    schedule: "0 3 * * *"
    command: node sweep.js
`

func cronOrchestrator(t *testing.T, body string, getenv func(string) string) *Orchestrator {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "antifailure.yaml"), []byte(strings.TrimSpace(body)+"\n"), 0o644))
	m, err := manifest.Load(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)
	o, err := New(Options{
		Root: dir, Manifest: m, Branch: "feature/cron",
		Clock: clock.New(), Redactor: redact.New(), Progress: func(string) {}, Getenv: getenv,
	})
	require.NoError(t, err)
	return o
}

type recordedRequest struct {
	envID, service, method, path string
	body                         []byte
	headers                      map[string]string
}

type fakeRequester struct {
	got    []recordedRequest
	answer local.Delivery
	err    error
	// timeouts is what each request was told to wait.
	timeouts []time.Duration
}

func (f *fakeRequester) Request(_ context.Context, envID, service, method, path string, body []byte,
	headers map[string]string, timeout time.Duration,
) (local.Delivery, error) {
	f.timeouts = append(f.timeouts, timeout)
	f.got = append(f.got, recordedRequest{envID, service, method, path, body, headers})
	if f.err != nil {
		return local.Delivery{}, f.err
	}
	d := f.answer
	d.Service = service
	return d, nil
}

func TestCronSecretFor_IsPerEnvironmentAndLongEnoughForVercel(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	a, err := CronSecretFor(root, "env-a")
	require.NoError(t, err)
	b, err := CronSecretFor(root, "env-b")
	require.NoError(t, err)
	require.NotEqual(t, a, b)
	repeat, err := CronSecretFor(root, "env-a")
	require.NoError(t, err)
	require.Equal(t, a, repeat, "af up and af cron run must agree on the same root")
	require.GreaterOrEqual(t, len(a), 16, "Vercel asks for at least sixteen characters")
	require.True(t, strings.HasPrefix(a, "afcron_"))
}

func TestCronSources_OnlyForAManifestWithAPlatformCron(t *testing.T) {
	t.Parallel()
	withCron := cronOrchestrator(t, cronManifest, nil)
	require.Len(t, CronSources(withCron.opts.Manifest, withCron.opts.Root, "e1"), 1)

	without := cronOrchestrator(t, `
version: 1
name: plain
services:
  - name: web
    kind: web
    command: node server.js
    port: 3000
`, nil)
	require.Empty(t, CronSources(without.opts.Manifest, without.opts.Root, "e1"))
}

// The secret the shell holds under CRON_SECRET is production's on a machine
// that deploys. The chain must answer with the environment's own.
func TestSecretChain_AnswersCronSecretWithTheEnvironmentsNotTheShells(t *testing.T) {
	t.Parallel()
	production := "production-cron-secret-must-never-be-used"
	o := cronOrchestrator(t, cronManifest, func(name string) string {
		if name == CronSecretEnv {
			return production
		}
		return ""
	})
	v, _, ok, err := o.secretChain().Lookup(context.Background(), CronSecretEnv)
	require.NoError(t, err)
	require.True(t, ok)
	secret, err := CronSecretFor(o.opts.Root, o.envID)
	require.NoError(t, err)
	require.Equal(t, secret, v.Reveal())
	require.NotEqual(t, production, v.Reveal())
}

func TestCrons_ListsEveryCronAndSaysWhyOneCannotBeFired(t *testing.T) {
	t.Parallel()
	o := cronOrchestrator(t, cronManifest, nil)
	jobs := o.Crons()
	require.Len(t, jobs, 3)
	byName := map[string]CronJob{}
	for _, j := range jobs {
		byName[j.Name] = j
	}
	require.True(t, byName["tick"].Fireable())
	require.Equal(t, "web", byName["tick"].Service)
	require.Equal(t, "GET", byName["tick"].Method)
	require.Equal(t, "POST", byName["sync"].Method)
	require.True(t, byName["sync"].Fireable(), "the only web service is the target when none is named")
	require.False(t, byName["sweep"].Fireable())
	require.Contains(t, byName["sweep"].Reason, "command")
}

func TestCrons_AmbiguousTargetCannotBeFired(t *testing.T) {
	t.Parallel()
	o := cronOrchestrator(t, `
version: 1
name: two
services:
  - name: web
    kind: web
    command: node a.js
    port: 3000
  - name: admin
    kind: web
    command: node b.js
    port: 3001
  - name: tick
    kind: cron
    schedule: "* * * * *"
    health_path: /tick
`, nil)
	jobs := o.Crons()
	require.Len(t, jobs, 1)
	require.False(t, jobs[0].Fireable())
	require.Contains(t, jobs[0].Reason, "depends_on")
}

func TestFireWith_SendsThePlatformsRequest(t *testing.T) {
	t.Parallel()
	o := cronOrchestrator(t, cronManifest, nil)
	rq := &fakeRequester{answer: local.Delivery{URL: "http://127.0.0.1:1234/api/cron/tick", Status: 200,
		Body: "ok", Duration: 5 * time.Millisecond}}
	job, err := o.cronJob("tick")
	require.NoError(t, err)
	run, err := o.fireWith(context.Background(), job, rq)
	require.NoError(t, err)

	require.Len(t, rq.got, 1)
	got := rq.got[0]
	require.Equal(t, http.MethodGet, got.method)
	require.Equal(t, "/api/cron/tick", got.path)
	require.Equal(t, "web", got.service)
	require.Equal(t, o.envID, got.envID)
	secret, err := CronSecretFor(o.opts.Root, o.envID)
	require.NoError(t, err)
	require.Equal(t, "Bearer "+secret, got.headers["Authorization"])
	require.Equal(t, "vercel-cron/1.0", got.headers["User-Agent"])
	require.Empty(t, got.body, "a GET carries no body")
	require.Equal(t, 200, run.Status)
	require.Equal(t, "ok", run.Body)
	require.Equal(t, "5ms", run.Duration)
}

func TestFireWith_APostCarriesABody(t *testing.T) {
	t.Parallel()
	o := cronOrchestrator(t, cronManifest, nil)
	rq := &fakeRequester{answer: local.Delivery{Status: 204}}
	job, err := o.cronJob("sync")
	require.NoError(t, err)
	_, err = o.fireWith(context.Background(), job, rq)
	require.NoError(t, err)
	require.Equal(t, http.MethodPost, rq.got[0].method)
	require.NotEmpty(t, rq.got[0].body)
	require.Equal(t, "application/json", rq.got[0].headers["Content-Type"])
}

func TestFireWith_ARefusedRequestIsAnAnswerNotAFailure(t *testing.T) {
	t.Parallel()
	o := cronOrchestrator(t, cronManifest, nil)
	rq := &fakeRequester{answer: local.Delivery{Status: 401, Body: "Unauthorized"}}
	job, _ := o.cronJob("tick")
	run, err := o.fireWith(context.Background(), job, rq)
	require.NoError(t, err, "a 401 is a finding about the route, which the caller judges")
	require.Equal(t, 401, run.Status)
}

func TestFireWith_ATransportFailureIsCoded(t *testing.T) {
	t.Parallel()
	o := cronOrchestrator(t, cronManifest, nil)
	rq := &fakeRequester{err: errors.New("connection refused")}
	job, _ := o.cronJob("tick")
	_, err := o.fireWith(context.Background(), job, rq)
	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded))
	require.Equal(t, aferrors.AFRUN054, coded.Code())
	require.Contains(t, err.Error(), "connection refused")
}

func TestCronJob_RefusesAnUnknownNameAndListsTheDeclaredOnes(t *testing.T) {
	t.Parallel()
	o := cronOrchestrator(t, cronManifest, nil)
	_, err := o.cronJob("nope")
	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded))
	require.Equal(t, aferrors.AFRUN053, coded.Code())
	require.Contains(t, err.Error(), "sweep, sync, tick")
}

func TestCronJob_RefusesACronThatRunsACommand(t *testing.T) {
	t.Parallel()
	o := cronOrchestrator(t, cronManifest, nil)
	_, err := o.cronJob("sweep")
	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded))
	require.Equal(t, aferrors.AFRUN054, coded.Code())
}

func TestJudgeCronRun(t *testing.T) {
	t.Parallel()
	require.Empty(t, JudgeCronRun(CronRun{Status: 200}, 0, ""))
	require.Empty(t, JudgeCronRun(CronRun{Status: 204}, 0, ""))
	require.Contains(t, JudgeCronRun(CronRun{Status: 401}, 0, ""), "2xx")
	require.Contains(t, JudgeCronRun(CronRun{Status: 302}, 0, ""), "2xx", "a redirect from a job is not a run")
	moved := CronRun{Status: 308, RedirectsTo: "/api/tick/", Job: CronJob{Path: "/api/tick"}}
	require.Equal(t, "expected a 2xx, got 308, a redirect to /api/tick/. Vercel does not follow a redirect "+
		"from a cron. Set health_path to /api/tick/", JudgeCronRun(moved, 0, ""))
	require.Contains(t, JudgeCronRun(moved, 200, ""), "got 308, a redirect to /api/tick/")
	require.Empty(t, JudgeCronRun(moved, 308, ""), "a redirect that was asked for passes")
	require.Empty(t, JudgeCronRun(CronRun{Status: 401}, 401, ""), "asserting a 401 is how a test proves the secret is checked")
	require.Contains(t, JudgeCronRun(CronRun{Status: 200}, 201, ""), "201")
	require.Empty(t, JudgeCronRun(CronRun{Status: 200, Body: `{"ran":3}`}, 0, `"ran":3`))
	require.Contains(t, JudgeCronRun(CronRun{Status: 200, Body: "x"}, 0, "ran"), "does not contain")
	both := JudgeCronRun(CronRun{Status: 500, Body: "x"}, 0, "ran")
	require.Contains(t, both, "500")
	require.Contains(t, both, "ran")
}

func TestInjectCronSecret_GivesItToTheTargetOnlyAndKeepsADeclaredValue(t *testing.T) {
	t.Parallel()
	o := cronOrchestrator(t, `
version: 1
name: two
services:
  - name: web
    kind: web
    command: node a.js
    port: 3000
  - name: admin
    kind: web
    command: node b.js
    port: 3001
  - name: tick
    kind: cron
    schedule: "* * * * *"
    health_path: /tick
    depends_on: [web]
`, nil)
	spec := provider.EnvSpec{Services: []provider.ServiceSpec{{Name: "web"}, {Name: "admin"}}}
	require.NoError(t, o.injectCronSecret(&spec))
	secret, err := CronSecretFor(o.opts.Root, o.envID)
	require.NoError(t, err)
	require.Equal(t, secret, spec.Services[0].Env[CronSecretEnv].Reveal())
	require.Empty(t, spec.Services[1].Env, "a service no cron calls is not given the secret")

	spec = provider.EnvSpec{Services: []provider.ServiceSpec{{Name: "web",
		Env: map[string]secrets.Value{CronSecretEnv: secrets.New("declared")}}}}
	require.NoError(t, o.injectCronSecret(&spec))
	require.Equal(t, "declared", spec.Services[0].Env[CronSecretEnv].Reveal())
}

// A cron has no process. Building and starting it made a second copy of the
// web service that nothing called.
func TestBuildServices_StartsNothingForAPlatformCron(t *testing.T) {
	t.Parallel()
	o := cronOrchestrator(t, `
version: 1
name: img
services:
  - name: web
    kind: web
    port: 3000
    build:
      strategy: image
      image: example.invalid/web:1
  - name: tick
    kind: cron
    schedule: "* * * * *"
    health_path: /tick
`, nil)
	var said []string
	o.progress = func(line string) { said = append(said, line) }
	specs, built, cached, err := o.buildServices(context.Background(), &session{}, nil, nil)
	require.NoError(t, err)
	require.Len(t, specs, 1)
	require.Equal(t, "web", specs[0].Name)
	require.Equal(t, 0, built)
	require.Equal(t, 1, cached)
	require.Contains(t, strings.Join(said, "\n"), "af cron run tick")
}

// The rolling deploy check builds the previous commit's services too, and a
// cron of that commit is no more a process than this one's.
func TestBuildPreviousRelease_StartsNothingForAPlatformCron(t *testing.T) {
	t.Parallel()
	o := cronOrchestrator(t, `
version: 1
name: img
services:
  - name: web
    kind: web
    port: 3000
    build:
      strategy: image
      image: example.invalid/web:1
  - name: tick
    kind: cron
    schedule: "* * * * *"
    health_path: /tick
`, nil)
	specs, err := o.buildPreviousRelease(context.Background(), &session{}, t.TempDir(), o.opts.Manifest, nil)
	require.NoError(t, err)
	require.Len(t, specs, 1)
	require.Equal(t, "web", specs[0].Name)
}

// The fire waits as long as the manifest says the route may run, five minutes
// when it says nothing, and a flag overrides both (P4-10).
func TestFireWith_WaitsAsLongAsTheManifestSays(t *testing.T) {
	t.Parallel()
	body := strings.Replace(cronManifest, "    health_path: /api/cron/tick\n", "    health_path: /api/cron/tick\n    health_timeout: 120s\n", 1)
	o := cronOrchestrator(t, body, nil)
	tick, err := o.cronJob("tick")
	require.NoError(t, err)
	require.Equal(t, 120*time.Second, tick.Timeout)
	sync, err := o.cronJob("sync")
	require.NoError(t, err)
	require.Equal(t, 5*time.Minute, sync.Timeout, "no declaration: the default")

	rq := &fakeRequester{answer: local.Delivery{Status: 200}}
	_, err = o.fireWith(context.Background(), tick, rq)
	require.NoError(t, err)
	require.Equal(t, []time.Duration{120 * time.Second}, rq.timeouts, "the request was told how long to wait")
}

package env

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Platform crons: an HTTP path that the host calls on a schedule with a secret
// header. Vercel's are the case that matters, and the shape is general: a
// route, a schedule, a method and a bearer.
//
// Nothing here waits for the clock. A scheduler that fires on wall time makes
// a test wait for a minute boundary and makes two runs differ; the
// requirement is that the environment can fire one ON DEMAND, with the header
// the platform would send, and that a test can assert on what the route
// answered. The schedule is kept as the record of when the platform would.

// CronSecretEnv is the variable a platform cron's secret travels in. Vercel
// reads CRON_SECRET and sends it as `Authorization: Bearer <value>`, so the
// application checks for exactly that name.
const CronSecretEnv = "CRON_SECRET"

// cronKeyName is the file the per-installation cron key is kept in, inside the
// state directory.
const cronKeyName = "cron.key"

// cronInstallKey returns the random key this installation derives cron secrets
// with.
//
// A constant key made the secret an HMAC over the environment id alone, so
// anybody who knows or guesses an environment id can compute it and call the
// environment's cron routes. The key material is random, created once, kept in
// the project's state directory, and never leaves it: two roots give two keys,
// and nothing outside this machine can reproduce one.
//
// The file holds base64 of 32 bytes. A short or undecodable file is an error
// that names the path and never its content.
func cronInstallKey(root string) ([]byte, error) {
	path := filepath.Join(root, StateDir, cronKeyName)
	// A key from the repository is known to everybody who can read it.
	if err := state.CheckOwn(context.Background(), filepath.Dir(path)); err != nil {
		return nil, err
	}

	// A key already on disk wins: another process may have just created it.
	if key, err := readCronKeyFile(path); err == nil {
		return key, nil
	}

	if err := os.MkdirAll(filepath.Join(root, StateDir), 0o700); err != nil {
		return nil, fmt.Errorf("making the cron state directory at %s: %w", filepath.Join(root, StateDir), err)
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return nil, fmt.Errorf("generating the cron key at %s: %w", path, err)
	}
	encoded := base64.StdEncoding.EncodeToString(buf)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	switch {
	case err == nil:
		if _, writeErr := f.Write([]byte(encoded)); writeErr != nil {
			_ = f.Close()
			return nil, fmt.Errorf("writing the cron key at %s: %w", path, writeErr)
		}
		if err := f.Close(); err != nil {
			return nil, fmt.Errorf("closing the cron key at %s: %w", path, err)
		}
		return buf, nil
	case !errors.Is(err, os.ErrExist):
		return nil, fmt.Errorf("creating the cron key at %s: %w", path, err)
	}
	// Another process won the race: read the key it wrote instead.
	return readCronKeyFile(path)
}

// readCronKeyFile decodes the cron key file at path. The error names the path
// and never the content, because the content is the key itself.
func readCronKeyFile(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(data)))
	if err != nil {
		return nil, fmt.Errorf("the cron key at %s is not base64: %w", path, err)
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("the cron key at %s is %d bytes, want 32", path, len(key))
	}
	return key, nil
}

// CronSecretFor is the secret an environment's scheduled routes are called
// with.
//
// It is HMAC-SHA256 over the environment id, keyed with the random key this
// installation keeps in its state directory. A constant key made the secret
// computable from the environment id alone, so anyone who knows or guesses an
// environment id could call the environment's cron routes. The same root and
// environment id always give the same secret, so af up, af cron run, af explain
// and the MCP tool agree; a different environment id or a different root gives
// a different one.
func CronSecretFor(root, envID string) (string, error) {
	key, err := cronInstallKey(root)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte(envID))
	return "afcron_" + hex.EncodeToString(mac.Sum(nil))[:32], nil
}

// CronSources returns the source that answers CRON_SECRET for a manifest with
// a platform cron, and nothing for one without. It goes in front of the chain
// so a service that declares the name gets the environment's value and never
// the one the developer's shell holds.
//
// The recipe runs lazily: explain must not create a key file just to list
// sources, and a key error surfaces at lookup as an error instead of being
// swallowed.
func CronSources(m *schema.Manifest, root, envID string) []secrets.Source {
	if m == nil || len(cronTargets(m)) == 0 {
		return nil
	}
	return []secrets.Source{secrets.NewGeneratedSource(
		"the environment's cron secret", map[string]func() (string, error){
			CronSecretEnv: func() (string, error) { return CronSecretFor(root, envID) },
		})}
}

// cronTargets are the web services some platform cron calls.
func cronTargets(m *schema.Manifest) map[string]bool {
	out := map[string]bool{}
	for _, s := range m.Services {
		if !s.IsHTTPCron() {
			continue
		}
		if t, ok := m.CronTarget(s); ok {
			out[t.Name] = true
		}
	}
	return out
}

// injectCronSecret gives the environment's cron secret to every web service a
// platform cron calls, unless the service already holds a value for the name,
// and registers the secret so it is never printed in a log, an event or
// explain output.
func (o *Orchestrator) injectCronSecret(spec *provider.EnvSpec) error {
	if len(cronTargets(o.opts.Manifest)) == 0 {
		return nil
	}
	secret, err := o.cronSecret()
	if err != nil {
		return err
	}
	for target := range cronTargets(o.opts.Manifest) {
		for i := range spec.Services {
			if spec.Services[i].Name != target {
				continue
			}
			if spec.Services[i].Env == nil {
				spec.Services[i].Env = map[string]secrets.Value{}
			}
			if _, set := spec.Services[i].Env[CronSecretEnv]; !set {
				spec.Services[i].Env[CronSecretEnv] = secrets.New(secret)
			}
		}
	}
	o.opts.Redactor.Register(secret)
	return nil
}

// cronSecret is this environment's cron secret, derived from the installation
// key kept in its state directory.
func (o *Orchestrator) cronSecret() (string, error) {
	return CronSecretFor(o.opts.Root, o.envID)
}

// CronJob is one scheduled route, and whether it can be fired.
type CronJob struct {
	Name     string `json:"name"`
	Schedule string `json:"schedule"`
	Method   string `json:"method"`
	Path     string `json:"path"`
	// Service is the web service it calls.
	Service string `json:"service,omitempty"`
	// Reason is why it cannot be fired, empty when it can.
	Reason string `json:"reason,omitempty"`
	// Timeout is how long a fire waits for the answer, from the manifest.
	Timeout time.Duration `json:"-"`
}

// Fireable reports whether the route can be fired.
func (j CronJob) Fireable() bool { return j.Reason == "" }

// CronRun is the answer to one firing.
type CronRun struct {
	Job      CronJob `json:"job"`
	URL      string  `json:"url"`
	Status   int     `json:"status"`
	Body     string  `json:"body,omitempty"`
	Duration string  `json:"duration"`
	// RedirectsTo is where a 3xx leads. See local.Delivery.
	RedirectsTo string `json:"redirects_to,omitempty"`
}

// Crons lists the manifest's scheduled routes in declaration order.
func (o *Orchestrator) Crons() []CronJob {
	var out []CronJob
	for _, s := range o.opts.Manifest.Services {
		if s.Kind != schema.ServiceCron {
			continue
		}
		job := CronJob{Name: s.Name, Schedule: s.Schedule, Timeout: s.CronTimeout()}
		switch {
		case !s.IsHTTPCron():
			job.Reason = "it runs a command, and only a route that calls a path can be fired"
		default:
			job.Method, job.Path = s.CronMethod(), s.HealthPath
			t, ok := o.opts.Manifest.CronTarget(s)
			if !ok {
				job.Reason = "no single web service is named in its depends_on, and antifailure.yaml has more than one"
			}
			job.Service = t.Name
		}
		out = append(out, job)
	}
	return out
}

// FireCron calls one scheduled route now, the way the platform would. A timeout
// of zero means the one the manifest gives the cron.
//
// The request carries `Authorization: Bearer` and the environment's own cron
// secret, and the user agent Vercel sends, so a route that checks either one
// takes the same branch it takes in production. The answer comes back as it
// was: a 401 is a finding about the route, not a failure of this call, and the
// caller decides what to assert.
func (o *Orchestrator) FireCron(ctx context.Context, name string, timeout time.Duration) (CronRun, error) {
	job, err := o.cronJob(name)
	if err != nil {
		return CronRun{Job: job}, err
	}
	if timeout > 0 {
		job.Timeout = timeout
	}
	rt, err := o.sidecarRuntime(ctx)
	if err != nil {
		return CronRun{Job: job}, err
	}
	defer rt.close()
	requester, ok := rt.sidecarObserver.(cronRequester)
	if !ok {
		return CronRun{Job: job}, aferrors.Coded(aferrors.AFRUN054, "service", name,
			"detail", "this runtime cannot send a request into the environment")
	}
	return o.fireWith(ctx, job, requester)
}

// cronRequester is what sends the request. The local runtime's published
// address is the real one; a test supplies its own.
type cronRequester interface {
	Request(ctx context.Context, envID, service, method, path string, body []byte,
		headers map[string]string, timeout time.Duration) (local.Delivery, error)
}

// CanFireCron says why a scheduled route cannot be called at all, whatever is running.
func (o *Orchestrator) CanFireCron(name string) error {
	_, err := o.cronJob(name)
	return err
}

// cronJob finds a fireable job by name, or says which names exist.
func (o *Orchestrator) cronJob(name string) (CronJob, error) {
	jobs := o.Crons()
	declared := make([]string, 0, len(jobs))
	for _, j := range jobs {
		declared = append(declared, j.Name)
		if j.Name != name {
			continue
		}
		if !j.Fireable() {
			return j, aferrors.Coded(aferrors.AFRUN054, "service", name, "detail", j.Reason)
		}
		return j, nil
	}
	sort.Strings(declared)
	list := "none"
	if len(declared) > 0 {
		list = strings.Join(declared, ", ")
	}
	return CronJob{}, aferrors.Coded(aferrors.AFRUN053, "service", name, "declared", list)
}

// fireWith sends the platform's request for a job through a requester.
func (o *Orchestrator) fireWith(ctx context.Context, job CronJob, requester cronRequester) (CronRun, error) {
	secret, err := o.cronSecret()
	if err != nil {
		return CronRun{Job: job}, err
	}
	o.opts.Redactor.Register(secret)
	headers := map[string]string{
		"Authorization": "Bearer " + secret,
		"User-Agent":    "vercel-cron/1.0",
	}
	var body []byte
	if job.Method != http.MethodGet {
		body = []byte("{}")
		headers["Content-Type"] = "application/json"
	}
	d, err := requester.Request(ctx, o.envID, job.Service, job.Method, job.Path, body, headers, job.Timeout)
	if err != nil {
		return CronRun{Job: job}, aferrors.Wrap(err, aferrors.AFRUN054, "service", job.Name,
			"detail", err.Error())
	}
	return CronRun{Job: job, URL: d.URL, Status: d.Status,
		Body: o.opts.Redactor.String(d.Body), RedirectsTo: d.RedirectsTo,
		Duration: d.Duration.Round(time.Millisecond).String()}, nil
}

// JudgeCronRun says what is wrong with an answer, or "" when nothing is.
//
// One rule for every surface that fires a route, so a terminal and an agent
// cannot disagree about whether the same answer passed. Without an expected
// status any 2xx passes: a 401 from a route that rejects the secret is the
// finding this exists to produce.
func JudgeCronRun(run CronRun, expectStatus int, expectBody string) string {
	redirect := local.RedirectWords(run.RedirectsTo, run.Job.Path, "health_path",
		"Vercel does not follow a redirect from a cron")
	var problems []string
	switch {
	case expectStatus != 0 && run.Status != expectStatus:
		problems = append(problems, fmt.Sprintf("expected status %d, got %d%s", expectStatus, run.Status, redirect))
	case expectStatus == 0 && (run.Status < 200 || run.Status > 299):
		problems = append(problems, fmt.Sprintf("expected a 2xx, got %d%s", run.Status, redirect))
	}
	if expectBody != "" && !strings.Contains(run.Body, expectBody) {
		problems = append(problems, fmt.Sprintf("the response does not contain %q", expectBody))
	}
	return strings.Join(problems, "; ")
}

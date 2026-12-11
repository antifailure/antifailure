package env

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/secrets"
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

// CronSecretFor is the secret an environment's scheduled routes are called
// with.
//
// Derived from the environment identifier and nothing else, so af up, af cron
// run and af explain agree without storing anything, and so no value from
// production, the shell or a secret store can ever be the one: a route's check
// passes against this and against nothing that exists outside the environment.
// Unlike the webhook secrets, a value exported in the shell does NOT win,
// because CRON_SECRET is exactly the name production's value is exported
// under on a machine that deploys.
func CronSecretFor(envID string) string {
	mac := hmac.New(sha256.New, []byte("antifailure/cron-secret/v1"))
	mac.Write([]byte(envID))
	return "afcron_" + hex.EncodeToString(mac.Sum(nil))[:32]
}

// CronSources returns the source that answers CRON_SECRET for a manifest with
// a platform cron, and nothing for one without. It goes in front of the chain
// so a service that declares the name gets the environment's value and never
// the one the developer's shell holds.
func CronSources(m *schema.Manifest, envID string) []secrets.Source {
	if m == nil || len(cronTargets(m)) == 0 {
		return nil
	}
	return []secrets.Source{secrets.NewProvidedSource(
		"the environment's cron secret", map[string]string{CronSecretEnv: CronSecretFor(envID)})}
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
// platform cron calls, unless the service already holds a value for the name.
func (o *Orchestrator) injectCronSecret(spec *provider.EnvSpec) {
	for target := range cronTargets(o.opts.Manifest) {
		for i := range spec.Services {
			if spec.Services[i].Name != target {
				continue
			}
			if spec.Services[i].Env == nil {
				spec.Services[i].Env = map[string]secrets.Value{}
			}
			if _, set := spec.Services[i].Env[CronSecretEnv]; !set {
				spec.Services[i].Env[CronSecretEnv] = secrets.New(CronSecretFor(o.envID))
			}
		}
	}
	if len(cronTargets(o.opts.Manifest)) > 0 {
		o.opts.Redactor.Register(CronSecretFor(o.envID))
	}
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
}

// Crons lists the manifest's scheduled routes in declaration order.
func (o *Orchestrator) Crons() []CronJob {
	var out []CronJob
	for _, s := range o.opts.Manifest.Services {
		if s.Kind != schema.ServiceCron {
			continue
		}
		job := CronJob{Name: s.Name, Schedule: s.Schedule}
		switch {
		case !s.IsHTTPCron():
			job.Reason = "it runs a command, and only a route that calls a path can be fired"
		default:
			job.Method, job.Path = s.CronMethod(), s.HealthPath
			t, ok := o.opts.Manifest.CronTarget(s)
			if !ok {
				job.Reason = "no single web service is named in its depends_on, and the manifest has more than one"
			}
			job.Service = t.Name
		}
		out = append(out, job)
	}
	return out
}

// FireCron calls one scheduled route now, the way the platform would.
//
// The request carries `Authorization: Bearer` and the environment's own cron
// secret, and the user agent Vercel sends, so a route that checks either one
// takes the same branch it takes in production. The answer comes back as it
// was: a 401 is a finding about the route, not a failure of this call, and the
// caller decides what to assert.
func (o *Orchestrator) FireCron(ctx context.Context, name string) (CronRun, error) {
	job, err := o.cronJob(name)
	if err != nil {
		return CronRun{Job: job}, err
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
		headers map[string]string) (local.Delivery, error)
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
	secret := CronSecretFor(o.envID)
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
	d, err := requester.Request(ctx, o.envID, job.Service, job.Method, job.Path, body, headers)
	if err != nil {
		return CronRun{Job: job}, aferrors.Wrap(err, aferrors.AFRUN054, "service", job.Name,
			"detail", err.Error())
	}
	return CronRun{Job: job, URL: d.URL, Status: d.Status, Body: d.Body,
		Duration: d.Duration.Round(time.Millisecond).String()}, nil
}

// JudgeCronRun says what is wrong with an answer, or "" when nothing is.
//
// One rule for every surface that fires a route, so a terminal and an agent
// cannot disagree about whether the same answer passed. Without an expected
// status any 2xx passes: a 401 from a route that rejects the secret is the
// finding this exists to produce.
func JudgeCronRun(run CronRun, expectStatus int, expectBody string) string {
	var problems []string
	switch {
	case expectStatus != 0 && run.Status != expectStatus:
		problems = append(problems, fmt.Sprintf("expected status %d, got %d", expectStatus, run.Status))
	case expectStatus == 0 && (run.Status < 200 || run.Status > 299):
		problems = append(problems, fmt.Sprintf("expected a 2xx, got %d", run.Status))
	}
	if expectBody != "" && !strings.Contains(run.Body, expectBody) {
		problems = append(problems, fmt.Sprintf("the response does not contain %q", expectBody))
	}
	return strings.Join(problems, "; ")
}

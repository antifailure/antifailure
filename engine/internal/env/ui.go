package env

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/egress"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/fault"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// uiDoc is what the runner reads. The field names are the runner's.
type uiDoc struct {
	Seed    string   `json:"seed"`
	Changed []string `json:"changed,omitempty"`
	Routes  []string `json:"routes,omitempty"`
	MaxMs   int64    `json:"maxMs"`
	// Outage is where the runner asks for the database to be stopped. Nil when
	// this runtime has no container to stop, and the runner reports the gap.
	Outage *outageDoc `json:"outage,omitempty"`
}

type outageDoc struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

// inspects reports whether this run looks at the interface, and the routes the
// code declares. There is nothing to turn on: an application with a page in it,
// or a workflow that opens one, is inspected. A run narrowed to named workflows
// is not, because somebody asked for those and nothing else.
func (o *Orchestrator) inspects(opts TestOptions) (bool, []coverage.Route) {
	ui := o.opts.Manifest.UI
	if len(opts.Only) > 0 || (ui != nil && ui.Enabled != nil && !*ui.Enabled) {
		return false, nil
	}
	docs := o.workflowDocs(nil)
	routes := coverage.Enumerate(o.opts.Root, o.opts.Manifest, coverage.DefaultDetectors()...).Routes
	if len(docs) > 0 {
		return surfaceFor(docs, o.terminalDocs(nil)) == "" || surfaceFor(docs, o.terminalDocs(nil)) == "web", routes
	}
	for _, r := range routes {
		if r.Kind == coverage.KindPage {
			return true, routes
		}
	}
	return false, routes
}

// inspectUI maps and inspects the interface, from the change outward.
func (o *Orchestrator) inspectUI(
	ctx context.Context, runner string, base jobDocument, routes []coverage.Route,
) (*uiinspect.Report, error) {
	duration := manifest.DefaultUIDuration
	if ui := o.opts.Manifest.UI; ui != nil && ui.Duration != "" {
		duration = ui.Duration
	}
	limit, err := manifest.ParseDuration(duration)
	if err != nil {
		return nil, err
	}
	doc := uiDoc{Seed: "ui", MaxMs: limit.Milliseconds()}
	for _, r := range routes {
		if r.Kind == coverage.KindPage {
			doc.Routes = append(doc.Routes, r.Pattern)
		}
	}
	// A diff that cannot be read is not a reason to inspect nothing. The report
	// says that it was not read.
	extent := o.extentOfChange(ctx)
	var note string
	doc.Changed, note = uiinspect.ChangedRoutes(o.opts.Root, extent.files, routes)

	if gate, close := o.openOutageGate(ctx); gate != nil {
		// Whatever happens to the runner, the database is started again here.
		defer close()
		doc.Outage = gate
	}
	base.Workflows, base.Terminal, base.Diversity, base.Live = nil, nil, nil, ""
	base.UI = &doc
	began := time.Now()
	out, err := o.invokeRunner(ctx, runner, base)
	if err != nil {
		return nil, err
	}
	var result struct {
		UI json.RawMessage `json:"ui"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFAGT003, "detail", "the runner's output could not be read: "+err.Error())
	}
	rep, err := uiinspect.Decode(result.UI)
	if err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFAGT003, "detail", "the runner's inspection could not be read: "+err.Error())
	}
	if rep == nil {
		return nil, aferrors.Coded(aferrors.AFAGT003,
			"detail", "the runner returned no inspection of the interface, so it is older than this engine. Run af runner install")
	}
	rep.Changed, rep.NoChange, rep.Unread, rep.Loose = doc.Changed, extent.same, extent.unread, extent.loose
	// Not having the log is not worth losing the inspection over. Without it a
	// server error is reported as one, which is the strict reading.
	if decisions, dErr := o.Decisions(ctx, -1); dErr == nil {
		rep.Refused = refusals(decisions, began)
		rep.Unruled = unruled(decisions, began)
	}
	if note != "" {
		rep.Missing = append([]string{note}, rep.Missing...)
	}
	return rep, nil
}

// refusals are the calls that were kept in while the inspection ran.
func refusals(decisions []local.Decision, since time.Time) []uiinspect.Refusal {
	var out []uiinspect.Refusal
	for _, d := range decisions {
		// A host kept from the page did not make the server fail.
		if !d.Browser && !d.Allowed && d.Mode == string(schema.ModeBlock) && !d.At.Before(since) {
			out = append(out, uiinspect.Refusal{Host: d.Host, At: d.At})
		}
	}
	return out
}

// unruled are the hosts the pages asked for and no rule mentions.
func unruled(decisions []local.Decision, since time.Time) []string {
	var out []string
	for _, d := range decisions {
		if d.Browser && !d.Allowed && d.Mode == string(schema.ModeBlock) && d.Rule == "" && d.Via != "internal" && !egress.OnThisMachine(d.Host) && !d.At.Before(since) && !slices.Contains(out, d.Host) {
			out = append(out, d.Host)
		}
	}
	return out
}

// InspectInterface maps the interface from the change outward and gives each
// finding its level. It answers nil when there is nothing to inspect.
//
// It is the last thing done to an environment. It submits every form, fails
// requests and stops the database, so anything measured after it would be a
// measurement of what it did.
func (o *Orchestrator) InspectInterface(ctx context.Context, opts TestOptions) (*uiinspect.Report, []report.Finding, error) {
	inspect, routes := o.inspects(opts)
	if !inspect {
		return nil, nil, nil
	}
	o.progress("mapping every flow from the change outward")
	rep, err := o.runInspection(ctx, opts, routes)
	// Once, here, so that a terminal, a pull request and an agent asking over
	// MCP are all handed the same clean words.
	rep.Redact(o.opts.Redactor.String)
	return rep, uiinspect.Findings(rep, o.opts.Manifest.UI, report.Configure(o.opts.Manifest.Policy)), err
}

func (o *Orchestrator) runInspection(ctx context.Context, opts TestOptions, routes []coverage.Route) (*uiinspect.Report, error) {
	status, err := o.Status(ctx)
	if err != nil {
		return nil, err
	}
	if status.URL == "" {
		return nil, aferrors.Coded(aferrors.AFAGT001,
			"detail", "nothing is running for this branch; bring it up with 'af up' first")
	}
	provisioned, err := o.ProvisionPersonas(ctx)
	if err != nil {
		return nil, err
	}
	artifacts := filepath.Join(o.opts.Root, StateDir, "artifacts", o.envID)
	if err := os.MkdirAll(artifacts, 0o755); err != nil {
		return nil, err
	}
	return o.inspectUI(ctx, opts.RunnerPath, documentFor(runnerJob{
		BaseURL: status.URL, Artifacts: artifacts, Personas: o.personaDocs(provisioned),
		WorkDir: o.opts.Root, Headless: !opts.Headed,
	}, selfPath()), routes)
}

// openOutageGate listens for the runner to ask for the database to be stopped
// and started. The address is loopback and the token is new each time, so
// nothing else on this machine can ask.
func (o *Orchestrator) openOutageGate(ctx context.Context) (*outageDoc, func()) {
	if runtimeProvider(o.opts.Manifest) != schema.RuntimeLocal {
		return nil, nil
	}
	cli, err := dockerutil.Client()
	if err != nil {
		return nil, nil
	}
	inj, err := fault.New(cli, o.envID)
	if err == nil {
		// A database that is not a container of this environment's is one this
		// must never offer to stop.
		_, err = inj.Resolve(ctx, fault.Target{Role: fault.RoleDatabase})
	}
	if err != nil {
		_ = cli.Close()
		return nil, nil
	}
	gate, stop, err := serveOutage(func(ctx context.Context) (func(context.Context) error, error) {
		in, err := inj.Inject(ctx, fault.Fault{
			Name: "interface-outage", Kind: fault.KindContainerStop, Target: fault.Target{Role: fault.RoleDatabase},
		})
		if err != nil {
			return nil, err
		}
		return in.Undo, nil
	})
	if err != nil {
		_ = cli.Close()
		return nil, nil
	}
	return gate, func() {
		if err := stop(); err != nil {
			o.progress("the database could not be started again after the outage: " + err.Error())
		}
		_ = cli.Close()
	}
}

// serveOutage answers break and mend, and hands back a stop that mends
// whatever is still broken. It takes the breaking as a function so that its
// promise, that nothing is left broken, is proved without a daemon.
func serveOutage(breakIt func(context.Context) (func(context.Context) error, error)) (*outageDoc, func() error, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, nil, err
	}
	token := hex.EncodeToString(raw)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	var mu sync.Mutex
	var undo func(context.Context) error
	closed := false
	mend := func() error {
		if undo == nil {
			return nil
		}
		// Not the caller's context: a run that was cancelled still has to give
		// the database back.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		if err := undo(ctx); err != nil {
			return err
		}
		undo = nil
		return nil
	}
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "refused", http.StatusUnauthorized)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		var err error
		switch {
		case closed:
			err = errors.New("the inspection is over")
		case r.URL.Path == "/break" && undo == nil:
			// Not the request's context either. A runner that hangs up half way
			// through must not leave a database stopped with no undo to hold.
			undo, err = breakIt(context.WithoutCancel(r.Context()))
		case r.URL.Path == "/mend":
			err = mend()
		case r.URL.Path != "/break":
			http.NotFound(w, r)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
		}
	})}
	go func() { _ = srv.Serve(ln) }()
	return &outageDoc{URL: "http://" + ln.Addr().String(), Token: token}, func() error {
		_ = srv.Close()
		// The lock waits for a break still in progress, whose undo is needed.
		mu.Lock()
		defer mu.Unlock()
		closed = true
		return mend()
	}, nil
}

// selfPath is this binary, which the runner calls back for the inbox. Empty
// when it cannot be found, and then a sign in by message is blocked.
func selfPath() string {
	self, err := os.Executable()
	if err != nil {
		return ""
	}
	return self
}

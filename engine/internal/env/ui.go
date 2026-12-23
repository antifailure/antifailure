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

// inspection is one surface this run looks at by itself. A surface is added by
// answering for it in inspections, and by asking for it in inspect.
type inspection struct {
	surface string
	// routes are the pages the code declares, for the surface that has pages.
	routes []coverage.Route
}

// inspects reports whether this run looks at anything by itself. There is
// nothing to turn on. A run narrowed to named workflows does not, because
// somebody asked for those and nothing else.
func (o *Orchestrator) inspects(opts TestOptions) bool {
	return len(o.inspections(opts)) > 0
}

// inspections are the surfaces to look at, in the order they are reported.
func (o *Orchestrator) inspections(opts TestOptions) []inspection {
	ui := o.opts.Manifest.UI
	if len(opts.Only) > 0 || (ui != nil && ui.Enabled != nil && !*ui.Enabled) {
		return nil
	}
	var out []inspection
	if web, routes := o.inspectsPages(); web {
		out = append(out, inspection{surface: uiinspect.SurfaceWeb, routes: routes})
	}
	if o.triesPrograms() && len(o.terminalDocs(nil)) > 0 {
		out = append(out, inspection{surface: uiinspect.SurfaceTerminal})
	}
	return out
}

// EnvTryPrograms turns on that the command line programs of the manifest are used
// in ways nobody wrote down. It is off unless it is 1, because it starts a
// project's own programs with arguments the project did not write.
const EnvTryPrograms = "AF_TRY_PROGRAMS"

func (o *Orchestrator) triesPrograms() bool {
	getenv := o.opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	return getenv(EnvTryPrograms) == "1"
}

// inspectsPages reports whether there are pages, and the routes the code
// declares: an application with a page in it, or a workflow that opens one.
func (o *Orchestrator) inspectsPages() (bool, []coverage.Route) {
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

// inspectUI maps and inspects the pages, from the change outward.
func (o *Orchestrator) inspectUI(
	ctx context.Context, runner string, base jobDocument, routes []coverage.Route,
) (*uiinspect.Report, error) {
	doc := uiDoc{}
	for _, r := range routes {
		if r.Kind == coverage.KindPage {
			doc.Routes = append(doc.Routes, r.Pattern)
		}
	}
	var files []string
	// A diff that cannot be read is not a reason to inspect nothing. The note
	// says the inspection began at the start page.
	if changed, cErr := o.CodeFiles(ctx, ChangeOptions{}); cErr == nil {
		for _, f := range changed {
			files = append(files, f.Path)
		}
	}
	var note string
	doc.Changed, note = uiinspect.ChangedRoutes(o.opts.Root, files, routes)

	if gate, close := o.openOutageGate(ctx); gate != nil {
		// Whatever happens to the runner, the database is started again here.
		defer close()
		doc.Outage = gate
	}
	began := time.Now()
	rep, err := o.askRunner(ctx, runner, base, doc)
	if err != nil {
		return nil, err
	}
	rep.Changed = doc.Changed
	// Not having the log is not worth losing the inspection over. Without it a
	// server error is reported as one, which is the strict reading.
	if decisions, dErr := o.Decisions(ctx, -1); dErr == nil {
		rep.Refused = refusals(decisions, began)
	}
	if note != "" {
		rep.Missing = append([]string{note}, rep.Missing...)
	}
	return rep, nil
}

// inspectTerminal uses the programs the manifest names in the ways different
// people do. The runner is told the surface, so the same list of programs is
// inspected and not driven as workflows a second time.
func (o *Orchestrator) inspectTerminal(ctx context.Context, runner string, base jobDocument) (*uiinspect.Report, error) {
	base.Surface, base.Terminal = uiinspect.SurfaceTerminal, o.terminalDocs(nil)
	// What a program prints is repeated in findings, and cut there. The runner
	// takes these out before it cuts.
	base.Secrets = o.opts.Redactor.Registered()
	return o.askRunner(ctx, runner, base, uiDoc{})
}

// askRunner sends one inspection to the runner and reads the answer. It is the
// same for every surface: which one it is stands in the document.
func (o *Orchestrator) askRunner(ctx context.Context, runner string, base jobDocument, doc uiDoc) (*uiinspect.Report, error) {
	duration := manifest.DefaultUIDuration
	if ui := o.opts.Manifest.UI; ui != nil && ui.Duration != "" {
		duration = ui.Duration
	}
	limit, err := manifest.ParseDuration(duration)
	if err != nil {
		return nil, err
	}
	doc.Seed, doc.MaxMs = "ui", limit.Milliseconds()
	base.Workflows, base.Diversity, base.Live = nil, nil, ""
	base.UI = &doc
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
	return rep, nil
}

// refusals are the calls that were kept in while the inspection ran.
func refusals(decisions []local.Decision, since time.Time) []uiinspect.Refusal {
	var out []uiinspect.Refusal
	for _, d := range decisions {
		if !d.Allowed && d.Mode == string(schema.ModeBlock) && !d.At.Before(since) {
			out = append(out, uiinspect.Refusal{Host: d.Host, At: d.At})
		}
	}
	return out
}

// InspectInterface looks at every surface this project has and gives each
// finding its level. It answers nil when there is nothing to inspect.
//
// It is the last thing done to an environment. It submits every form, fails
// requests and stops the database, so anything measured after it would be a
// measurement of what it did.
func (o *Orchestrator) InspectInterface(ctx context.Context, opts TestOptions) (*uiinspect.Report, []report.Finding, error) {
	surfaces := o.inspections(opts)
	if len(surfaces) == 0 {
		return nil, nil, nil
	}
	reps := make([]*uiinspect.Report, len(surfaces))
	errs := make([]error, len(surfaces))
	base, err := o.inspectionJob(ctx, opts)
	// From the last to the first, because the pages come first in the report and
	// theirs is the one that stops the database.
	for i := len(surfaces) - 1; i >= 0; i-- {
		if errs[i] = err; err == nil {
			reps[i], errs[i] = o.inspect(ctx, opts.RunnerPath, base, surfaces[i])
		}
	}
	var findings []report.Finding
	policy := report.Configure(o.opts.Manifest.Policy)
	for _, rep := range reps {
		// Once, here, so that a terminal, a pull request and an agent asking over
		// MCP are all handed the same clean words.
		rep.Redact(o.opts.Redactor.String)
		// One that did not come back is a finding of its own, whatever the
		// others found.
		findings = append(findings, uiinspect.Findings(rep, o.opts.Manifest.UI, policy)...)
		if err != nil {
			// Nothing could be asked of any of them, which is one thing to say.
			break
		}
	}
	return uiinspect.Join(reps), findings, errors.Join(distinct(errs)...)
}

// distinct is each error once: what stopped every surface is said one time.
func distinct(errs []error) []error {
	var out []error
	for _, e := range errs {
		if e != nil && !slices.Contains(out, e) {
			out = append(out, e)
		}
	}
	return out
}

func (o *Orchestrator) inspect(ctx context.Context, runner string, base jobDocument, on inspection) (*uiinspect.Report, error) {
	switch on.surface {
	case uiinspect.SurfaceTerminal:
		o.progress("using each command line program the way different people do")
		return o.inspectTerminal(ctx, runner, base)
	default:
		o.progress("mapping every flow from the change outward")
		return o.inspectUI(ctx, runner, base, on.routes)
	}
}

// inspectionJob is the part of the job every surface shares.
func (o *Orchestrator) inspectionJob(ctx context.Context, opts TestOptions) (jobDocument, error) {
	status, err := o.Status(ctx)
	if err != nil {
		return jobDocument{}, err
	}
	if status.URL == "" {
		return jobDocument{}, aferrors.Coded(aferrors.AFAGT001,
			"detail", "nothing is running for this branch; bring it up with 'af up' first")
	}
	provisioned, err := o.ProvisionPersonas(ctx)
	if err != nil {
		return jobDocument{}, err
	}
	artifacts := filepath.Join(o.opts.Root, StateDir, "artifacts", o.envID)
	if err := os.MkdirAll(artifacts, 0o755); err != nil {
		return jobDocument{}, err
	}
	return documentFor(runnerJob{
		BaseURL: status.URL, Artifacts: artifacts, Personas: o.personaDocs(provisioned),
		WorkDir: o.opts.Root, Headless: !opts.Headed,
	}, selfPath()), nil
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

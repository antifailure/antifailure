package env

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/db/pgcopy"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/egress"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/fault"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// uiDoc is what the runner reads. The field names are the runner's.
type uiDoc struct {
	Seed    string   `json:"seed"`
	Changed []string `json:"changed,omitempty"`
	Routes  []string `json:"routes,omitempty"`
	MaxMs   int64    `json:"maxMs"`
	MoreMs  int64    `json:"moreMs,omitempty"`
	// WorkflowStarts are the addresses the project's workflows start from. The
	// runner asks them when "/" is missing, to tell an application that only
	// answers with data from one whose home page is broken.
	WorkflowStarts []string `json:"workflowStarts,omitempty"`
	// Home is whether the change took away the file that was the page at "/".
	Home bool `json:"home,omitempty"`
	// Outage is where the runner asks for the database to be stopped. Nil when
	// this runtime has no container to stop, and the runner reports the gap.
	Outage *outageDoc `json:"outage,omitempty"`
	// Asks are findings to look for again. Then nothing else is inspected.
	Asks []uiinspect.Question `json:"asks,omitempty"`
	// Again is where the runner asks for this change to be looked at again, and
	// Twice makes a run that second look.
	Again *outageDoc `json:"again,omitempty"`
	Twice bool       `json:"twice,omitempty"`
	// WrongAnswers has wrong answers typed into the forms and the taken ones returned.
	WrongAnswers bool `json:"wrongAnswers,omitempty"`
	// Refusals are such answers, for the version before the change. Then nothing else
	// is looked at.
	Refusals []uiinspect.Question `json:"refusals,omitempty"`
}

// outageDoc is a place on this machine where the runner asks for something.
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

// inspectionSeed decides who the simulated people are and what they do.
const inspectionSeed = "ui"

// inspectionTime gives each open service a share of half the time left.
// Keep the same divisor as they finish, or the later ones spend the other half.
func inspectionTime(ui *schema.UI, now, deadline time.Time, services int) (maxMs, moreMs int64, err error) {
	if ui != nil && ui.Duration != "" {
		limit, err := manifest.ParseDuration(ui.Duration)
		return limit.Milliseconds(), 0, err
	}
	target, err := manifest.ParseDuration(manifest.DefaultUIDuration)
	if err != nil {
		return 0, 0, err
	}
	limit, err := manifest.ParseDuration(manifest.DefaultUILimit)
	if err != nil {
		return 0, 0, err
	}
	if !deadline.IsZero() {
		share := max(0, deadline.Sub(now)) / 2 / time.Duration(services)
		limit = min(limit, share)
	}
	target = min(target, limit)
	return target.Milliseconds(), (limit - target).Milliseconds(), nil
}

// inspectUI maps and inspects the interface of one web service, from the change
// outward. The first one has no name here.
func (o *Orchestrator) inspectUI(
	ctx context.Context, runner string, base jobDocument, service string, routes []coverage.Route, services int,
) (*uiinspect.Report, error) {
	doc := uiDoc{Seed: inspectionSeed}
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

	// A check can be dropped in the service that answers, so the routes are those of all.
	doc.WrongAnswers = extent.unread == "" && !extent.same && uiinspect.TouchesServer(o.opts.Root, o.opts.Manifest, extent.files,
		coverage.Enumerate(o.opts.Root, o.opts.Manifest, coverage.DefaultDetectors()...).Routes)
	if service == "" {
		// The workflows run at the first web service and say nothing of another.
		doc.WorkflowStarts = webStarts(o.workflowDocs(nil))
	}
	var gap string
	// reach is what the change is known to touch. Empty means that nobody knows,
	// and then no defect is excused as older than the change.
	reach := doc.Changed
	if doc.Home, gap = o.lostHome(ctx, extent, service, routes); doc.Home {
		// The page is gone, so no import leads to it any more. It is a place to
		// look at. It joins what the change reaches only where that is known,
		// or knowing of this one page would excuse every other.
		doc.Changed = append(slices.Clone(reach), "/")
		if len(reach) > 0 {
			reach = doc.Changed
		}
	}

	if gate, close := o.openOutageGate(ctx); gate != nil {
		// Whatever happens to the runner, the database is started again here.
		defer close()
		doc.Outage = gate
	}
	base.Workflows, base.Terminal, base.Diversity, base.Live = nil, nil, nil, ""
	base.UI = &doc
	began := time.Now()
	deadline, _ := ctx.Deadline()
	maxMs, moreMs, err := inspectionTime(o.opts.Manifest.UI, began, deadline, services)
	if err != nil {
		return nil, err
	}
	doc.MaxMs, doc.MoreMs = maxMs, moreMs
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
	rep.Changed, rep.NoChange, rep.Unread, rep.Loose = reach, extent.same, extent.unread, extent.loose
	// A page that a framework writes in a file is known, and its loss is a defect
	// already. Of any other, only the change can say whether it took one away.
	why := extent.takesHome[service]
	switch {
	case gap != "":
		why = changeUnread
	case listsPages(routes):
		why = ""
	case extent.unread != "":
		why = changeUnread
	}
	rep.HomeUnknown(why)
	// Not having the log is not worth losing the inspection over. What it would
	// have explained is then reported as not checked.
	if decisions, dErr := o.Decisions(ctx, -1); dErr == nil {
		rep.Refused = refusals(decisions, began)
		rep.Unruled = unruled(decisions, began)
	} else {
		rep.RefusedUnread = true
	}
	for _, n := range []string{gap, note} {
		if n != "" {
			rep.Missing = append([]string{n}, rep.Missing...)
		}
	}
	return rep, nil
}

// webStarts are the addresses the browser workflows start from, each once.
func webStarts(docs []workflowDoc) []string {
	var out []string
	for _, d := range docs {
		if (d.surface == "" || d.surface == string(schema.SurfaceWeb)) && !slices.Contains(out, d.StartPath) {
			out = append(out, d.StartPath)
		}
	}
	return out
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
	inspect, _ := o.inspects(opts)
	if !inspect {
		return nil, nil, nil
	}
	was := &targetBranch{of: o, opts: opts}
	defer was.close(ctx)
	return o.inspectApps(ctx, func(ctx context.Context, service string, routes []coverage.Route, services int) (*uiinspect.Report, error) {
		return o.runInspection(ctx, opts, service, routes, services)
	}, was.ask, was.askRefused)
}

// runInspection inspects one web service, or the one a run opens when it has no name.
func (o *Orchestrator) runInspection(
	ctx context.Context, opts TestOptions, service string, routes []coverage.Route, services int,
) (*uiinspect.Report, error) {
	doc, err := o.inspectionJob(ctx, opts, service, routes)
	if err != nil {
		return nil, err
	}
	rep, err := o.inspectUI(ctx, opts.RunnerPath, doc, service, routes, services)
	if rep != nil {
		rep.VisitorOnly = o.people.VisitorOnly()
	}
	return rep, err
}

// inspectionJob is what the runner is told of one web service and who signs in.
func (o *Orchestrator) inspectionJob(
	ctx context.Context, opts TestOptions, service string, routes []coverage.Route,
) (doc jobDocument, err error) {
	status, err := o.Status(ctx)
	if err != nil {
		return doc, err
	}
	address, signIn, err := whereToInspect(status, service, routes)
	if err != nil {
		return doc, err
	}
	provisioned, err := o.ProvisionPersonas(ctx)
	if err != nil {
		return doc, err
	}
	artifacts := filepath.Join(o.opts.Root, StateDir, "artifacts", o.envID)
	if err := os.MkdirAll(artifacts, 0o755); err != nil {
		return doc, err
	}
	people := signIn(o.personaDocs(provisioned))
	if provisioned.VisitorOnly() {
		people = nil
	}
	return documentFor(runnerJob{
		BaseURL: address, Artifacts: artifacts, Personas: people,
		WorkDir: o.opts.Root, Headless: !opts.Headed,
	}, selfPath()), nil
}

// openOutageGate listens for the runner to ask for the database to be stopped
// and started. The address is loopback and the token is new each time, so
// nothing else on this machine can ask.
func (o *Orchestrator) openOutageGate(ctx context.Context) (*outageDoc, func()) {
	if !o.opts.Manifest.HasPostgres() || runtimeProvider(o.opts.Manifest) != schema.RuntimeLocal {
		return nil, nil
	}
	cli, err := dockerutil.Client()
	if err != nil {
		return nil, nil
	}
	inj, err := o.injector(cli)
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
		return startedAgain(in.Undo, o.databaseAnswers), nil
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

// startedAgain is an undo that is over when the database answers. Docker says that
// a container runs as soon as its process does, and Postgres reads its log first.
// How long a page needs to come back is counted from here, and on a busy machine
// the application would be blamed for the time its database took.
func startedAgain(undo, answers func(context.Context) error) func(context.Context) error {
	return func(ctx context.Context) error {
		if err := undo(ctx); err != nil {
			return err
		}
		if err := answers(ctx); err != nil {
			return fmt.Errorf("it was started and does not answer: %w", err)
		}
		return nil
	}
}

// databaseAnswers waits for the environment's database to answer a query. Its
// address is asked for each time, since a restart may have moved it.
func (o *Orchestrator) databaseAnswers(ctx context.Context) error {
	s, err := o.openReading(ctx)
	if err != nil {
		return err
	}
	defer s.close()
	url, err := s.dbProv.ConnString(ctx, o.environmentBranch(ctx, s), provider.ConnDirect)
	if err != nil {
		return err
	}
	o.opts.Redactor.Register(url.Reveal())
	// The runner waits ninety seconds for the whole answer.
	return pgcopy.WaitReady(ctx, url, time.Minute, o.opts.Clock.Now, o.opts.Clock.Sleep)
}

// serveOutage answers break and mend, and hands back a stop that mends
// whatever is still broken. It takes the breaking as a function so that its
// promise, that nothing is left broken, is proved without a daemon.
func serveOutage(breakIt func(context.Context) (func(context.Context) error, error)) (*outageDoc, func() error, error) {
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
	at, end, err := listenToRunner(func(w http.ResponseWriter, r *http.Request) {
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
	})
	if err != nil {
		return nil, nil, err
	}
	return at, func() error {
		end()
		// The lock waits for a break still in progress, whose undo is needed.
		mu.Lock()
		defer mu.Unlock()
		closed = true
		return mend()
	}, nil
}

// listenToRunner answers the runner on a loopback address with a token that is new
// each time, so nothing else on this machine can ask.
func listenToRunner(answer http.HandlerFunc) (*outageDoc, func(), error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return nil, nil, err
	}
	token := hex.EncodeToString(raw)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	srv := &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+token)) != 1 {
			http.Error(w, "refused", http.StatusUnauthorized)
			return
		}
		answer(w, r)
	})}
	go func() { _ = srv.Serve(ln) }()
	return &outageDoc{URL: "http://" + ln.Addr().String(), Token: token}, func() { _ = srv.Close() }, nil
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

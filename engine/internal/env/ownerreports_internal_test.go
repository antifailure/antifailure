package env

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// listeners is everybody outside this machine that a run reports to.
type listeners struct {
	bus     *events.MemorySink
	metered []string
	audited []extension.AuditEntry
	said    []string
}

func (l *listeners) Name() string { return "listeners" }
func (l *listeners) Observe(_ context.Context, e extension.LifecycleEvent) error {
	l.metered = append(l.metered, e.Kind)
	return nil
}
func (l *listeners) Write(_ context.Context, e extension.AuditEntry) error {
	l.audited = append(l.audited, e)
	return nil
}

// told is what reached the listeners since the last call: the lifecycle events
// with the egress decisions, the meter, and the audit actions with the outcome.
func (l *listeners) told() (bus, metered, audited []string) {
	for _, e := range l.bus.Events() {
		switch e.Type {
		case events.EnvCreating, events.EnvReady, events.EnvFailed,
			events.EnvDestroying, events.EnvDestroyed, events.EgressDecision:
			bus = append(bus, string(e.Type))
		}
	}
	for _, e := range l.audited {
		outcome, _ := e.Detail["outcome"].(string)
		audited = append(audited, e.Action+": "+outcome)
	}
	metered = l.metered
	l.metered, l.audited = nil, nil
	return bus, metered, audited
}

// reportingCheckout is checkoutAt with listeners.
func reportingCheckout(t *testing.T, m *schema.Manifest) (*Orchestrator, *listeners) {
	t.Helper()
	l := &listeners{bus: events.NewMemorySink(256)}
	registry := extension.NewRegistry()
	registry.AddLifecycle(l)
	registry.AddAuditSink(l)
	o, err := New(Options{Root: t.TempDir(), Branch: "main", Manifest: m,
		Clock: clock.New(), Redactor: redact.New(), Getenv: func(string) string { return "" },
		Progress: func(line string) { l.said = append(l.said, line) }, Extensions: registry})
	require.NoError(t, err)
	// A sink is closed with its session, so each command gets its own.
	o.sinks = []events.Sink{l.bus}
	return o, l
}

// nextCommand gives the next command a sink of its own.
func (l *listeners) nextCommand(o *Orchestrator) {
	l.bus = events.NewMemorySink(256)
	o.sinks = []events.Sink{l.bus}
}

// needsAToken declares a variable that nothing supplies.
func needsAToken() *schema.Manifest {
	return &schema.Manifest{Name: "shop", Services: []schema.Service{{Name: "web", Env: []schema.EnvVar{{Name: "TOKEN"}}}}}
}

// withEgress is an environment whose sidecar let one request through.
func withEgress(o *Orchestrator) []fakes.Held {
	labels := o.Owner().Mark(dockerutil.Managed(dockerutil.KindSidecar, o.envID, clock.New().Now()))
	return append(environmentOf(o, true), fakes.Held{Kind: "containers", Name: "af-proxy-" + o.envID, Labels: labels,
		Log: `{"event":"decision","host":"api.example.com","mode":"allow","allowed":true,"method":"GET"}` + "\n"})
}

func TestARemovalNobodyCouldConfirmIsReportedOnceItIsOne(t *testing.T) {
	isolatedOwners(t)
	ctx := context.Background()
	o, l := reportingCheckout(t, &schema.Manifest{Name: "shop"})
	d := fakes.NewDaemon(t, withEgress(o)...)
	t.Setenv("DOCKER_HOST", "tcp"+d.URL[len("http"):])

	d.CutAfter(0)
	_, err := o.Down(ctx)
	require.NoError(t, err)
	entry := l.audited[0]
	bus, metered, audited := l.told()
	require.Empty(t, bus, "the control plane would take the environment for gone")
	require.Empty(t, metered)
	require.Equal(t, []string{"environment.teardown_unconfirmed: not confirmed"}, audited)
	require.Equal(t, string(aferrors.AFRUN002), entry.Detail["code"])
	for _, line := range l.said {
		require.NotContains(t, line, "egress decisions", "the log may be another checkout's, so it is not asked for")
	}

	d.Answers()
	l.nextCommand(o)
	td, err := o.Down(ctx)
	require.NoError(t, err)
	require.Empty(t, td.Pending)
	require.Empty(t, d.Names())
	bus, metered, audited = l.told()
	require.Equal(t, []string{string(events.EnvDestroying), string(events.EgressDecision), string(events.EnvDestroyed)}, bus)
	require.Equal(t, []string{"environment.torn_down"}, metered)
	require.Equal(t, []string{"environment.torn_down: removed"}, audited)

	l.nextCommand(o)
	_, err = o.Down(ctx)
	require.NoError(t, err)
	bus, _, _ = l.told()
	require.NotContains(t, bus, string(events.EgressDecision), "each decision is reported once")
}

func TestARemovalOfAnotherCheckoutsEnvironmentIsReportedToNobody(t *testing.T) {
	isolatedOwners(t)
	o, l := reportingCheckout(t, &schema.Manifest{Name: "shop"})
	other := checkoutAt(t, t.TempDir())
	other.envID = o.envID // as on a cluster, where two checkouts share the name
	d := fakes.NewDaemon(t, withEgress(other)...)
	t.Setenv("DOCKER_HOST", "tcp"+d.URL[len("http"):])
	td, err := o.Down(context.Background())
	require.NoError(t, err)
	require.Len(t, td.Pending, 1)
	bus, metered, audited := l.told()
	require.Empty(t, bus)
	require.Empty(t, metered)
	require.Empty(t, audited)
}

// The sidecar is asked for by its name, which two checkouts share, so it is
// checked again where its log is read. What stays on this machine is not.
func TestTheNetworkLogOfAnotherCheckoutIsNotSent(t *testing.T) {
	isolatedOwners(t)
	ctx := context.Background()
	for name, c := range map[string]struct {
		theirs bool
		sent   int
	}{"ours": {sent: 1}, "another checkout's": {theirs: true}} {
		t.Run(name, func(t *testing.T) {
			o, l := reportingCheckout(t, &schema.Manifest{Name: "shop"})
			from := o
			if c.theirs {
				from = checkoutAt(t, t.TempDir())
				from.envID = o.envID // as on a cluster, where two checkouts share the name
			}
			d := fakes.NewDaemon(t, withEgress(from)...)
			t.Setenv("DOCKER_HOST", "tcp"+d.URL[len("http"):])
			bus := events.NewBus(clock.New())
			bus.AddSink(l.bus)
			o.ReportDecisions(ctx, &session{bus: bus})
			require.NoError(t, bus.Close())
			require.Len(t, l.bus.OfType(events.EgressDecision), c.sent)
			require.Equal(t, c.theirs, len(l.said) == 1, "a log that was not sent is mentioned")
			shown, err := o.Decisions(ctx, 0)
			require.NoError(t, err)
			require.Len(t, shown, 1, "af net shows what is on this machine")
		})
	}
}

func TestARemovalThatLeavesSomethingSaysSo(t *testing.T) {
	isolatedOwners(t)
	o, l := reportingCheckout(t, &schema.Manifest{Name: "shop"})
	d := fakes.NewDaemon(t, environmentOf(o, true)...)
	t.Setenv("DOCKER_HOST", "tcp"+d.URL[len("http"):])
	d.CutAfter(3) // after the question of the owner
	td, err := o.Down(context.Background())
	require.NoError(t, err)
	require.NotEmpty(t, td.Pending)
	_, _, audited := l.told()
	require.Equal(t, []string{"environment.torn_down: incomplete"}, audited)
}

func TestAStartThatMadeNothingIsNotReportedAsAnEnvironment(t *testing.T) {
	for _, c := range []struct {
		name     string
		manifest *schema.Manifest
		theirs   bool
		cut      bool
		code     aferrors.Code
	}{
		{name: "another checkout's", manifest: &schema.Manifest{Name: "shop"}, theirs: true, code: aferrors.AFRUN057},
		{name: "nobody could say", manifest: &schema.Manifest{Name: "shop"}, cut: true, code: aferrors.AFRUN002},
		{name: "nobody could say, and it stopped earlier", manifest: needsAToken(), cut: true, code: aferrors.AFSEC001},
	} {
		t.Run(c.name, func(t *testing.T) {
			isolatedOwners(t)
			ctx := context.Background()
			o, l := reportingCheckout(t, c.manifest)
			d := fakes.NewDaemon(t)
			t.Setenv("DOCKER_HOST", "tcp"+d.URL[len("http"):])
			if c.theirs {
				theirs := checkoutAt(t, t.TempDir())
				require.NoError(t, os.MkdirAll(filepath.Join(theirs.opts.Root, StateDir), 0o700))
				require.NoError(t, theirs.recordEnvOwner(ctx))
				theirs.envID = o.envID // as on a cluster, where two checkouts share the name
				d = fakes.NewDaemon(t, environmentOf(theirs, true)...)
				t.Setenv("DOCKER_HOST", "tcp"+d.URL[len("http"):])
			}
			if c.cut {
				d.CutAfter(0)
			}
			_, err := o.Up(ctx)
			require.ErrorIs(t, err, aferrors.Coded(c.code))
			require.Len(t, l.audited, 1)
			require.Equal(t, string(c.code), l.audited[0].Detail["code"])
			bus, metered, audited := l.told()
			require.Empty(t, bus, "the control plane would take the other checkout's environment for failed")
			require.Empty(t, metered)
			require.Equal(t, []string{"environment.not_started: not started"}, audited)
			require.Empty(t, d.Changes())
		})
	}
}

// A run that fails for its own reasons is still counted.
func TestAStartThatFailsAfterTheAnswerIsReported(t *testing.T) {
	isolatedOwners(t)
	o, l := reportingCheckout(t, needsAToken())
	d := fakes.NewDaemon(t)
	t.Setenv("DOCKER_HOST", "tcp"+d.URL[len("http"):])
	_, err := o.Up(context.Background())
	require.Error(t, err)
	bus, metered, audited := l.told()
	require.Equal(t, []string{string(events.EnvCreating), string(events.EnvFailed)}, bus)
	require.Equal(t, []string{"environment.created"}, metered)
	require.Equal(t, []string{"environment.created: failed"}, audited)
}

// The runtime can answer again right after it did not say whose environment it
// is. Its sidecar still holds decisions that nobody has reported.
func TestARuntimeThatAnswersAgainKeepsTheUnreportedLog(t *testing.T) {
	isolatedOwners(t)
	ctx := context.Background()
	o := checkoutAt(t, t.TempDir())
	db, err := state.Open(ctx, t.TempDir())
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	rt := &inventoried{Runtime: fakes.NewRuntime()}
	s := &session{db: db, runtime: rt, dbProv: fakes.NewInMemoryDatabase(), journal: journal.New(db, clock.New(), nil),
		unsure: aferrors.Coded(aferrors.AFRUN002, "endpoint", "nowhere")}
	td := o.teardown(ctx, s, o.envID, "af down")
	require.Nil(t, rt.ctx, "the runtime was told to remove it")
	require.NotEmpty(t, td.Pending)
	s.unsure = nil
	_ = o.teardown(ctx, s, o.envID, "af down")
	require.NotNil(t, rt.ctx)
}

// silent is a runtime that cannot list what it holds.
type silent struct{ *fakes.Runtime }

func (silent) Inventory(context.Context) ([]provider.Resource, error) {
	return nil, errors.New("no answer")
}

func TestASweepWithoutAnAnswerReportsNoRemoval(t *testing.T) {
	isolatedOwners(t)
	ctx := context.Background()
	o := checkoutAt(t, t.TempDir())
	bus := events.NewBus(clock.New())
	sink := events.NewMemorySink(64)
	bus.AddSink(sink)
	s := &session{bus: bus, runtime: silent{fakes.NewRuntime()}}
	w := &sweeper{o: o, s: s, result: &ReapResult{Teardowns: map[string]*Teardown{}}, stateDir: t.TempDir()}
	_, err := w.Destroy(ctx, "shop-main-1")
	require.ErrorContains(t, err, "no answer")
	require.Empty(t, w.result.Teardowns)
	require.NoError(t, bus.Close())
	require.Empty(t, sink.Events())
}

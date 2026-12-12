package supabase

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// These tests cover the golden dump that Branch starts while the branch is
// being created. Each one needs the live fixture, as stage_phases_live_test.go
// does, and skips without it.
//
// The overlap is made deterministic rather than left to timing: the fake API
// holds the create call until the dump has started, so a dump that runs after
// the create cannot pass the overlap check.

const prefetchVersion = "20260101000000-prefetch1"

// heldCreate answers a branch create only once gate is closed, or after twenty
// seconds, and then either passes the call to next or, when fail is set,
// answers 500. Every other request goes straight to next.
type heldCreate struct {
	next http.Handler
	gate <-chan struct{}
	fail bool
}

func (h heldCreate) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/branches") {
		select {
		case <-h.gate:
		case <-time.After(20 * time.Second):
		case <-r.Context().Done():
			return
		}
		if h.fail {
			http.Error(w, `{"message":"create refused by the test"}`, http.StatusInternalServerError)
			return
		}
	}
	h.next.ServeHTTP(w, r)
}

// prefetchProvider serves h as the Management API and reaches branch databases
// through conn.
func prefetchProvider(t *testing.T, h http.Handler, conn func(d Detail) secrets.Value) *Provider {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	p, err := New(Options{
		Token:        secrets.New("sbp_test"),
		ProjectRef:   "stageproj",
		BaseURL:      srv.URL,
		Clock:        clock.New(),
		SeedSQL:      "SELECT 1",
		Version:      17,
		PollInterval: 10 * time.Millisecond,
		PollTimeout:  30 * time.Second,
		ConnOverride: conn,
	})
	require.NoError(t, err)
	return p
}

// goldenToSource sends the golden branch to the source database and every other
// branch to the target.
func goldenToSource(srcURL, tgtURL string) func(d Detail) secrets.Value {
	return func(d Detail) secrets.Value {
		if d.Ref == stageGoldenID {
			return secrets.New(srcURL)
		}
		return secrets.New(tgtURL)
	}
}

func goldenFake(version string) *stageFakeAPI {
	return &stageFakeAPI{golden: Branch{
		ID: stageGoldenID, Name: PrefixGolden + version, Status: "MIGRATIONS_PASSED",
		CreatedAt: time.Now().UTC(),
	}}
}

// dumpStartedRecorder returns a recorder that closes started when the golden's
// dump begins. Its emit runs on the dump goroutine, so it closes the channel
// once and nothing else.
func dumpStartedRecorder(started chan struct{}) *phasetime.Recorder {
	var once sync.Once
	return phasetime.New(clock.New(), func(e phasetime.Event) {
		if e.Kind == "started" && e.Phase == "database/dump" {
			once.Do(func() { close(started) })
		}
	})
}

func findStage(t *testing.T, ts []phasetime.Timing, name string) phasetime.Timing {
	t.Helper()
	for _, tm := range ts {
		if tm.Phase == name {
			return tm
		}
	}
	require.FailNow(t, "stage not recorded", "%s; got %v", name, phaseNames(ts))
	return phasetime.Timing{}
}

// tmpIsEmpty fails when the test's temporary directory holds anything, which
// is what a removed archive looks like.
func tmpIsEmpty(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Empty(t, entries, "a dump archive was left behind in %s", dir)
}

// branchSnapshot describes what a database holds: every table outside the
// catalogs and each probe row, in a stable order.
func branchSnapshot(t *testing.T, conn secrets.Value) string {
	t.Helper()
	ctx := context.Background()
	c, err := pgx.Connect(ctx, conn.Reveal())
	require.NoError(t, err)
	defer func() { _ = c.Close(ctx) }()

	var out strings.Builder
	rows, err := c.Query(ctx, `SELECT table_schema || '.' || table_name FROM information_schema.tables
		WHERE table_schema NOT IN ('pg_catalog', 'information_schema') ORDER BY 1`)
	require.NoError(t, err)
	for rows.Next() {
		var name string
		require.NoError(t, rows.Scan(&name))
		out.WriteString("table " + name + "\n")
	}
	require.NoError(t, rows.Err())
	rows.Close()

	probe, err := c.Query(ctx, `SELECT id FROM public.stage_probe ORDER BY id`)
	require.NoError(t, err)
	for probe.Next() {
		var id int
		require.NoError(t, probe.Scan(&id))
		fmt.Fprintf(&out, "probe %d\n", id)
	}
	require.NoError(t, probe.Err())
	probe.Close()
	return out.String()
}

// TestBranchDumpsTheGoldenWhileTheBranchIsCreated checks the overlap itself:
// the dump starts while the create is still in flight, and the branch that
// comes out holds the golden. The create is held until the dump has started.
func TestBranchDumpsTheGoldenWhileTheBranchIsCreated(t *testing.T) {
	srcURL, tgtURL := stageSourceDBs(t)
	fake := goldenFake(prefetchVersion)

	started := make(chan struct{})
	rec := dumpStartedRecorder(started)
	p := prefetchProvider(t, heldCreate{next: fake, gate: started}, goldenToSource(srcURL, tgtURL))

	ctx := phasetime.WithStages(context.Background(), rec, "database")
	b, err := p.Branch(ctx, prefetchVersion, "prefetch-env")
	require.NoError(t, err)
	require.Equal(t, stageEnvID, b.ProviderRef)

	ts := rec.Timings()
	create := findStage(t, ts, "database/create")
	dump := findStage(t, ts, "database/dump")
	require.False(t, dump.Failed, "the golden dump failed")
	require.Less(t, dump.Start, create.Start+create.Seconds,
		"the dump must start before the create ends; the create was held until it did")
	require.Equal(t, 1, countStage(ts, "database/dump"), "the golden is dumped once on the happy path")

	require.Equal(t, branchSnapshot(t, secrets.New(srcURL)), branchSnapshot(t, secrets.New(tgtURL)))
}

// TestBranchResultIsIdenticalWithAndWithoutPrefetch compares a branch filled
// with the prefetch against one refilled by Reset, which never prefetches. Both
// must hold exactly what the golden holds.
func TestBranchResultIsIdenticalWithAndWithoutPrefetch(t *testing.T) {
	srcURL, tgtURL := stageSourceDBs(t)
	fake := goldenFake(prefetchVersion)
	p := prefetchProvider(t, fake, goldenToSource(srcURL, tgtURL))

	want := branchSnapshot(t, secrets.New(srcURL))

	b, err := p.Branch(context.Background(), prefetchVersion, "identity-env")
	require.NoError(t, err)
	withPrefetch := branchSnapshot(t, secrets.New(tgtURL))
	require.Equal(t, want, withPrefetch)

	require.NoError(t, p.Reset(context.Background(), b))
	withoutPrefetch := branchSnapshot(t, secrets.New(tgtURL))
	require.Equal(t, want, withoutPrefetch)
}

// TestBranchDoesNotDumpWhenTheDefaultBranchGuardRefuses plants the production
// row under the name this environment would take. Branch refuses before the
// create, and nothing may be dumped or written to disk on the way to that
// refusal.
func TestBranchDoesNotDumpWhenTheDefaultBranchGuardRefuses(t *testing.T) {
	srcURL, tgtURL := stageSourceDBs(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	fake := goldenFake(prefetchVersion)
	fake.branches = []Branch{{
		ID: "default-branch-id", Name: PrefixEnv + branchSafe("guard-env"),
		IsDefault: true, Status: "MIGRATIONS_PASSED", CreatedAt: time.Now().UTC(),
	}}

	// The refusal is only a listing away, so a dump started early would be
	// canceled before it ran and nothing would show. The listing stage therefore
	// waits, before its request, until a dump has started or five seconds pass.
	// A correct Branch never starts one, so the wait runs out and the refusal
	// stands; an early dump starts inside the wait and is seen.
	started := make(chan struct{})
	var once sync.Once
	rec := phasetime.New(clock.New(), func(e phasetime.Event) {
		switch {
		case e.Kind == "started" && e.Phase == "database/dump":
			once.Do(func() { close(started) })
		case e.Kind == "started" && e.Phase == "database/list":
			select {
			case <-started:
			case <-time.After(5 * time.Second):
			}
		}
	})
	p := prefetchProvider(t, fake, goldenToSource(srcURL, tgtURL))

	_, err := p.Branch(phasetime.WithStages(context.Background(), rec, "database"), prefetchVersion, "guard-env")
	require.Error(t, err)

	ts := rec.Timings()
	require.Equal(t, 0, countStage(ts, "database/dump"), "the guard refused, so nothing may be dumped")
	require.Equal(t, 0, countStage(ts, "database/create"))
	tmpIsEmpty(t, tmp)
}

// TestBranchCreateFailureLeavesNoArchiveAndNoDump fails the create after the
// dump has started. Branch must not return until the dump has stopped and its
// archive is gone, which the recorder shows: the dump's timing exists only once
// its stage has finished.
func TestBranchCreateFailureLeavesNoArchiveAndNoDump(t *testing.T) {
	srcURL, tgtURL := stageSourceDBs(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	started := make(chan struct{})
	rec := dumpStartedRecorder(started)
	fake := goldenFake(prefetchVersion)
	p := prefetchProvider(t, heldCreate{next: fake, gate: started, fail: true}, goldenToSource(srcURL, tgtURL))

	b, err := p.Branch(phasetime.WithStages(context.Background(), rec, "database"), prefetchVersion, "failed-env")
	require.Error(t, err)
	require.Empty(t, b.ProviderRef, "a failed create must not hand back a branch")

	ts := rec.Timings()
	require.Equal(t, 1, countStage(ts, "database/dump"),
		"the dump was started and must have finished before Branch returned")
	tmpIsEmpty(t, tmp)
}

// TestBranchContextCancelMidDumpLeavesNothing cancels the branch's context while
// the golden dump is running. The dump stops, Branch returns the cancellation,
// and nothing is left in the temporary directory.
func TestBranchContextCancelMidDumpLeavesNothing(t *testing.T) {
	srcURL, tgtURL := stageSourceDBs(t)
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	started := make(chan struct{})
	rec := dumpStartedRecorder(started)
	go func() {
		<-started
		time.Sleep(30 * time.Millisecond) // let pg_dump get going before the cancel
		cancel()
	}()

	fake := goldenFake(prefetchVersion)
	p := prefetchProvider(t, heldCreate{next: fake, gate: started}, goldenToSource(srcURL, tgtURL))

	_, err := p.Branch(phasetime.WithStages(ctx, rec, "database"), prefetchVersion, "cancel-env")
	require.Error(t, err)

	require.Equal(t, 1, countStage(rec.Timings(), "database/dump"))
	tmpIsEmpty(t, tmp)
}

// TestBranchFallsBackWhenThePrefetchFails makes the first golden connection,
// the prefetch's, unusable. The dump fails before it starts, the branch is
// still created, and the restore dumps the golden itself, so the result is the
// same and a failed prefetch fails nothing.
func TestBranchFallsBackWhenThePrefetchFails(t *testing.T) {
	srcURL, tgtURL := stageSourceDBs(t)

	var goldenCalls atomic.Int32
	firstGolden := make(chan struct{})
	conn := func(d Detail) secrets.Value {
		if d.Ref != stageGoldenID {
			return secrets.New(tgtURL)
		}
		if goldenCalls.Add(1) == 1 {
			close(firstGolden)
			return secrets.New("postgres://[::1")
		}
		return secrets.New(srcURL)
	}

	rec := phasetime.New(clock.New(), nil)
	fake := goldenFake(prefetchVersion)
	// The create is held until the prefetch has asked for its connection, which
	// is the only caller that can ask before the create ends.
	p := prefetchProvider(t, heldCreate{next: fake, gate: firstGolden}, conn)

	b, err := p.Branch(phasetime.WithStages(context.Background(), rec, "database"), prefetchVersion, "fallback-env")
	require.NoError(t, err)
	require.Equal(t, stageEnvID, b.ProviderRef)

	require.Equal(t, branchSnapshot(t, secrets.New(srcURL)), branchSnapshot(t, secrets.New(tgtURL)))
	require.Equal(t, 1, countStage(rec.Timings(), "database/dump"),
		"the fallback dump is the only dump")
}

// TestBranchExistingFilledBranchStartsNoPrefetch shows the retry path: a branch
// that already holds the golden is handed back without a fill, so no dump is
// started for it.
func TestBranchExistingFilledBranchStartsNoPrefetch(t *testing.T) {
	srcURL, tgtURL := stageSourceDBs(t)
	ctx := context.Background()
	src, err := pgx.Connect(ctx, srcURL)
	require.NoError(t, err)
	// The fixture connects as supabase_admin, and a schema that role owns is one
	// the provider takes for the platform's and leaves out of the copy. So the
	// golden's metadata schema is handed to an application role, as a golden's
	// own schema is in production.
	_, err = src.Exec(ctx, `DO $$ BEGIN CREATE ROLE af_meta_owner NOLOGIN;
		EXCEPTION WHEN duplicate_object THEN NULL; END $$`)
	require.NoError(t, err)
	_, err = src.Exec(ctx, "CREATE SCHEMA "+MetaSchema+" AUTHORIZATION af_meta_owner")
	require.NoError(t, err)
	_, err = src.Exec(ctx, "CREATE TABLE "+MetaSchema+".golden (version text PRIMARY KEY)")
	require.NoError(t, err)
	_, err = src.Exec(ctx, "INSERT INTO "+MetaSchema+".golden VALUES ($1)", prefetchVersion)
	require.NoError(t, err)
	require.NoError(t, src.Close(ctx))

	fake := goldenFake(prefetchVersion)
	p := prefetchProvider(t, fake, goldenToSource(srcURL, tgtURL))

	first := phasetime.New(clock.New(), nil)
	_, err = p.Branch(phasetime.WithStages(ctx, first, "database"), prefetchVersion, "existing-env")
	require.NoError(t, err)
	require.Equal(t, 1, countStage(first.Timings(), "database/dump"))

	second := phasetime.New(clock.New(), nil)
	b, err := p.Branch(phasetime.WithStages(ctx, second, "database"), prefetchVersion, "existing-env")
	require.NoError(t, err)
	require.Equal(t, stageEnvID, b.ProviderRef)

	ts := second.Timings()
	require.Equal(t, 0, countStage(ts, "database/create"), "the branch already existed")
	require.Equal(t, 0, countStage(ts, "database/dump"), "a filled branch is not dumped again")
}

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
	"github.com/antifailure/antifailure/engine/pkg/provider"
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

// TestBranchOfAnExistingUsedBranchResetsItToTheGolden shows that a branch that
// already exists is never handed back as is: an earlier af up on the same
// environment whose teardown never ran or failed may have written into it, and
// the next af up must start from the golden, not from that data. holdsVersion
// could never tell a retry after a timeout apart from a used branch, so it is
// gone and the found branch is always emptied and restored from the current
// golden through the same fill path a new branch uses.
func TestBranchOfAnExistingUsedBranchResetsItToTheGolden(t *testing.T) {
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

	// The first af up fills the environment branch from the golden.
	first := phasetime.New(clock.New(), nil)
	owner := provider.WithOwner(ctx, takeoverOwner("used-env-owner"))
	_, err = p.Branch(phasetime.WithStages(owner, first, "database"), prefetchVersion, "used-env")
	require.NoError(t, err)

	// A later run on the same environment wrote into it: a row in a table of
	// the application's schema, a row in a platform-ish table the app may
	// touch, and a whole extra table. The _antifailure schema is not written.
	tgt, err := pgx.Connect(ctx, tgtURL)
	require.NoError(t, err)
	defer func() { _ = tgt.Close(ctx) }()
	_, err = tgt.Exec(ctx, `CREATE TABLE public.app_table (id int PRIMARY KEY, data text);
		INSERT INTO public.app_table VALUES (1, 'used data');
		CREATE TABLE public.extra_table (id int PRIMARY KEY);
		INSERT INTO public.extra_table VALUES (1);
		CREATE SCHEMA platformish;
		CREATE TABLE platformish.sessions (id int PRIMARY KEY, token text);
		INSERT INTO platformish.sessions VALUES (1, 'stolen token')`)
	require.NoError(t, err)

	// Branching the same environment again resets the branch: the golden is
	// dumped again, the branch is emptied and refilled, and nothing the run
	// wrote survives.
	second := phasetime.New(clock.New(), nil)
	b, err := p.Branch(phasetime.WithStages(owner, second, "database"), prefetchVersion, "used-env")
	require.NoError(t, err)
	require.Equal(t, stageEnvID, b.ProviderRef)

	ts := second.Timings()
	// The branch already existed, so no create.
	require.Equal(t, 0, countStage(ts, "database/create"), "the branch already existed")
	// But a dump IS started for the reset (the golden is dumped again).
	require.Equal(t, 1, countStage(ts, "database/dump"), "a found branch is reset, so the golden is dumped again")
	// The fill stages should have run (empty, carried-rows, restore, analyze).
	require.Equal(t, 1, countStage(ts, "database/empty"), "the branch is emptied during reset")
	require.Equal(t, 1, countStage(ts, "database/restore"), "the golden is restored during reset")

	// Verify the planted rows and the extra table are gone.
	for _, table := range []string{"app_table", "extra_table"} {
		var count int
		err = tgt.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename = $1`, table).Scan(&count)
		require.NoError(t, err)
		require.Equal(t, 0, count, "the planted table "+table+" must be gone after reset")
	}
	var count int
	err = tgt.QueryRow(ctx, `SELECT count(*) FROM pg_tables WHERE schemaname = 'platformish' AND tablename = 'sessions'`).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 0, count, "the platform-ish table must be gone after reset")
	var schemas int
	err = tgt.QueryRow(ctx, "SELECT count(*) FROM pg_namespace WHERE nspname = 'platformish'").Scan(&schemas)
	require.NoError(t, err)
	require.Equal(t, 0, schemas, "the platform-ish schema must be gone after reset")

	// Verify the golden's rows are present, including its _antifailure
	// metadata schema (restored from the golden, not touched by the run).
	var probeID int
	err = tgt.QueryRow(ctx, "SELECT id FROM public.stage_probe ORDER BY id").Scan(&probeID)
	require.NoError(t, err)
	require.Equal(t, 1, probeID, "the golden's probe row must be present after reset")
	var version string
	err = tgt.QueryRow(ctx, "SELECT version FROM "+MetaSchema+".golden").Scan(&version)
	require.NoError(t, err)
	require.Equal(t, prefetchVersion, version, "the golden's metadata schema must be restored from the golden")
}

// TestBranchResetUsesTheCurrentGoldenNotTheOneItWasMadeFrom verifies that when
// a branch is reset, it uses the CURRENT golden version passed to Branch, not
// the version the branch was originally created from (which is stored in its
// annotation).
func TestBranchResetUsesTheCurrentGoldenNotTheOneItWasMadeFrom(t *testing.T) {
	srcURL, tgtURL := stageSourceDBs(t)
	ctx := context.Background()

	// Create a first golden version with specific data.
	v1 := "20260101000000-golden1"
	src, err := pgx.Connect(ctx, srcURL)
	require.NoError(t, err)
	_, err = src.Exec(ctx, `DO $$ BEGIN CREATE ROLE af_meta_owner NOLOGIN;
		EXCEPTION WHEN duplicate_object THEN NULL; END $$`)
	require.NoError(t, err)
	_, err = src.Exec(ctx, "CREATE SCHEMA "+MetaSchema+" AUTHORIZATION af_meta_owner")
	require.NoError(t, err)
	_, err = src.Exec(ctx, "CREATE TABLE "+MetaSchema+".golden (version text PRIMARY KEY)")
	require.NoError(t, err)
	_, err = src.Exec(ctx, "INSERT INTO "+MetaSchema+".golden VALUES ($1)", v1)
	require.NoError(t, err)
	// Add a marker table to distinguish v1.
	_, err = src.Exec(ctx, "CREATE TABLE public.golden_marker (version text PRIMARY KEY)")
	require.NoError(t, err)
	_, err = src.Exec(ctx, "INSERT INTO public.golden_marker VALUES ($1)", v1)
	require.NoError(t, err)
	require.NoError(t, src.Close(ctx))

	fake1 := goldenFake(v1)
	srv1 := httptest.NewServer(fake1)
	t.Cleanup(srv1.Close)
	p, err := New(Options{
		Token:        secrets.New("sbp_test"),
		ProjectRef:   "stageproj",
		BaseURL:      srv1.URL,
		Clock:        clock.New(),
		SeedSQL:      "SELECT 1",
		Version:      17,
		PollInterval: 10 * time.Millisecond,
		PollTimeout:  30 * time.Second,
		ConnOverride: goldenToSource(srcURL, tgtURL),
	})
	require.NoError(t, err)

	// Create the branch from v1.
	first := phasetime.New(clock.New(), nil)
	_, err = p.Branch(phasetime.WithStages(ctx, first, "database"), v1, "reset-version-env")
	require.NoError(t, err)

	// Now create a second golden version with different data.
	v2 := "20260102000000-golden2"
	src, err = pgx.Connect(ctx, srcURL)
	require.NoError(t, err)
	_, err = src.Exec(ctx, "TRUNCATE TABLE "+MetaSchema+".golden")
	require.NoError(t, err)
	_, err = src.Exec(ctx, "INSERT INTO "+MetaSchema+".golden VALUES ($1)", v2)
	require.NoError(t, err)
	_, err = src.Exec(ctx, "TRUNCATE TABLE public.golden_marker")
	require.NoError(t, err)
	_, err = src.Exec(ctx, "INSERT INTO public.golden_marker VALUES ($1)", v2)
	require.NoError(t, err)
	require.NoError(t, src.Close(ctx))

	// Update the fake to return the new golden.
	fake2 := goldenFake(v2)
	srv2 := httptest.NewServer(fake2)
	t.Cleanup(srv2.Close)
	p, err = New(Options{
		Token:        secrets.New("sbp_test"),
		ProjectRef:   "stageproj",
		BaseURL:      srv2.URL,
		Clock:        clock.New(),
		SeedSQL:      "SELECT 1",
		Version:      17,
		PollInterval: 10 * time.Millisecond,
		PollTimeout:  30 * time.Second,
		ConnOverride: goldenToSource(srcURL, tgtURL),
	})
	require.NoError(t, err)

	// Call Branch again with v2. The existing branch should be reset to v2's data.
	second := phasetime.New(clock.New(), nil)
	b, err := p.Branch(phasetime.WithStages(ctx, second, "database"), v2, "reset-version-env")
	require.NoError(t, err)
	require.Equal(t, stageEnvID, b.ProviderRef)
	require.Equal(t, v2, b.From, "the returned branch must report the current golden version")

	// Verify the branch now has v2's data, not v1's.
	tgt, err := pgx.Connect(ctx, tgtURL)
	require.NoError(t, err)
	var marker string
	err = tgt.QueryRow(ctx, "SELECT version FROM public.golden_marker").Scan(&marker)
	require.NoError(t, err)
	require.Equal(t, v2, marker, "the branch must have the current golden's data, not the original")
	require.NoError(t, tgt.Close(ctx))
}

// TestBranchResetFailsClosedWhenTheGoldenIsGone verifies that when a branch is
// reset but the golden version no longer exists, the reset fails with
// AF-DB-004 and the branch is left untouched (planted row still there).
func TestBranchResetFailsClosedWhenTheGoldenIsGone(t *testing.T) {
	srcURL, tgtURL := stageSourceDBs(t)
	ctx := context.Background()

	v1 := "20260101000000-golden-gone"
	src, err := pgx.Connect(ctx, srcURL)
	require.NoError(t, err)
	_, err = src.Exec(ctx, `DO $$ BEGIN CREATE ROLE af_meta_owner NOLOGIN;
		EXCEPTION WHEN duplicate_object THEN NULL; END $$`)
	require.NoError(t, err)
	_, err = src.Exec(ctx, "CREATE SCHEMA "+MetaSchema+" AUTHORIZATION af_meta_owner")
	require.NoError(t, err)
	_, err = src.Exec(ctx, "CREATE TABLE "+MetaSchema+".golden (version text PRIMARY KEY)")
	require.NoError(t, err)
	_, err = src.Exec(ctx, "INSERT INTO "+MetaSchema+".golden VALUES ($1)", v1)
	require.NoError(t, err)
	// Add a marker table to distinguish the golden.
	_, err = src.Exec(ctx, "CREATE TABLE public.golden_marker (version text PRIMARY KEY)")
	require.NoError(t, err)
	_, err = src.Exec(ctx, "INSERT INTO public.golden_marker VALUES ($1)", v1)
	require.NoError(t, err)
	require.NoError(t, src.Close(ctx))

	fake := goldenFake(v1)
	srv := httptest.NewServer(fake)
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
		ConnOverride: goldenToSource(srcURL, tgtURL),
	})
	require.NoError(t, err)

	// Create the branch from v1.
	first := phasetime.New(clock.New(), nil)
	_, err = p.Branch(phasetime.WithStages(ctx, first, "database"), v1, "golden-gone-env")
	require.NoError(t, err)

	// Now REMOVE the golden from the fake (simulate DestroyGolden).
	fake.mu.Lock()
	fake.golden = Branch{} // empty golden means not found
	fake.mu.Unlock()

	// Plant a row in the target to verify it's left untouched.
	tgt, err := pgx.Connect(ctx, tgtURL)
	require.NoError(t, err)
	_, err = tgt.Exec(ctx, "CREATE TABLE public.app_table (id int PRIMARY KEY, data text)")
	require.NoError(t, err)
	_, err = tgt.Exec(ctx, "INSERT INTO public.app_table VALUES (1, 'user data')")
	require.NoError(t, err)
	require.NoError(t, tgt.Close(ctx))

	// Call Branch again with v1. The golden is gone, so reset should fail.
	second := phasetime.New(clock.New(), nil)
	b, err := p.Branch(phasetime.WithStages(ctx, second, "database"), v1, "golden-gone-env")
	require.Error(t, err)
	require.Contains(t, err.Error(), "AF-DB-004", "must fail with AF-DB-004 when golden is gone")
	require.Empty(t, b.ProviderRef, "branch ref must be empty on failure")

	// Verify the planted row is STILL THERE (branch left untouched).
	tgt, err = pgx.Connect(ctx, tgtURL)
	require.NoError(t, err)
	var count int
	err = tgt.QueryRow(ctx, "SELECT count(*) FROM public.app_table").Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 1, count, "the branch must be left untouched when golden is gone")
	require.NoError(t, tgt.Close(ctx))
}

// TestBranchResetDoesNotCountAgainstMaxBranches verifies that resetting an
// existing branch does not count against the maxBranches limit (only creates do).
func TestBranchResetDoesNotCountAgainstMaxBranches(t *testing.T) {
	srcURL, tgtURL := stageSourceDBs(t)
	ctx := context.Background()

	v1 := "20260101000000-max-branches"
	src, err := pgx.Connect(ctx, srcURL)
	require.NoError(t, err)
	_, err = src.Exec(ctx, `DO $$ BEGIN CREATE ROLE af_meta_owner NOLOGIN;
		EXCEPTION WHEN duplicate_object THEN NULL; END $$`)
	require.NoError(t, err)
	_, err = src.Exec(ctx, "CREATE SCHEMA "+MetaSchema+" AUTHORIZATION af_meta_owner")
	require.NoError(t, err)
	_, err = src.Exec(ctx, "CREATE TABLE "+MetaSchema+".golden (version text PRIMARY KEY)")
	require.NoError(t, err)
	_, err = src.Exec(ctx, "INSERT INTO "+MetaSchema+".golden VALUES ($1)", v1)
	require.NoError(t, err)
	require.NoError(t, src.Close(ctx))

	// Provider with maxBranches = 1.
	fake := goldenFake(v1)
	srv := httptest.NewServer(fake)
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
		ConnOverride: goldenToSource(srcURL, tgtURL),
		MaxBranches:  1,
	})
	require.NoError(t, err)

	// First call creates the branch.
	first := phasetime.New(clock.New(), nil)
	owner := provider.WithOwner(ctx, takeoverOwner("max-branches-owner"))
	_, err = p.Branch(phasetime.WithStages(owner, first, "database"), v1, "max-branches-env")
	require.NoError(t, err)

	// Second call resets the same branch - should NOT hit maxBranches limit.
	second := phasetime.New(clock.New(), nil)
	b, err := p.Branch(phasetime.WithStages(owner, second, "database"), v1, "max-branches-env")
	require.NoError(t, err, "reset must not count against maxBranches")
	require.Equal(t, stageEnvID, b.ProviderRef)

	// But creating a DIFFERENT environment should hit the limit.
	third := phasetime.New(clock.New(), nil)
	_, err = p.Branch(phasetime.WithStages(ctx, third, "database"), v1, "max-branches-env-2")
	require.Error(t, err)
	require.Contains(t, err.Error(), "AF-DB-006", "creating a second env must hit maxBranches")
}

// TestBranchResetStillRefusesWhenTheNameIsTheDefaultBranch verifies that the
// AF-DB-048 guard (refusing to use the default branch) still applies and
// runs before any dump or fill.
func TestBranchResetStillRefusesWhenTheNameIsTheDefaultBranch(t *testing.T) {
	srcURL, tgtURL := stageSourceDBs(t)
	ctx := context.Background()

	v1 := "20260101000000-default-branch"
	src, err := pgx.Connect(ctx, srcURL)
	require.NoError(t, err)
	_, err = src.Exec(ctx, `DO $$ BEGIN CREATE ROLE af_meta_owner NOLOGIN;
		EXCEPTION WHEN duplicate_object THEN NULL; END $$`)
	require.NoError(t, err)
	_, err = src.Exec(ctx, "CREATE SCHEMA "+MetaSchema+" AUTHORIZATION af_meta_owner")
	require.NoError(t, err)
	_, err = src.Exec(ctx, "CREATE TABLE "+MetaSchema+".golden (version text PRIMARY KEY)")
	require.NoError(t, err)
	_, err = src.Exec(ctx, "INSERT INTO "+MetaSchema+".golden VALUES ($1)", v1)
	require.NoError(t, err)
	require.NoError(t, src.Close(ctx))

	// Fake with the default branch carrying the env name.
	fake := goldenFake(v1)
	fake.branches = []Branch{{
		ID: "default-branch-id", Name: PrefixEnv + branchSafe("default-env"),
		IsDefault: true, Status: "MIGRATIONS_PASSED", CreatedAt: time.Now().UTC(),
	}}

	// Track if dump was started.
	started := make(chan struct{})
	var once sync.Once
	rec := phasetime.New(clock.New(), func(e phasetime.Event) {
		if e.Kind == "started" && e.Phase == "database/dump" {
			once.Do(func() { close(started) })
		}
	})
	srv := httptest.NewServer(fake)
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
		ConnOverride: goldenToSource(srcURL, tgtURL),
	})
	require.NoError(t, err)

	_, err = p.Branch(phasetime.WithStages(ctx, rec, "database"), v1, "default-env")
	require.Error(t, err)
	require.Contains(t, err.Error(), "AF-DB-048", "must refuse with AF-DB-048")

	// No dump must have been started.
	ts := rec.Timings()
	require.Equal(t, 0, countStage(ts, "database/dump"), "the guard refused, so nothing may be dumped")
	require.Equal(t, 0, countStage(ts, "database/create"))
	require.Equal(t, 0, countStage(ts, "database/empty"))
	require.Equal(t, 0, countStage(ts, "database/restore"))
}

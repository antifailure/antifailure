package supabase

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// The branch ids the fake API hands out.
const (
	stageGoldenID = "golden-branch-id"
	stageEnvID    = "env-branch-id"
)

// stageFakeAPI stands in for the Supabase Management API for one Branch call.
// It holds the golden branch and whatever the provider creates, and answers
// every route Branch touches. The databases behind the branches are real, and
// they are reached through ConnOverride, which is why this test needs the live
// fixture and skips without it.
type stageFakeAPI struct {
	mu       sync.Mutex
	golden   Branch
	branches []Branch
}

func (f *stageFakeAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/branches/"):
		id := strings.TrimPrefix(r.URL.Path, "/branches/")
		// A PATCH may carry only the annotation (an owner record) or only the
		// name, so each field is changed only when it is sent.
		var body struct {
			BranchName *string `json:"branch_name"`
			GitBranch  *string `json:"git_branch"`
		}
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for i := range f.branches {
			if f.branches[i].ID == id {
				if body.BranchName != nil {
					f.branches[i].Name = *body.BranchName
				}
				if body.GitBranch != nil {
					f.branches[i].GitBranch = *body.GitBranch
				}
			}
		}
		_, _ = w.Write([]byte("{}"))
	case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/branches"):
		_ = json.NewEncoder(w).Encode(append([]Branch{f.golden}, f.branches...))
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/branches"):
		var body createBranchBody
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		created := Branch{
			ID: stageEnvID, Name: body.BranchName, Status: "MIGRATIONS_PASSED",
			Persistent: true, GitBranch: body.GitBranch, CreatedAt: time.Now().UTC(),
		}
		f.branches = append(f.branches, created)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(created)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/branches/"):
		id := strings.TrimPrefix(r.URL.Path, "/branches/")
		_, _ = fmt.Fprintf(w,
			`{"ref":%q,"status":"ACTIVE_HEALTHY","db_host":"db.test.invalid","db_port":5432,"db_user":"postgres"}`, id)
	default:
		http.NotFound(w, r)
	}
}

// stageScratchDB creates an empty database on the fixture server and drops it
// when the test ends, and returns its URL.
func stageScratchDB(t *testing.T, admin, name string) string {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, admin)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize())
	require.NoError(t, err)
	require.NoError(t, conn.Close(ctx))
	t.Cleanup(func() {
		c, err := pgx.Connect(context.Background(), admin)
		if err != nil {
			return
		}
		defer func() { _ = c.Close(context.Background()) }()
		_, _ = c.Exec(context.Background(), "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()+" WITH (FORCE)")
	})
	u, err := url.Parse(admin)
	require.NoError(t, err)
	u.Path = "/" + name
	return u.String()
}

// stageSourceDBs makes a source database holding one table and an empty target,
// both on the fixture server, and returns their URLs.
func stageSourceDBs(t *testing.T) (srcURL, tgtURL string) {
	t.Helper()
	admin := requireSupabasePG(t)
	stamp := fmt.Sprintf("%d", time.Now().UnixNano())
	srcURL = stageScratchDB(t, admin, "af_stage_src_"+stamp)
	tgtURL = stageScratchDB(t, admin, "af_stage_tgt_"+stamp)

	ctx := context.Background()
	src, err := pgx.Connect(ctx, srcURL)
	require.NoError(t, err)
	_, err = src.Exec(ctx, "CREATE TABLE public.stage_probe (id integer PRIMARY KEY); INSERT INTO public.stage_probe VALUES (1);")
	require.NoError(t, err)
	require.NoError(t, src.Close(ctx))
	return srcURL, tgtURL
}

// newStageProvider is a provider whose API is fake and whose branch databases
// are the given URLs: the golden branch reads from src, every other branch is
// the target.
func newStageProvider(t *testing.T, fake *stageFakeAPI, srcURL, tgtURL string) *Provider {
	t.Helper()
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
		ConnOverride: func(d Detail) secrets.Value {
			if d.Ref == stageGoldenID {
				return secrets.New(srcURL)
			}
			return secrets.New(tgtURL)
		},
	})
	require.NoError(t, err)
	return p
}

// TestBranchRecordsItsStagesInOrderUnderTheDatabasePhase fills a new branch
// from an existing golden through the real copy and checks the stages it
// reports, in the order they run. The fake API answers the Management API
// calls, so the stages that wait on Supabase finish at once; the copy itself
// is real. Needs the live fixture and skips without it.
func TestBranchRecordsItsStagesInOrderUnderTheDatabasePhase(t *testing.T) {
	srcURL, tgtURL := stageSourceDBs(t)
	const version = "20260101000000-stage001"
	fake := &stageFakeAPI{golden: Branch{
		ID: stageGoldenID, Name: PrefixGolden + version, Status: "MIGRATIONS_PASSED",
		CreatedAt: time.Now().UTC(),
	}}
	p := newStageProvider(t, fake, srcURL, tgtURL)

	rec := phasetime.New(clock.New(), nil)
	branchCtx := phasetime.WithStages(context.Background(), rec, "database")
	b, err := p.Branch(branchCtx, version, "stage-env")
	require.NoError(t, err)
	require.Equal(t, stageEnvID, b.ProviderRef)

	want := []string{
		"database/list",
		"database/create",
		"database/wait-healthy",
		"database/migration-wait",
		"database/answering",
		"database/settle",
		"database/golden-conn",
		"database/empty",
		"database/carried-rows",
		"database/restore",
		"database/analyze",
	}
	requireStagesInOrder(t, rec.Timings(), want)

	// The dump is not in the order above: Branch starts it while the create is
	// running, so it is recorded earlier than the stages after it. It must still
	// be recorded exactly once, because the restore uses that one dump.
	require.Equal(t, 1, countStage(rec.Timings(), "database/dump"))
}

func countStage(ts []phasetime.Timing, name string) int {
	n := 0
	for _, tm := range ts {
		if tm.Phase == name {
			n++
		}
	}
	return n
}

// TestRefreshGoldenRecordsItsStagesInOrderUnderTheGoldenPhase builds a golden
// from a source through the real copy, publishes it, and checks the stages.
// Needs the live fixture and skips without it.
func TestRefreshGoldenRecordsItsStagesInOrderUnderTheGoldenPhase(t *testing.T) {
	srcURL, tgtURL := stageSourceDBs(t)
	fake := &stageFakeAPI{}
	p := newStageProvider(t, fake, srcURL, tgtURL)

	rec := phasetime.New(clock.New(), nil)
	refreshCtx := phasetime.WithStages(context.Background(), rec, "golden")
	gv, err := p.RefreshGolden(refreshCtx, provider.GoldenSpec{
		Version:   17,
		RulesHash: "stage-rules",
		SourceURL: secrets.New(srcURL),
	})
	require.NoError(t, err)
	require.NotEmpty(t, gv.ID)

	// The publish really renamed the candidate to the golden's name.
	fake.mu.Lock()
	var names []string
	for _, b := range fake.branches {
		names = append(names, b.Name)
	}
	fake.mu.Unlock()
	require.Contains(t, names, PrefixGolden+gv.ID)

	want := []string{
		"golden/create",
		"golden/wait-healthy",
		"golden/migration-wait",
		"golden/answering",
		"golden/settle",
		"golden/load",
		"golden/empty",
		"golden/carried-rows",
		"golden/dump",
		"golden/restore",
		"golden/analyze",
		"golden/publish",
	}
	requireStagesInOrder(t, rec.Timings(), want)
}

// requireStagesInOrder checks that every wanted stage was recorded, that none
// failed, and that the first time each one ran is in the wanted order.
func requireStagesInOrder(t *testing.T, ts []phasetime.Timing, want []string) {
	t.Helper()
	firsts := map[string]int{}
	for i, tm := range ts {
		require.False(t, tm.Failed, "%s failed", tm.Phase)
		if _, seen := firsts[tm.Phase]; !seen {
			firsts[tm.Phase] = i
		}
	}
	last := -1
	for _, name := range want {
		pos, ok := firsts[name]
		require.True(t, ok, "stage %s was not recorded; got %v", name, phaseNames(ts))
		require.Greater(t, pos, last, "stage %s ran out of order; got %v", name, phaseNames(ts))
		last = pos
	}
}

func phaseNames(ts []phasetime.Timing) []string {
	out := make([]string, 0, len(ts))
	for _, t := range ts {
		out = append(out, t.Phase)
	}
	return out
}

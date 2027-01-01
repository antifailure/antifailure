package env

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/choicecopy"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestChoicePostgresReplay(t *testing.T) {
	runner := requireRunner(t)
	ctx := t.Context()
	url := chaosInvDatabase(t, chaosInvDocker(t), "choice-orders")
	chaosInvExec(t, url, "CREATE DATABASE af_choice_seed")
	admin, err := pgx.ParseConfig(url)
	require.NoError(t, err)
	admin.Database = "postgres"
	seed := admin.Copy()
	seed.Database = "af_choice_seed"
	db, err := pgx.ConnectConfig(ctx, seed)
	require.NoError(t, err)
	_, err = db.Exec(ctx, "CREATE TABLE orders (method text NOT NULL); INSERT INTO orders VALUES ('private-cart')")
	require.NoError(t, err)
	require.NoError(t, db.Close(ctx))

	var repaired, unreadable atomic.Bool
	var mu sync.Mutex
	var starts, saved, names []string
	const read = "SELECT string_agg(method, ',' ORDER BY method COLLATE \"C\") FROM orders"
	store := choicecopy.Postgres{
		Admin: admin,
		Serve: func(w http.ResponseWriter, r *http.Request, c *pgx.Conn) {
			var before, name string
			if err := c.QueryRow(r.Context(), "SELECT current_database(), ("+read+")").Scan(&name, &before); err != nil {
				w.WriteHeader(500)
				return
			}
			method := "Pickup"
			if r.URL.Path == "/2" && repaired.Load() {
				method = "Delivery"
			}
			if _, err := c.Exec(r.Context(), "INSERT INTO orders VALUES ($1)", method); err != nil {
				w.WriteHeader(500)
				return
			}
			mu.Lock()
			names = append(names, name)
			starts = append(starts, before)
			mu.Unlock()
			_, _ = w.Write([]byte("Order confirmed"))
		},
		Snapshot: func(ctx context.Context, c *pgx.Conn) ([]byte, error) {
			var rows string
			err := c.QueryRow(ctx, read).Scan(&rows)
			if err == nil && rows != "private-cart" {
				mu.Lock()
				saved = append(saved, rows)
				mu.Unlock()
				if unreadable.Load() {
					return nil, errors.New("private-read-error")
				}
			}
			return []byte(rows), err
		},
		Check: func(choice choicecopy.Choice, state []byte) (bool, error) {
			return choice.Is("Pickup") && string(state) == "Pickup,private-cart" ||
				choice.Is("Delivery") && string(state) == "Delivery,private-cart", nil
		},
	}.Handler()
	server := httptest.NewServer(store)
	defer server.Close()
	root := t.TempDir()
	const menu = `
process.stdin.setRawMode(true);
process.stdin.once('data', async key => {
 const res = await fetch(process.env.AF_BASE_URL + '/' + key, {method:'POST'});
 console.log(res.ok ? await res.text() : 'Unavailable');
 process.exit();
});
console.log('1. Pickup\n2. Delivery');
`
	require.NoError(t, os.WriteFile(filepath.Join(root, "menu.cjs"), []byte(menu), 0600))
	m := terminalManifest(schema.TerminalWorkflow{Name: "orders", Command: "node", Args: []string{"menu.cjs"},
		Control: "Pickup", AlternativeControls: []string{"Delivery"}, Expect: []string{`"Order confirmed"`}, Screen: &schema.TerminalScreen{Rows: 24, Cols: 80}})
	m.Database = &schema.Database{Provider: schema.DBDocker}
	m.Datastores = []schema.Datastore{{Name: schema.PrimaryDatastore, Engine: "postgres", Provider: string(schema.DBDocker), Stance: schema.StanceGolden}}
	m.Services = []schema.Service{{Name: "store", Kind: schema.ServiceWeb, Env: []schema.EnvVar{{Name: "AF_CHOICE_COPIES", Value: "postgres-v1"}}}}
	status := &Result{URL: server.URL, Services: []provider.RunningService{{Name: "store", Kind: "web", Ready: true, URL: server.URL}}}
	o := orchestratorFor(t, root, m)
	var offset int
	drive := func(stage string, expected []string, want ...string) *TestReport {
		t.Helper()
		report, err := o.driveTasks(ctx, runnerJob{Runner: runner, BaseURL: server.URL, Artifacts: filepath.Join(root, "artifacts"),
			ChoiceService: choiceService(m, status), Decisions: &DecisionPath{Expected: expected}, Terminal: o.terminalDocs(nil), Surface: "terminal", WorkDir: root}, false)
		require.NoError(t, err)
		require.Len(t, report.Results, 1)
		body, err := json.Marshal(report)
		require.NoError(t, err)
		require.NotContains(t, string(body), "private-cart")
		require.NotContains(t, string(body), "private-read-error")
		result := report.Results[0]
		require.Equal(t, want, result.ControlVerdicts, result.Outcome.Detail)
		mu.Lock()
		defer mu.Unlock()
		t.Logf("%s: %v; %d events; %s; committed rows %v", stage, result.ControlVerdicts, len(report.PathEvents), result.Outcome.Detail, saved[offset:])
		offset = len(saved)
		return report
	}
	bad := drive("wrong", nil, "pass", "fail")
	require.Equal(t, 1, bad.Failed)
	require.Contains(t, bad.Results[0].Outcome.Detail, "Delivery")
	require.Len(t, bad.PathEvents, 9)
	again := drive("wrong replay", bad.PathEvents, "pass", "fail")
	require.Equal(t, 1, again.Failed)
	require.Equal(t, bad.PathEvents, again.PathEvents)
	repaired.Store(true)
	drift := drive("repair against wrong replay", bad.PathEvents, "pass", "blocked")
	require.Equal(t, 1, drift.Blocked)
	require.Equal(t, bad.PathEvents[:7], drift.PathEvents[:7])
	require.NotEqual(t, bad.PathEvents[7], drift.PathEvents[7])
	fixed := drive("repair", nil, "pass", "pass")
	require.Equal(t, 1, fixed.Passed)
	require.Equal(t, bad.PathEvents[:7], fixed.PathEvents[:7])
	require.NotEqual(t, bad.PathEvents[7], fixed.PathEvents[7])
	t.Logf("Both choices returned Order confirmed. First changed event: 8 (Delivery database result).")
	require.Equal(t, fixed.PathEvents, drive("repair replay", fixed.PathEvents, "pass", "pass").PathEvents)
	unreadable.Store(true)
	require.Equal(t, 1, drive("unreadable", nil, "blocked").Blocked)
	chaosInvExec(t, url, "ALTER DATABASE af_choice_seed RENAME TO offline_seed")
	require.Equal(t, 1, drive("missing seed", nil, "blocked").Blocked)
	chaosInvExec(t, url, "ALTER DATABASE offline_seed RENAME TO af_choice_seed")
	m.Services[0].Env[0].Value = "local-v1"
	require.Empty(t, choiceService(m, status))
	m.Services[0].Env[0].Value = "postgres-v1"
	m.Datastores[0].SourceURLEnv = "UNSUPPORTED_SOURCE"
	require.Empty(t, choiceService(m, status))
	require.Equal(t, 1, drive("unsupported source", nil, "blocked").Blocked)

	mu.Lock()
	defer mu.Unlock()
	require.Len(t, names, 11)
	seen := map[string]bool{}
	for i, name := range names {
		require.False(t, seen[name])
		seen[name] = true
		require.Equal(t, "private-cart", starts[i])
	}
	const pickup, delivery = "Pickup,private-cart", "Delivery,private-cart"
	require.Equal(t, []string{pickup, pickup, pickup, pickup, pickup, delivery, pickup, delivery, pickup, delivery, pickup}, saved)
	db, err = pgx.ConnectConfig(ctx, seed)
	require.NoError(t, err)
	defer db.Close(ctx)
	var original string
	require.NoError(t, db.QueryRow(ctx, read).Scan(&original))
	require.Equal(t, "private-cart", original)
	var remaining int
	require.NoError(t, db.QueryRow(ctx, "SELECT count(*) FROM pg_database WHERE datname LIKE 'af_choice_%' AND datname <> 'af_choice_seed'").Scan(&remaining))
	require.Zero(t, remaining)
	t.Logf("%d distinct databases; starts %v; original %s; copies remaining %d", len(seen), starts, original, remaining)
}

func TestChoicePostgresRequiresOneDisposableService(t *testing.T) {
	const url = "http://127.0.0.1:45678"
	m := &schema.Manifest{
		Database:   &schema.Database{Provider: schema.DBDocker},
		Datastores: []schema.Datastore{{Name: schema.PrimaryDatastore, Engine: "postgres", Provider: string(schema.DBDocker), Stance: schema.StanceGolden}},
		Services:   []schema.Service{{Name: "store", Kind: schema.ServiceWeb, Env: []schema.EnvVar{{Name: "AF_CHOICE_COPIES", Value: "postgres-v1"}}}},
	}
	status := &Result{URL: url, Services: []provider.RunningService{{Name: "store", Kind: "web", Ready: true, URL: url}}}
	require.Equal(t, "postgres-v1", choiceService(m, status))
	status.Services[0].Instances = 2
	require.Empty(t, choiceService(m, status))
	status.Services[0].Instances = 1
	m.Database.SourceURLEnv = "SHARED_SOURCE"
	require.Empty(t, choiceService(m, status))
	m.Database.SourceURLEnv = ""
	m.Services[0].Env = nil
	require.Empty(t, choiceService(m, status))
	m.Services[0].Env = []schema.EnvVar{{Name: "AF_CHOICE_COPIES", Value: "postgres-v1"}}
	m.Services = append(m.Services, schema.Service{Name: "worker"})
	require.Empty(t, choiceService(m, status))
}

package cli

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/invariant"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func checkoutSource(t *testing.T, root string) (string, error) {
	t.Helper()
	head := gitOut(t, root, "rev-parse", "HEAD")
	changes := gitOut(t, root, "status", "--porcelain", "--untracked-files=normal", "--",
		"examples/checkout", "engine", "go.work", "runner", "console/lib", "web/apps/api/src/github")
	if changes != "" {
		return "", fmt.Errorf("the checkout demo has uncommitted changes. Commit them or run from a clean checkout so the report names the code you tested:\n%s", changes)
	}
	return head, nil
}

func TestCheckoutSource(t *testing.T) {
	dir := checkEnv(t, &bytes.Buffer{}).WorkDir
	head, err := checkoutSource(t, dir)
	require.NoError(t, err)
	require.Equal(t, gitOut(t, dir, "rev-parse", "HEAD"), head)
	path := filepath.Join(dir, "examples", "checkout", "checks.yaml")
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0700))
	require.NoError(t, os.WriteFile(path, []byte("new"), 0600))
	_, err = checkoutSource(t, dir)
	require.ErrorContains(t, err, "uncommitted changes")
	gitOut(t, dir, "add", "examples/checkout")
	_, err = checkoutSource(t, dir)
	require.ErrorContains(t, err, "uncommitted changes")
	gitOut(t, dir, "commit", "-qm", "demo")
	require.NoError(t, os.WriteFile(path, []byte("edit"), 0600))
	_, err = checkoutSource(t, dir)
	require.ErrorContains(t, err, "uncommitted changes")
}

// TestCheckoutDemo uses the CLI's test provider for infrastructure, Chromium
// instead of a model, and a fresh Postgres database behind each checkout.
func TestCheckoutDemo(t *testing.T) {
	url := os.Getenv("AF_CHECKOUT_DB")
	if url == "" {
		t.Skip("run sh examples/checkout/run.sh")
	}
	source, err := checkoutSource(t, "../../..")
	require.NoError(t, err)
	require.Equal(t, source, os.Getenv("AF_CHECKOUT_COMMIT"), "the demo revision changed before the run")
	admin, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer func() { _ = admin.Close(context.Background()) }()
	setup, err := os.ReadFile("../../../examples/checkout/checks.yaml")
	require.NoError(t, err)
	for _, scenario := range []string{"correct", "duplicate", "migration", "cancelled", "page-failed", "database-unavailable"} {
		t.Run(scenario, func(t *testing.T) {
			attempts := 5
			if scenario == "page-failed" || scenario == "database-unavailable" || os.Getenv("AF_CHECKOUT_MANUAL") == "1" {
				attempts = 1
			}
			for n := 1; n <= attempts; n++ {
				t.Run(fmt.Sprint(n), func(t *testing.T) {
					runCheckout(t, admin, setup, scenario, n)
				})
			}
		})
	}
}

func runCheckout(t *testing.T, admin *pgx.Conn, setup []byte, scenario string, n int) {
	f := newFakeCopy()
	require.NoError(t, yaml.Unmarshal(setup, f.m))
	w := f.m.Workflows[0]
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	switch scenario {
	// Two additional saved reports exercise the other combinations without a copy.
	case "page-failed":
		f.results = []env.WorkflowResult{{Workflow: w.Name}}
		f.results[0].Outcome.Verdict = report.VerdictFail
		f.results[0].Outcome.Detail = "The confirmation did not appear."
		f.asked.Invariants = []env.InvariantResult{{Name: f.m.Invariants[0].Name, Held: true}}
	case "database-unavailable":
		f.results = []env.WorkflowResult{passing(w.Name)}
		f.asked.Invariants = []env.InvariantResult{{Name: f.m.Invariants[0].Name, Error: "The database stopped answering.", OwnError: true}}
	default:
		checkoutCopy(t, admin, f, scenario, cancel)
	}
	dir := filepath.Join(os.Getenv("AF_CHECKOUT_REPORTS"), fmt.Sprintf("%s-%d", scenario, n))
	require.NoError(t, os.Mkdir(dir, 0700))
	var term bytes.Buffer
	e := checkEnv(t, &term)
	// The change checks read the isolated project's Git history. The report
	// identifies the source checkout that supplied the demo, not this fixture.
	f.commit = gitOut(t, e.WorkDir, "rev-parse", "HEAD")
	e.Getenv = func(k string) string {
		switch k {
		case "GITHUB_ACTIONS":
			return "true"
		case "GITHUB_SHA":
			return os.Getenv("AF_CHECKOUT_COMMIT")
		}
		return ""
	}
	plan := checkPlan{App: true, Only: []string{w.Name}}
	if scenario == "migration" {
		plan.Only = nil
	}
	out := runChangeCheck(ctx, e, f, f.m, checkOptions{
		command: "af ci", plan: plan, throwaway: true, fresh: true, oneAtATime: true,
		report: func(r report.Run) {
			// The test provider has no permanent address or route inventory.
			r.URL, r.Coverage = "", nil
			r.ReplayCommand = "sh examples/checkout/run.sh " + scenario
			if scenario == "duplicate" {
				require.Len(t, r.Invariants, 1)
				require.Equal(t, [][]string{{"2"}}, r.Invariants[0].Rows)
				r.Invariants = []report.Invariant{r.Invariants[0]}
				r.ReplaySummary = r.Invariants[0].Note
				r.Invariants[0].Note = "The query returned one summary row for checkout 42. It counted 2 saved orders for that checkout. " +
					"Run the demo from the antifailure/antifailure repository root with Docker running, Go 1.26 and Node 24 installed. " +
					"To click yourself, run sh examples/checkout/run.sh manual and open the printed link. PASS means the test caught the bug, not that checkout works."
			}
			writeReport(e, r, filepath.Join(dir, "report.md"), filepath.Join(dir, "report.json"))
		},
	})
	require.NoError(t, os.WriteFile(filepath.Join(dir, "terminal.txt"), term.Bytes(), 0600))
	require.True(t, f.didIt("down"))
	switch scenario {
	case "correct":
		require.NoError(t, ciEnd(e, out))
		require.Equal(t, "ready", out.Run.Conclusion.Answer)
	case "duplicate":
		require.Error(t, ciEnd(e, out))
		require.Contains(t, term.String(), "Not ready to merge\n\nCheckout showed success, but the database saved 2 orders instead of one.")
		require.Contains(t, term.String(), "one summary row for checkout 42")
		require.NotContains(t, term.String(), "The query returned 1 row.")
		require.Contains(t, term.String(), "sh examples/checkout/run.sh duplicate")
		require.NotContains(t, term.String(), "`af ci`")
		require.NotContains(t, term.String(), "127.0.0.1:1")
		require.Equal(t, "not_ready", out.Run.Conclusion.Answer)
		require.Equal(t, report.VerdictPass, out.Run.Workflows[0].Verdict)
		require.Equal(t, [][]string{{"2"}}, out.Run.Invariants[0].Rows)
	case "migration":
		require.True(t, out.failedMigration, term.String())
		require.Equal(t, "not_ready", out.Run.Conclusion.Answer)
		require.NotContains(t, strings.Join(out.Run.Notes, "\n"), "cloud setup files did not finish")
		require.Contains(t, term.String(), "database change stopped")
	case "cancelled":
		require.ErrorIs(t, out.stopped, context.Canceled)
	}
	if scenario == "duplicate" {
		t.Log(out.Run.Invariants[0].Note)
	}
	t.Logf("%s: %s", scenario, out.Run.Conclusion.Answer)
}

func checkoutCopy(t *testing.T, admin *pgx.Conn, f *fakeCopy, scenario string, cancel context.CancelFunc) {
	ctx := t.Context()
	name := fmt.Sprintf("checkout_%d", time.Now().UnixNano())
	_, err := admin.Exec(ctx, "CREATE DATABASE "+name)
	require.NoError(t, err)
	cfg := admin.Config().Copy()
	cfg.Database = name
	f.stopping = func() {
		_, err := admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		require.NoError(t, err)
		t.Log("Removed", name)
	}
	t.Cleanup(func() {
		if !f.didIt("down") {
			f.stopping()
		}
	})
	db, err := pgx.ConnectConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close(context.Background()) })
	_, err = db.Exec(ctx, "CREATE TABLE orders (checkout_id int, region text); INSERT INTO orders VALUES (1)")
	require.NoError(t, err)
	switch scenario {
	case "migration":
		_, err = db.Exec(ctx, "ALTER TABLE orders ALTER COLUMN region SET NOT NULL")
		var pg *pgconn.PgError
		require.ErrorAs(t, err, &pg)
		require.Equal(t, "23502", pg.Code)
		f.m.Services[0].Migrate = "sh migrate.sh"
		f.failedStart = &env.Result{Golden: "gv_test", NewDatabase: true, Made: true}
		f.upErr = aferrors.Coded(aferrors.AFRUN005, "service", "web migration", "code", "1\nERROR: "+pg.Message)
		f.migrationBase = env.MigrationBase{Golden: "gv_test", Columns: []masking.Assignment{{Table: masking.Table{Schema: "public", Name: "orders"}, Column: masking.ColumnInfo{Name: "region"}, Transform: "preserve"}}}
	case "cancelled":
		f.during = cancel
	default:
		w := f.m.Workflows[0]
		placed := make(chan struct{}, 1)
		server := httptest.NewServer(http.HandlerFunc(func(res http.ResponseWriter, r *http.Request) {
			if r.URL.Path != w.StartPath {
				http.NotFound(res, r)
				return
			}
			res.Header().Set("Content-Type", "text/html")
			if r.Method == http.MethodGet {
				_, _ = fmt.Fprint(res, `<form method="post"><button>Place order</button></form>`)
				return
			}
			sql := "INSERT INTO orders VALUES (42)"
			if scenario == "duplicate" {
				sql += ",(42)"
			}
			if _, err := db.Exec(r.Context(), sql); err != nil {
				http.Error(res, "Order failed", 500)
				return
			}
			_, _ = fmt.Fprint(res, "<p>Order confirmed</p>")
			select {
			case placed <- struct{}{}:
			default:
			}
		}))
		t.Cleanup(server.Close)
		f.during = func() {
			if os.Getenv("AF_CHECKOUT_MANUAL") == "1" {
				t.Logf("Open %s%s and click Place order once within 3 minutes.", server.URL, w.StartPath)
				select {
				case <-placed:
					server.Close()
				case <-time.After(3 * time.Minute):
					t.Fatal("No order was placed within 3 minutes.")
				}
			} else {
				cmd := exec.CommandContext(ctx, "node", "../../../runner/scripts/checkout.mjs", server.URL, w.StartPath, w.Expect[0])
				output, err := cmd.CombinedOutput()
				require.NoError(t, err, string(output))
			}
			result := passing(w.Name)
			result.Steps = []string{"Open /checkout and press Place order once.", "The page showed Order confirmed."}
			f.results = []env.WorkflowResult{result}
			red := redact.New()
			summary := invariant.Run(ctx, db, f.m.Invariants, invariant.Options{Redact: red})
			f.asked.Invariants = env.InvariantResults(summary, red)
			rule := &f.asked.Invariants[0]
			if rule.Violated() {
				require.Len(t, rule.Rows, 1)
				rule.Note = fmt.Sprintf("Checkout showed success, but the database saved %s orders instead of one.", rule.Rows[0][0])
			}
		}
	}
}

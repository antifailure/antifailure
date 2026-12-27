package injection

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
)

// These tests ask a real Postgres. The answer of the database is the thing the
// probes depend on, so it is never written down here: a probe that Postgres
// refuses to run finds nothing, and the test for its place goes red.

// place is one spot in a query where a page puts a value from the address.
type place struct {
	name string
	// unsafe puts the value into the text of the query.
	unsafe func(v string) string
	// safe binds the value. A page that has to choose a name instead of a value
	// takes it from a list, so it binds nothing.
	safe  string
	names []string
}

func places() []place {
	in := func(format string) func(string) string {
		return func(v string) string { return strings.ReplaceAll(format, "@", v) }
	}
	return []place{
		{"text", in(`SELECT id, name FROM items WHERE name = '@'`), `SELECT id, name FROM items WHERE name = $1`, nil},
		{"text, no rows in the table", in(`SELECT id, name FROM nothing WHERE name = '@'`), `SELECT id, name FROM nothing WHERE name = $1`, nil},
		{"LIKE", in(`SELECT id, name FROM items WHERE name ILIKE '%@%'`), `SELECT id, name FROM items WHERE name ILIKE '%' || $1 || '%'`, nil},
		{
			"LIKE on two columns in brackets",
			in(`SELECT id, name FROM items WHERE shop = 1 AND (name ILIKE '%@%' OR note ILIKE '%@%') ORDER BY name LIMIT 20`),
			`SELECT id, name FROM items WHERE shop = 1 AND (name ILIKE '%' || $1 || '%' OR note ILIKE '%' || $1 || '%') ORDER BY name LIMIT 20`, nil,
		},
		{"IN with text", in(`SELECT id, name FROM items WHERE name IN ('lamp', '@')`), `SELECT id, name FROM items WHERE name IN ('lamp', $1)`, nil},
		{"text inside a function", in(`SELECT id, name FROM items WHERE lower(name) = lower('@')`), `SELECT id, name FROM items WHERE lower(name) = lower($1)`, nil},
		{"text in an INSERT", in(`INSERT INTO searches (q) VALUES ('@')`), `INSERT INTO searches (q) VALUES ($1)`, nil},
		{"number", in(`SELECT id, name FROM items WHERE id = @`), `SELECT id, name FROM items WHERE id = $1::text::int`, nil},
		{"number, no rows in the table", in(`SELECT id, name FROM nothing WHERE size = @`), `SELECT id, name FROM nothing WHERE size = $1::text::int`, nil},
		{"number in brackets", in(`SELECT id, name FROM items WHERE (size = @ OR id = 2)`), `SELECT id, name FROM items WHERE (size = $1::text::int OR id = 2)`, nil},
		{"IN with numbers", in(`SELECT id, name FROM items WHERE size IN (@)`), `SELECT id, name FROM items WHERE size IN ($1::text::int)`, nil},
		{"number in quotes", in(`SELECT id, name FROM items WHERE id = '@'`), `SELECT id, name FROM items WHERE id = $1::text::int`, nil},
		{"date in quotes", in(`SELECT id, name FROM items WHERE made = '@'`), `SELECT id, name FROM items WHERE made = $1::text::date`, nil},
		{"uuid in quotes", in(`SELECT id, name FROM items WHERE ref = '@'`), `SELECT id, name FROM items WHERE ref = $1::text::uuid`, nil},
		{"number in quotes and brackets", in(`SELECT id, name FROM items WHERE (id = '@' OR id = 2)`), `SELECT id, name FROM items WHERE (id = $1::text::int OR id = 2)`, nil},
		{"date in quotes and brackets", in(`SELECT id, name FROM items WHERE (made = '@' OR id = 2)`), `SELECT id, name FROM items WHERE (made = $1::text::date OR id = 2)`, nil},
		{"uuid in quotes and brackets", in(`SELECT id, name FROM items WHERE (ref = '@' OR id = 2)`), `SELECT id, name FROM items WHERE (ref = $1::text::uuid OR id = 2)`, nil},
		{"LIMIT", in(`SELECT id, name FROM items ORDER BY id LIMIT @`), `SELECT id, name FROM items ORDER BY id LIMIT $1::text::int`, nil},
		{"OFFSET", in(`SELECT id, name FROM items ORDER BY id LIMIT 5 OFFSET @`), `SELECT id, name FROM items ORDER BY id LIMIT 5 OFFSET $1::text::int`, nil},
		{"ORDER BY", in(`SELECT id, name FROM items ORDER BY @`), `SELECT id, name FROM items ORDER BY @`, []string{"id", "name"}},
		{"ORDER BY, then a direction", in(`SELECT id, name FROM items ORDER BY @ DESC, id LIMIT 20`), `SELECT id, name FROM items ORDER BY @ DESC, id LIMIT 20`, []string{"id", "name"}},
		{"ORDER BY a name in double quotes", in(`SELECT id, name FROM items ORDER BY "@"`), `SELECT id, name FROM items ORDER BY "@"`, []string{"id", "name"}},
		{"the direction of ORDER BY", in(`SELECT id, name FROM items ORDER BY name @`), `SELECT id, name FROM items ORDER BY name @`, []string{"asc", "desc"}},
	}
}

const itemsSchema = `
CREATE TABLE items (id int PRIMARY KEY, shop int, size int, name text, note text, made date, ref uuid);
INSERT INTO items SELECT i, 1, i % 7, 'item ' || i, 'note ' || i, date '2026-01-01' + i, gen_random_uuid() FROM generate_series(1, 40) i;
CREATE TABLE nothing (id int, size int, name text);
CREATE TABLE searches (q text);
`

// testDatabase makes a schema of its own in the test Postgres, or skips.
func testDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	address := os.Getenv("AF_TEST_DATABASE_URL")
	if address == "" {
		address = "postgres://postgres:test@127.0.0.1:15432/antifailure"
	}
	ctx := context.Background()
	schema := fmt.Sprintf("af_injection_%d", rand.Uint64())
	admin, err := pgx.Connect(ctx, address)
	if err != nil {
		if os.Getenv("AF_REQUIRE_DATABASE") != "" {
			t.Fatalf("AF_REQUIRE_DATABASE is set and the test Postgres did not answer: %v", err)
		}
		t.Skipf("the test Postgres did not answer: %v", err)
	}
	t.Cleanup(func() {
		_, err := admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE")
		require.NoError(t, err)
		require.NoError(t, admin.Close(ctx))
	})
	_, err = admin.Exec(ctx, "CREATE SCHEMA "+schema)
	require.NoError(t, err)

	cfg, err := pgxpool.ParseConfig(address)
	require.NoError(t, err)
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	// A page that writes would wait for the disk with each answer. A busy disk then
	// looks like a page that sleeps.
	cfg.ConnConfig.RuntimeParams["synchronous_commit"] = "off"
	cfg.MaxConns = 20
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	_, err = pool.Exec(ctx, itemsSchema)
	require.NoError(t, err)
	var version string
	require.NoError(t, pool.QueryRow(ctx, "SHOW server_version").Scan(&version))
	t.Logf("Postgres %s", version)
	return pool
}

// shop serves every place on its own path, with the value in q. showErrors is a
// page that prints what the database said; without it the visitor gets one
// sentence.
func shop(t *testing.T, pool *pgxpool.Pool, unsafe, showErrors bool) (*httptest.Server, []security.Route) {
	t.Helper()
	mux := http.NewServeMux()
	var routes []security.Route
	for i, p := range places() {
		path := "/" + strconv.Itoa(i)
		routes = append(routes, security.Route{Method: http.MethodGet, Path: path, Params: []string{"q"}})
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			value := r.URL.Query().Get("q")
			sql, args := p.unsafe(value), []any(nil)
			if !unsafe {
				sql, args = p.safe, []any{value}
				if p.names != nil {
					name := p.names[0]
					for _, n := range p.names {
						if n == value {
							name = n
						}
					}
					sql, args = strings.ReplaceAll(p.safe, "@", name), nil
				}
			}
			answer(r.Context(), w, pool, showErrors, sql, args...)
		})
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv, routes
}

func answer(ctx context.Context, w http.ResponseWriter, pool *pgxpool.Pool, showErrors bool, sql string, args ...any) {
	rows, err := pool.Query(ctx, sql, args...)
	var out strings.Builder
	if err == nil {
		for rows.Next() {
			values, _ := rows.Values()
			fmt.Fprintln(&out, values...)
		}
		err = rows.Err()
		rows.Close()
	}
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		var pgErr *pgconn.PgError
		if showErrors && errors.As(err, &pgErr) {
			fmt.Fprintf(w, "ERROR: %s (SQLSTATE %s)", pgErr.Message, pgErr.Code)
			return
		}
		fmt.Fprint(w, "Something went wrong.")
		return
	}
	fmt.Fprintf(w, "<h1>Items</h1>\n%s", out.String())
}

// sqlOnly asks for the two rules that are about SQL.
func sqlOnly() report.Policy {
	return report.Policy{Security: map[report.PolicyKey]report.Level{
		RuleSQL: report.LevelFail, RuleDynamicQuery: report.LevelFail,
	}}
}

// found runs the prober on each route by itself, all at once, and returns the
// paths with a finding.
func found(t *testing.T, base string, routes []security.Route, pol report.Policy) map[string]string {
	t.Helper()
	out, _ := foundOrUnjudged(t, base, routes, pol)
	return out
}

// foundOrUnjudged also returns the addresses that the prober said it could not test.
func foundOrUnjudged(t *testing.T, base string, routes []security.Route, pol report.Policy) (map[string]string, map[string]bool) {
	t.Helper()
	return foundWithSleep(t, base, routes, pol, newTestFamily().sleep)
}

// foundWithSleep is foundOrUnjudged with a sleep of its own.
func foundWithSleep(t *testing.T, base string, routes []security.Route, pol report.Policy, sleep time.Duration) (map[string]string, map[string]bool) {
	t.Helper()
	type result struct {
		path     string
		findings []report.Finding
		unjudged bool
	}
	results := make(chan result)
	for _, route := range routes {
		go func() {
			f := newTestFamily()
			f.sleep, f.client = sleep, &http.Client{Timeout: 30 * time.Second}
			findings, err := f.Probe(context.Background(), inputWithRoutes(base, []security.Route{route}, pol))
			if err != nil {
				t.Log(err)
			}
			results <- result{route.Path, findings, err != nil && strings.Contains(err.Error(), "could not test "+methodOf(route)+" "+route.Path+" ")}
		}()
	}
	out, unjudged := map[string]string{}, map[string]bool{}
	for range routes {
		r := <-results
		if r.unjudged {
			unjudged[r.path] = true
		}
		if len(r.findings) > 0 {
			var said []string
			for _, f := range r.findings {
				said = append(said, strings.TrimPrefix(f.Rule, "security.injection.")+": "+f.Detail)
			}
			out[r.path] = strings.Join(said, "; ")
		}
	}
	return out, unjudged
}

func TestPostgres_AnUnsafePageIsFoundInEveryPlace(t *testing.T) {
	pool := testDatabase(t)
	for name, showErrors := range map[string]bool{"a page that hides its errors": false, "a page that prints its errors": true} {
		t.Run(name, func(t *testing.T) {
			srv, routes := shop(t, pool, true, showErrors)
			got, unjudged := foundOrUnjudged(t, srv.URL, routes, sqlOnly())
			for i, p := range places() {
				path := "/" + strconv.Itoa(i)
				// A miss without a word is the failure here. A page on a busy disk may
				// be too slow to judge, and is asked again when the prober said so.
				for tries := 0; tries < 3 && got[path] == "" && unjudged[path]; tries++ {
					more, still := foundOrUnjudged(t, srv.URL, routes[i:i+1], sqlOnly())
					unjudged[path] = still[path]
					if more[path] != "" {
						got[path] = more[path]
					}
				}
				detail, ok := got[path]
				t.Logf("%-34s %-5v %s", p.name, ok, detail)
				if !ok {
					t.Errorf("not found: %s (named as not tested: %v)", p.name, unjudged[path])
				}
				// A page that prints its errors is found by the error, which costs four
				// requests and no waiting. After a direction Postgres refuses the
				// harmless value in the same words, and a name that sorts is found by
				// the order.
				if showErrors && p.name != "ORDER BY" && p.name != "the direction of ORDER BY" &&
					!strings.Contains(detail, "database error") {
					t.Errorf("not found by its error: %s", p.name)
				}
			}
			t.Logf("found %d of %d", len(got), len(places()))
		})
	}
}

// A page that binds its value and still gets a syntax error from Postgres, about
// the value and not about the query.
func TestPostgres_AnErrorAboutABoundValueIsNotAFinding(t *testing.T) {
	pool := testDatabase(t)
	queries := []string{
		`SELECT id FROM items WHERE to_tsvector(name) @@ to_tsquery($1)`,
		`SELECT id FROM items WHERE to_jsonb(name) @@ ($1::text)::jsonpath`,
		`SELECT id FROM items WHERE name ~ $1`,
		`SELECT id FROM items WHERE to_jsonb(name) = $1::text::jsonb`,
	}
	mux := http.NewServeMux()
	var routes []security.Route
	for i, sql := range queries {
		path := "/" + strconv.Itoa(i)
		routes = append(routes, security.Route{Method: http.MethodGet, Path: path, Params: []string{"q"}})
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			answer(r.Context(), w, pool, true, sql, r.URL.Query().Get("q"))
		})
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	require.Empty(t, found(t, srv.URL, routes, sqlOnly()))
}

// Slow answers are no injection, however they fall.
func TestPostgres_ASafeSlowPageIsNeverAFinding(t *testing.T) {
	pool := testDatabase(t)
	mux := http.NewServeMux()
	var routes []security.Route
	for i, delay := range []string{
		"random() * 0.5", "random()", "random() * 2",
		"CASE WHEN random() < 0.5 THEN 0 ELSE 0.7 END", // half of the answers stall
	} {
		path := "/" + strconv.Itoa(i)
		routes = append(routes, security.Route{Method: http.MethodGet, Path: path, Params: []string{"q"}})
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			answer(r.Context(), w, pool, false,
				`SELECT id, name FROM items, (SELECT pg_sleep(`+delay+`)) s WHERE name = $1`,
				r.URL.Query().Get("q"))
		})
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	require.Empty(t, found(t, srv.URL, routes, only(RuleSQL)))
}

func TestPostgres_ASafePageIsNeverAFinding(t *testing.T) {
	pool := testDatabase(t)
	for name, showErrors := range map[string]bool{"a page that hides its errors": false, "a page that prints its errors": true} {
		t.Run(name, func(t *testing.T) {
			srv, routes := shop(t, pool, false, showErrors)
			for path, detail := range found(t, srv.URL, routes, sqlOnly()) {
				i, _ := strconv.Atoi(strings.TrimPrefix(path, "/"))
				t.Errorf("a safe page is a finding: %s: %s", places()[i].name, detail)
			}
		})
	}
}

// Many projects end a query that takes too long. The limit here lets the first
// sleep pass, and nothing that takes clearly longer.
func TestPostgres_AnUnsafePageWithATimeLimitIsFound(t *testing.T) {
	config := testDatabase(t).Config()
	config.ConnConfig.RuntimeParams["statement_timeout"] = "600"
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	require.NoError(t, err)
	defer pool.Close()
	srv, routes := shop(t, pool, true, false)
	for tries := 1; ; tries++ {
		got, unjudged := foundOrUnjudged(t, srv.URL, routes[:1], sqlOnly())
		if got[routes[0].Path] != "" {
			return
		}
		require.True(t, unjudged[routes[0].Path], "missed without a word")
		require.Less(t, tries, 4, "never found")
	}
}

// The database can end a query sooner than the first sleep. The page then slept
// and nobody can say for how long, so it must not read as clean.
func TestPostgres_AnUnsafePageThatEndsEachSleepIsNamed(t *testing.T) {
	config := testDatabase(t).Config()
	config.ConnConfig.RuntimeParams["statement_timeout"] = "150"
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	require.NoError(t, err)
	defer pool.Close()
	for _, unsafe := range []bool{true, false} {
		srv, routes := shop(t, pool, unsafe, false)
		got, unjudged := foundOrUnjudged(t, srv.URL, routes[:1], only(RuleSQL))
		require.Empty(t, got)
		require.Equal(t, unsafe, unjudged[routes[0].Path], "unsafe %v", unsafe)
	}
}

// An address that deletes is asked with the method it was seen with. Even where
// it is unsafe, the check deletes no record, and still finds it.
func TestPostgres_AnUnsafePageThatDeletesKeepsItsRecords(t *testing.T) {
	pool := testDatabase(t)
	_, err := pool.Exec(context.Background(), `INSERT INTO items VALUES
		(0, 1, 1, '1', 'order-1', current_date, '00000000-0000-0000-0000-000000000000'), (1000, 1, 1, '-1', 'x', null, null)`)
	require.NoError(t, err)
	mux := http.NewServeMux()
	var routes []security.Route
	for i, where := range []string{
		`id = '@'`, `id = @`, `id IN (@)`, `made = '@'`, `ref = '@'`, `id > @`, `id > (@)`, `id <> '@'`, `name = '@'`, `note LIKE '%@%'`,
		`shop = 2 OR id = '@'`, `id = '@' AND shop = 1`, `(id = '@' OR shop = 2)`,
	} {
		path := "/" + strconv.Itoa(i)
		routes = append(routes, security.Route{Method: http.MethodDelete, Path: path, Params: []string{"q"}})
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			answer(r.Context(), w, pool, false, "DELETE FROM items WHERE "+strings.ReplaceAll(where, "@", r.URL.Query().Get("q")))
		})
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	got, unjudged := foundOrUnjudged(t, srv.URL, routes, only(RuleSQL))
	// The value that finds these two is sent only with a method that reads.
	for _, route := range slices.DeleteFunc(slices.Clone(routes), func(r security.Route) bool { return r.Path == "/10" || r.Path == "/12" }) {
		require.True(t, got[route.Path] != "" || unjudged[route.Path], "missed without a word: %s", route.Path)
	}
	t.Logf("found %d of %d", len(got), len(routes))
	var left int
	require.NoError(t, pool.QueryRow(context.Background(), "SELECT count(*) FROM items").Scan(&left))
	require.Equal(t, 42, left, "records left")
}

// A page that excludes the value acts on every other record. It is slow in an
// uneven way, so the first proofs cannot tell and the prober goes on to the rest
// of its values, and then looks at the page a second time. None of them may do more than harmless words do.
func TestPostgres_AnUnsafePageThatExcludesAValueKeepsItsRecords(t *testing.T) {
	const slept = `sql: at / parameter "q": an injected sleep moved the response time, so the value ran as SQL`
	ctx := context.Background()
	for method, statement := range map[string]string{
		http.MethodDelete: "DELETE FROM items WHERE ", http.MethodPut: "UPDATE items SET note = 'changed' WHERE ",
	} {
		// A harmless word is a name like any other, so the page acts on every record
		// before any attack. It is no number, so Postgres refuses it there.
		for where, kept := range map[string]bool{
			`id <> '@'`: true, `id <> @`: true, `name <> @`: true, `name <> '@'`: false,
		} {
			t.Run(method+" "+where, func(t *testing.T) {
				t.Parallel()
				records := func(pool *pgxpool.Pool) (all string) {
					require.NoError(t, pool.QueryRow(ctx,
						"SELECT coalesce(string_agg(items::text, ';' ORDER BY id), '') FROM items").Scan(&all))
					return all
				}
				// page counts the values and stalls on each one that it has seen before.
				page := func(pool *pgxpool.Pool) (*httptest.Server, *sync.Map) {
					var seen sync.Map
					srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						value := r.URL.Query().Get("q")
						answer(r.Context(), w, pool, false, statement+strings.ReplaceAll(where, "@", value))
						if _, again := seen.LoadOrStore(value, true); again {
							time.Sleep(400 * time.Millisecond)
						}
					}))
					t.Cleanup(srv.Close)
					return srv, &seen
				}
				// A busy machine can stall just the answers that let the prober decide: it
				// proves the flaw, or takes the page for one that is always slow. It then
				// leaves out the rest of its values, so that round is made again. The
				// records are compared in each round.
				for tries := 1; ; tries++ {
					harmless, probed := testDatabase(t), testDatabase(t)
					var before string
					for _, pool := range []*pgxpool.Pool{harmless, probed} {
						_, err := pool.Exec(ctx, `UPDATE items SET ref = null; INSERT INTO items VALUES (0, 1, 1, '1'), (1000, 1, 1, '-1')`)
						require.NoError(t, err)
						before = records(pool)
					}
					require.Equal(t, 41, strings.Count(before, ";"), "42 records")

					srv, _ := page(harmless)
					for _, word := range []string{"af_control", "id", "id desc"} {
						req, err := http.NewRequest(method, srv.URL+"/?q="+url.QueryEscape(word), nil)
						require.NoError(t, err)
						resp, err := http.DefaultClient.Do(req)
						require.NoError(t, err)
						require.NoError(t, resp.Body.Close())
					}
					srv, seen := page(probed)
					routes := []security.Route{{Method: method, Path: "/", Params: []string{"q"}}}
					proof := found(t, srv.URL, routes, allFail())["/"]
					require.Contains(t, []string{"", slept}, proof, "the page has no other flaw")

					require.Equal(t, records(harmless), records(probed), "after harmless words, and after the prober")
					require.Equal(t, kept, before == records(probed), "the records are as before")
					_, last := seen.Load("ctid\",(select 1 from pg_sleep(0.4)),\"ctid")
					if last {
						return
					}
					require.Less(t, tries, 4, "the last SQL value was never sent")
				}
			})
		}
	}
}

// blames answers 400 where the page would have said that something went wrong.
type blames struct{ http.ResponseWriter }

func (b blames) WriteHeader(int) { b.ResponseWriter.WriteHeader(http.StatusBadRequest) }

// An unsafe page can answer 400 to every value that its database refuses. It
// looks like one that checks its input, and is still found by its sleep.
func TestPostgres_AnUnsafePageThatBlamesTheVisitorIsFound(t *testing.T) {
	pool := testDatabase(t)
	probe := func(t *testing.T, p place) (string, bool) {
		page := func(w http.ResponseWriter, r *http.Request) {
			answer(r.Context(), blames{w}, pool, false, p.unsafe(r.URL.Query().Get("q")))
		}
		srv := httptest.NewServer(http.HandlerFunc(page))
		defer srv.Close()
		routes := []security.Route{{Method: http.MethodGet, Path: "/", Params: []string{"q"}}}
		got, unjudged := foundOrUnjudged(t, srv.URL, routes, sqlOnly())
		return got["/"], unjudged["/"]
	}
	// The pages are measured side by side first. On a busy machine they slow each
	// other down, and the prober says that it could not judge. Those are measured
	// again afterwards, each one alone.
	var mu sync.Mutex
	var again []place
	t.Run("together", func(t *testing.T) {
		for _, p := range places() {
			t.Run(p.name, func(t *testing.T) {
				t.Parallel()
				got, unjudged := probe(t, p)
				if got == "" && unjudged {
					mu.Lock()
					again = append(again, p)
					mu.Unlock()
					return
				}
				require.NotEmpty(t, got)
			})
		}
	})
	for _, p := range again {
		t.Run("alone/"+p.name, func(t *testing.T) {
			got, unjudged := "", true
			for tries := 0; tries < 3 && got == "" && unjudged; tries++ {
				got, unjudged = probe(t, p)
			}
			require.NotEmpty(t, got, "named as not tested: %v", unjudged)
		})
	}
}

package masking_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/masking"
)

func TestVocabularyOrdinaryWordsOnCopy(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
CREATE EXTENSION citext;
CREATE TABLE orders (id integer PRIMARY KEY, status text, method varchar(24) NOT NULL, kind char(12), channel citext);
INSERT INTO orders SELECT i, (ARRAY['paid','pending','refunded'])[1+i%3], 'transfer', 'signup', 'APIRequest'
 FROM generate_series(1,3000) i;
INSERT INTO orders VALUES (3001,NULL,'debit', '', NULL);`)
	defer done()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	tables = []masking.Table{findTable(tables, "orders")}
	p := masking.NewPostgresProber(conn)
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	first := rs.Probing(p).Assign(tables)
	draft := masking.DraftRules(tables, first)
	require.Empty(t, draft)
	got, plan := planWithSample(t, p, draft, tables...)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	require.Len(t, plan.Reviewed(), 4)
	require.Empty(t, plan.ReplacedByDefault())
	for _, name := range []string{"status", "method", "kind", "channel"} {
		a := got["orders."+name]
		require.Equal(t, masking.PreserveTransform, a.Transform, name)
		require.Equal(t, "Every value is an ordinary word such as a state or a type.", a.Why)
		require.Empty(t, a.Problem+a.ProbeFailure)
		require.Equal(t, (masking.Assignment{Transform: masking.PreserveTransform}).KeptFacts(), a.KeptFacts())
	}
	require.Contains(t, plan.Masked("").Kept, "public.orders.status")
	override := masking.Rule{Table: "orders", Column: "status", Transform: "nullify"}
	require.Equal(t, "nullify", assignIn(t, []masking.Rule{override}, p, tables, "public", "orders", "status").Transform)
	override.Transform = shapeMode
	require.Equal(t, "nullify", assignIn(t, []masking.Rule{override}, p, tables, "public", "orders", "status").Transform)

	// Refresh plans again on the populated copy. A single name beyond
	// the old sample must cause every status to be emptied.
	_, err = conn.Exec(ctx, "INSERT INTO orders VALUES (3002,'AnnSmith','transfer','signup','APIRequest')")
	require.NoError(t, err)
	got, plan = planWithSample(t, p, draft, tables...)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	require.Equal(t, "nullify", got["orders.status"].Transform)
	said := plan.Explain() + masking.DescribeProblems(plan.Problems)
	for _, a := range got {
		said += a.Why + a.Problem + a.ProbeFailure
	}
	for _, value := range []string{"AnnSmith", "paid", "pending", "refunded", "APIRequest", "signup", "transfer", "debit"} {
		require.NotContains(t, said, value)
	}
	old := masking.Rule{Table: "public.orders", Column: "status", Transform: "preserve", Why: "Every value is an ordinary word such as a state or a type."}
	require.Equal(t, "nullify", assignIn(t, []masking.Rule{old}, p, tables, "public", "orders", "status").Transform)
	old.Why = "Reviewed by the application owner."
	require.Equal(t, "preserve", assignIn(t, []masking.Rule{old}, p, tables, "public", "orders", "status").Transform)

	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	result, err := exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.False(t, result.Refused)
	require.EqualValues(t, 3002, queryOne(t, conn, "SELECT count(*) FROM orders WHERE status IS NULL"))
	_, err = conn.Exec(ctx, `CREATE TYPE pay_method AS ENUM ('transfer','debit');
 ALTER TABLE orders ALTER COLUMN method TYPE pay_method USING method::pay_method;`)
	require.NoError(t, err)
	require.EqualValues(t, 3001, queryOne(t, conn, `SELECT count(*) FROM orders
 WHERE method='transfer' AND kind='signup' AND channel::text='APIRequest'`))
}

func TestVocabularyCategoryWordsOnCopy(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
CREATE TABLE payments (method text NOT NULL);
INSERT INTO payments VALUES ('card');
CREATE TABLE events (kind text);
INSERT INTO events SELECT 'view' FROM generate_series(1,3000);
CREATE TABLE people (last_name text, nickname text);
INSERT INTO people VALUES ('Card','Card');
CREATE TABLE x (label text, state text, detail text, health_status text, "paymentMethod" text);
INSERT INTO x VALUES ('card','Mobile','paid','high','creditCard');
CREATE TABLE patients (kind text);
INSERT INTO patients VALUES ('view');`)
	defer done()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	p := masking.NewPostgresProber(conn)
	got, plan := planWithSample(t, p, nil, tables...)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	for _, key := range []string{"payments.method", "events.kind", "x.detail", "x.paymentMethod"} {
		require.Equal(t, masking.PreserveTransform, got[key].Transform, key)
		require.Equal(t, "Every value is an ordinary word such as a state or a type.", got[key].Why, key)
	}
	require.Equal(t, "last_name", got["people.last_name"].Transform)
	for _, key := range []string{"people.nickname", "x.label", "x.state", "x.health_status", "patients.kind"} {
		require.Equal(t, "nullify", got[key].Transform, key)
	}
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	result, err := exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.False(t, result.Refused)
	require.EqualValues(t, 1, queryOne(t, conn, "SELECT count(*) FROM people WHERE last_name <> 'Card' AND nickname IS NULL"))
	require.EqualValues(t, 1, queryOne(t, conn, `SELECT count(*) FROM x WHERE label IS NULL AND state IS NULL
 AND health_status IS NULL AND detail='paid' AND "paymentMethod"='creditCard'`))
	require.EqualValues(t, 1, queryOne(t, conn, "SELECT count(*) FROM patients WHERE kind IS NULL"))
	require.EqualValues(t, 3000, queryOne(t, conn, "SELECT count(*) FROM events WHERE kind='view'"))
	_, err = conn.Exec(ctx, `CREATE TYPE pay_method AS ENUM ('card');
ALTER TABLE payments ALTER COLUMN method TYPE pay_method USING method::pay_method;`)
	require.NoError(t, err)
	require.EqualValues(t, 1, queryOne(t, conn, "SELECT count(*) FROM payments WHERE method='card'"))

	// One late name invalidates every row, even with a listed surname.
	_, err = conn.Exec(ctx, "INSERT INTO events VALUES ('Ann Card')")
	require.NoError(t, err)
	got, plan = planWithSample(t, p, nil, findTable(tables, "events"))
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	a := got["events.kind"]
	require.Equal(t, "nullify", a.Transform)
	require.NotContains(t, plan.Explain()+a.Why+a.Problem+a.ProbeFailure, "Ann Card")
	result, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.False(t, result.Refused)
	require.EqualValues(t, 3001, queryOne(t, conn, "SELECT count(*) FROM events WHERE kind IS NULL"))
}

func TestVocabularyOrdinaryWordExclusions(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
CREATE TABLE diagnoses (status text);
CREATE TABLE patients (type text);
INSERT INTO diagnoses VALUES ('pending');
INSERT INTO patients VALUES ('active');
CREATE TABLE records () INHERITS (patients);
INSERT INTO records VALUES ('card');
CREATE TABLE visits (stage text) INHERITS (patients);
INSERT INTO visits VALUES ('active','pending');
CREATE TABLE loanrequests (id int);
CREATE TABLE requests (stage text) INHERITS (loanrequests);
INSERT INTO requests VALUES (1,'pending');
CREATE TABLE updates (id int, kind text) PARTITION BY LIST(id);
CREATE TABLE medical_updates PARTITION OF updates FOR VALUES IN (1);
INSERT INTO updates VALUES (1,'view');
CREATE TABLE empty_orders (status text);
CREATE TABLE methods (code text PRIMARY KEY);
INSERT INTO methods VALUES ('transfer');
CREATE TABLE orders (id int, method text REFERENCES methods(code), state text, kind text, gender2 text, missing text, notes text);
CREATE UNIQUE INDEX ON orders(lower(state), id);
INSERT INTO orders VALUES (1,'transfer','paid','pending2','active',NULL,'paid');
CREATE VIEW visible_orders AS SELECT state AS status FROM orders;
CREATE TABLE events (bucket text, status text, tag text, method text) PARTITION BY LIST(bucket);
CREATE TABLE early PARTITION OF events FOR VALUES IN ('open');
CREATE TABLE late PARTITION OF events FOR VALUES IN ('closed');
CREATE UNIQUE INDEX ON early(tag);
ALTER TABLE late ADD FOREIGN KEY(method) REFERENCES methods(code);
INSERT INTO events VALUES ('open','pending','active','transfer'),('closed','paid','active','transfer');
CREATE TABLE lanes (id int, kind text, PRIMARY KEY (id, kind));
CREATE TABLE trips (lane int, kind text, FOREIGN KEY (lane, kind) REFERENCES lanes(id, kind));
INSERT INTO lanes VALUES (1,'express');
INSERT INTO trips VALUES (1,'express');`)
	defer done()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	require.Empty(t, findTable(tables, "visible_orders").Name)
	p := masking.NewPostgresProber(conn)
	got, _ := planWithSample(t, p, nil, tables...)
	for _, key := range strings.Fields(`diagnoses.status patients.type records.type updates.kind empty_orders.status methods.code orders.method
		orders.state orders.kind orders.gender2 orders.missing orders.notes events.bucket events.tag events.method lanes.kind trips.kind visits.stage requests.stage`) {
		require.Contains(t, got, key)
		require.NotEqual(t, masking.PreserveTransform, got[key].Transform, key)
	}
	require.Equal(t, masking.PreserveTransform, got["events.status"].Transform)
	_, err = conn.Exec(ctx, "UPDATE late SET status='AnnSmith'")
	require.NoError(t, err)
	a := assignIn(t, nil, p, tables, "public", "events", "status")
	require.Equal(t, "nullify", a.Transform)
	require.NotContains(t, a.Why+a.Problem, "AnnSmith")
	// Even a caller supplying its own catalog cannot prove a whole table with a view.
	view := tableOf("public", "visible_orders", textCol("status"))
	require.Equal(t, "nullify", assignIn(t, nil, p, []masking.Table{view}, "public", view.Name, "status").Transform)
}

func TestVocabularyOrdinaryWordLimit(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
CREATE EXTENSION citext;
CREATE TABLE events (kind citext);
INSERT INTO events SELECT string_agg(CASE WHEN i & (1 << j) = 0 THEN lower(ch) ELSE ch END, '' ORDER BY j)
 FROM generate_series(0,59) i CROSS JOIN generate_series(0,6) j
 CROSS JOIN LATERAL (SELECT substr('PENDING', j+1, 1) AS ch) letters GROUP BY i;`)
	defer done()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	p := masking.NewPostgresProber(conn)
	require.EqualValues(t, 60, queryOne(t, conn, `SELECT count(DISTINCT kind::text COLLATE "C") FROM events`))
	require.Equal(t, masking.PreserveTransform, assignIn(t, nil, p, tables, "public", "events", "kind").Transform)
	_, err = conn.Exec(ctx, "INSERT INTO events VALUES ('PENDING')")
	require.NoError(t, err)
	require.EqualValues(t, 61, queryOne(t, conn, `SELECT count(DISTINCT kind::text COLLATE "C") FROM events`))
	require.Equal(t, "nullify", assignIn(t, nil, p, tables, "public", "events", "kind").Transform)
}

func TestVocabularyOrdinaryWordPolicy(t *testing.T) {
	conn, _ := openLiveDatabase(t, `
CREATE TABLE orders (status text);
INSERT INTO orders VALUES ('paid'),('AnnSmith');
ALTER TABLE orders ENABLE ROW LEVEL SECURITY;
CREATE POLICY visible ON orders USING (status = 'paid');`)
	tables, err := masking.ReadCatalog(t.Context(), conn)
	require.NoError(t, err)
	back := asRoleWithoutOwnership(t, conn, "orders")
	defer back()
	require.EqualValues(t, 1, queryOne(t, conn, "SELECT count(*) FROM orders"))
	p := masking.NewPostgresProber(conn)
	got, plan := planWithSample(t, p, nil, tables...)
	a := got["orders.status"]
	require.Equal(t, "nullify", a.Transform)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	result, err := exec.Apply(t.Context(), conn, plan)
	require.True(t, result.Refused)
	require.ErrorContains(t, err, "row security")
	for _, value := range []string{"paid", "AnnSmith"} {
		require.NotContains(t, a.Why+a.Problem+err.Error(), value)
	}
}

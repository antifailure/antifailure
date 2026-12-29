package masking_test

import (
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/masking"
)

func TestVocabularyPrivacyOnCopy(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
CREATE TABLE customers (credit_tier text, "creditTier" text);
INSERT INTO customers SELECT v,v FROM unnest(ARRAY['low','medium','high']) v;
CREATE TABLE vitals AS SELECT credit_tier AS status FROM customers;
CREATE TABLE lab_tests AS TABLE vitals;
CREATE TABLE screenings AS SELECT status AS category FROM vitals;
CREATE TABLE "患者" AS TABLE vitals;
CREATE TABLE visas (status text);
INSERT INTO visas VALUES ('approved'),('pending'),('cleared'),('failed');
CREATE TABLE background_checks AS TABLE visas;
CREATE TABLE diabetes_program AS TABLE visas;
CREATE TABLE offenders (release_type text);
INSERT INTO offenders VALUES ('temporary'),('partial');
CREATE TABLE patients (id integer PRIMARY KEY);
INSERT INTO patients VALUES (1);
CREATE TABLE visits (patient_id integer REFERENCES patients, status text);
INSERT INTO visits SELECT 1,status FROM visas;
CREATE TABLE users (id integer PRIMARY KEY, payment_status text);
INSERT INTO users VALUES (1,'failed'),(2,'pending');
CREATE TABLE payments (user_id integer PRIMARY KEY REFERENCES users, status text);
INSERT INTO payments VALUES (1,'failed');
CREATE TABLE orders (user_id integer REFERENCES users, status text, payment_status text);
INSERT INTO orders VALUES (1,'paid','failed'),(1,'shipped','pending');
CREATE TABLE tickets (priority text, status text);
INSERT INTO tickets VALUES ('low','low'),('high','high');
CREATE TABLE "OrganizationBilling" (status text);
INSERT INTO "OrganizationBilling" VALUES ('paid');`)
	defer done()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	got, plan := planWithSample(t, masking.NewPostgresProber(conn), nil, tables...)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	for _, key := range strings.Fields(`customers.credit_tier customers.creditTier vitals.status lab_tests.status
		screenings.category 患者.status visas.status background_checks.status diabetes_program.status
		offenders.release_type visits.status users.payment_status payments.status tickets.status`) {
		require.Equal(t, "nullify", got[key].Transform, key)
	}
	for _, key := range strings.Fields("orders.status orders.payment_status tickets.priority OrganizationBilling.status") {
		require.Equal(t, masking.PreserveTransform, got[key].Transform, key)
	}
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	result, err := exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.False(t, result.Refused)
	require.EqualValues(t, 2, queryOne(t, conn, "SELECT count(*) FROM users WHERE payment_status IS NULL"))
	require.EqualValues(t, 2, queryOne(t, conn, "SELECT count(DISTINCT status) FROM orders WHERE status IN ('paid','shipped')"))
	require.EqualValues(t, 2, queryOne(t, conn, "SELECT count(DISTINCT priority) FROM tickets WHERE priority IN ('low','high') AND status IS NULL"))
	require.EqualValues(t, 1, queryOne(t, conn, `SELECT count(*) FROM "OrganizationBilling" WHERE status='paid'`))
}

func TestVocabularyColumnTimeoutOnCopy(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
CREATE TABLE orders (status text, email varchar(30));
INSERT INTO orders VALUES ('paid','a+t@b.test');
CREATE TABLE tickets (priority text);
INSERT INTO tickets VALUES ('low');`)
	defer done()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	locker, err := pgx.ConnectConfig(ctx, conn.Config())
	require.NoError(t, err)
	defer locker.Close(ctx)
	tx, err := locker.Begin(ctx)
	require.NoError(t, err)
	defer tx.Rollback(ctx)
	_, err = tx.Exec(ctx, "LOCK TABLE orders IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	p := masking.NewPostgresProberWithTimeout(conn, 100*time.Millisecond)
	got, plan := planWithSample(t, p, nil, tables...)
	const note = "The full column check timed out."
	require.Equal(t, "nullify", got["orders.status"].Transform)
	require.Contains(t, got["orders.status"].Why, note)
	require.Equal(t, "email", got["orders.email"].Transform)
	require.Contains(t, got["orders.email"].Why, note)
	require.Equal(t, masking.PreserveTransform, got["tickets.priority"].Transform)
	require.Equal(t, 2, strings.Count(plan.Explain(), note))
	require.NotContains(t, plan.Explain(), "paid")
	require.NoError(t, tx.Rollback(ctx))
	got, plan = planWithSample(t, p, nil, tables...)
	require.Equal(t, masking.PreserveTransform, got["orders.status"].Transform)
	require.Equal(t, "nullify", got["orders.email"].Transform)
	require.NotContains(t, plan.Explain(), note)
}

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
CREATE TABLE items (label text, state text, stage text, "paymentMethod" text);
INSERT INTO items VALUES ('card','Mobile','paid','creditCard');
CREATE TABLE accounts (health_status text);
INSERT INTO accounts VALUES ('high');
CREATE TABLE patients (kind text);
INSERT INTO patients VALUES ('view');`)
	defer done()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	p := masking.NewPostgresProber(conn)
	got, plan := planWithSample(t, p, nil, tables...)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	for _, key := range []string{"payments.method", "events.kind", "items.stage", "items.paymentMethod"} {
		require.Equal(t, masking.PreserveTransform, got[key].Transform, key)
		require.Equal(t, "Every value is an ordinary word such as a state or a type.", got[key].Why, key)
	}
	require.Equal(t, "last_name", got["people.last_name"].Transform)
	for _, key := range []string{"people.nickname", "items.label", "items.state", "accounts.health_status", "patients.kind"} {
		require.Equal(t, "nullify", got[key].Transform, key)
	}
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	result, err := exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.False(t, result.Refused)
	require.EqualValues(t, 1, queryOne(t, conn, "SELECT count(*) FROM people WHERE last_name <> 'Card' AND nickname IS NULL"))
	require.EqualValues(t, 1, queryOne(t, conn, `SELECT count(*) FROM items WHERE label IS NULL AND state IS NULL
 AND stage='paid' AND "paymentMethod"='creditCard'`))
	require.EqualValues(t, 1, queryOne(t, conn, "SELECT count(*) FROM accounts WHERE health_status IS NULL"))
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

// Every shape in which an app keeps an enum. Emptying one stops the copy or the app.
func TestVocabularyEnumsOnCopy(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
CREATE TYPE "MembershipRole" AS ENUM ('approved','pending');
CREATE TYPE enum_orders_role AS ENUM ('approved','pending');
CREATE TYPE tumor_stage AS ENUM ('approved','pending');
CREATE DOMAIN membership_role AS text;
CREATE DOMAIN hiv_status AS text;
CREATE FUNCTION role_text("MembershipRole") RETURNS text IMMUTABLE LANGUAGE sql AS $$ SELECT $1::text $$;
CREATE TABLE a1 (id int PRIMARY KEY, role "MembershipRole" NOT NULL);
CREATE TABLE a2 (id int PRIMARY KEY, role enum_orders_role NOT NULL DEFAULT 'pending');
CREATE TABLE a3 (id int PRIMARY KEY, role tumor_stage NOT NULL);
CREATE TABLE a4 (id int, role "MembershipRole", UNIQUE (id, role));
CREATE TABLE a5 (id int PRIMARY KEY, role "MembershipRole"[] NOT NULL);
CREATE TABLE a6 (id int PRIMARY KEY, role "MembershipRole", shown text NOT NULL GENERATED ALWAYS AS (role_text(role)) STORED);
CREATE TABLE a7 (id int, role "MembershipRole") PARTITION BY LIST (role);
CREATE TABLE a7_1 PARTITION OF a7 FOR VALUES IN ('approved');
CREATE TABLE a8 (id int PRIMARY KEY, role membership_role NOT NULL CHECK (role IN ('approved','pending')));
CREATE TABLE a9 (id int PRIMARY KEY, role enum_orders_role);
CREATE TABLE b1 (id int PRIMARY KEY, stage hiv_status);
CREATE TABLE users (id int PRIMARY KEY, role "MembershipRole" NOT NULL);
CREATE TABLE orders (id int PRIMARY KEY, user_id int REFERENCES users(id), status text);
INSERT INTO a1 VALUES (1,'approved'); INSERT INTO a2 VALUES (1,'approved'); INSERT INTO a3 VALUES (1,'approved');
INSERT INTO a4 VALUES (1,'approved'); INSERT INTO a5 VALUES (1,'{approved}'); INSERT INTO a6 (id, role) VALUES (1,'approved');
INSERT INTO a7 VALUES (1,'approved'); INSERT INTO a8 VALUES (1,'approved'); INSERT INTO a9 VALUES (1,'approved');
INSERT INTO b1 VALUES (1,'approved'); INSERT INTO users VALUES (1,'approved'); INSERT INTO orders VALUES (1,1,'pending');`)
	defer done()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	_, plan := planWithSample(t, masking.NewPostgresProber(conn), nil, tables...)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	result, err := exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.False(t, result.Refused)
	for _, name := range []string{"a1", "a2", "a3", "a4", "a5", "a6", "a7", "a8", "a9", "users"} {
		require.EqualValues(t, 1, queryOne(t, conn, "SELECT count(*) FROM "+name+" WHERE role::text IN ('approved','{approved}')"), name)
	}
	require.EqualValues(t, 1, queryOne(t, conn, "SELECT count(*) FROM b1 WHERE stage IS NULL"))
	require.EqualValues(t, 1, queryOne(t, conn, "SELECT count(*) FROM orders WHERE status = 'pending'"), "the role of a user says nothing about an order")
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
CREATE TABLE new_orders (status text);
CREATE TABLE methods (code text PRIMARY KEY);
INSERT INTO methods VALUES ('transfer');
CREATE TABLE orders (id int, method text REFERENCES methods(code), state text, kind text, gender2 text, missing text, notes text);
CREATE UNIQUE INDEX ON orders(lower(state), id);
INSERT INTO orders VALUES (1,'transfer','paid','pending2','active',NULL,'paid');
CREATE VIEW visible_orders AS SELECT state AS status FROM orders;
CREATE TABLE events (bucket text, status text, tag text, method text) PARTITION BY LIST(bucket);
CREATE TABLE events_1 PARTITION OF events FOR VALUES IN ('open');
CREATE TABLE events_2 PARTITION OF events FOR VALUES IN ('closed');
CREATE UNIQUE INDEX ON events_1(tag);
ALTER TABLE events_2 ADD FOREIGN KEY(method) REFERENCES methods(code);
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
	for _, key := range strings.Fields(`diagnoses.status patients.type records.type updates.kind new_orders.status methods.code orders.method
		orders.state orders.kind orders.gender2 orders.missing orders.notes events.bucket events.tag events.method lanes.kind trips.kind visits.stage requests.stage`) {
		require.Contains(t, got, key)
		require.NotEqual(t, masking.PreserveTransform, got[key].Transform, key)
	}
	require.Equal(t, masking.PreserveTransform, got["events.status"].Transform)
	_, err = conn.Exec(ctx, "UPDATE events_2 SET status='AnnSmith'")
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

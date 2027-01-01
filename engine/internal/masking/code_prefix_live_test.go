package masking_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/masking"
)

const prefixNote = "shared letter prefix stays"

func TestVocabularyNamesGuardWordsAndPrefixes(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE SCHEMA visas;
CREATE TABLE orders (id integer PRIMARY KEY, status text, code text);
INSERT INTO orders SELECT i, 'paid', 'PO-'||i FROM generate_series(100,199) i;
CREATE TABLE public.visas AS TABLE orders;
CREATE TABLE visas.items AS TABLE orders;
CREATE TABLE sessions AS TABLE orders;
ALTER TABLE sessions ADD COLUMN patient_id integer;
CREATE TABLE events (id integer PRIMARY KEY, diagnosis_code integer);
INSERT INTO events SELECT id,1 FROM orders;
CREATE TABLE tasks AS TABLE orders;
ALTER TABLE tasks ADD FOREIGN KEY (id) REFERENCES events;
CREATE TABLE users (id integer PRIMARY KEY);
INSERT INTO users SELECT id FROM orders;
CREATE TABLE tickets AS TABLE orders;
ALTER TABLE tickets ADD FOREIGN KEY (id) REFERENCES users;
CREATE TABLE invoices (LIKE orders) PARTITION BY RANGE (id);
CREATE TABLE visas.invoices_1 PARTITION OF invoices DEFAULT;
INSERT INTO invoices TABLE orders;
CREATE TABLE shipments (LIKE orders) PARTITION BY RANGE (id);
CREATE TABLE screenings PARTITION OF shipments DEFAULT;
INSERT INTO shipments TABLE orders;
CREATE TABLE jobs (LIKE orders) PARTITION BY RANGE (id);
CREATE TABLE jobs_1 PARTITION OF jobs DEFAULT;
ALTER TABLE jobs_1 ADD FOREIGN KEY (id) REFERENCES events;
INSERT INTO jobs TABLE orders;
CREATE TABLE products (LIKE orders) PARTITION BY RANGE (id);
CREATE TABLE products_1 PARTITION OF products DEFAULT;
INSERT INTO products TABLE orders;`)
	defer done()
	tables, err := masking.ReadCatalog(t.Context(), conn)
	require.NoError(t, err)
	got, plan := planWithSample(t, masking.NewPostgresProber(conn), nil, tables...)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	for _, name := range []string{"visas", "items", "sessions", "tasks", "invoices", "shipments", "jobs"} {
		require.Equal(t, "nullify", got[name+".status"].Transform, name)
		require.Equal(t, shapeMode, got[name+".code"].Transform, name)
		require.NotContains(t, got[name+".code"].Why, prefixNote, name)
	}
	for _, name := range []string{"orders", "products", "tickets"} {
		require.Equal(t, masking.PreserveTransform, got[name+".status"].Transform, name)
		require.Contains(t, got[name+".code"].Why, prefixNote, name)
	}
}

func TestCodePrefixOnCopy(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
CREATE TABLE invoices (id int PRIMARY KEY, po_number text, ref text CHECK (length(ref) <= 16), code text);
INSERT INTO invoices SELECT i, 'PO-'||(100000+i), 'tkt_'||((i+1)/2), 'PO-'||i FROM generate_series(1,99) i;
INSERT INTO invoices VALUES (100,NULL,'tkt_17-draft','PO-100'),(101,NULL,'','PO-101');`)
	defer done()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	p := masking.NewPostgresProber(conn)
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	draft := masking.DraftRules(tables, rs.Probing(p).Assign(tables))
	require.Empty(t, draft)
	got, plan := planWithSample(t, p, []masking.Rule{{Column: "code", Transform: shapeMode}}, tables...)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	for _, col := range []string{"po_number", "ref"} {
		require.Contains(t, got["invoices."+col].Why, prefixNote)
	}
	require.NotContains(t, got["invoices.code"].Why, prefixNote)
	require.Contains(t, plan.Explain(), prefixNote)
	for _, value := range []string{"PO", "tkt", "100001", "draft"} {
		require.NotContains(t, plan.Explain(), value)
	}
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.EqualValues(t, 99, queryOne(t, conn, `SELECT count(*) FROM invoices
 WHERE po_number ~ '^PO-[0-9]{6}$' AND po_number <> 'PO-'||(100000+id)
 AND ref ~ '^tkt_[0-9]+$' AND ref <> 'tkt_'||((id+1)/2)`))
	require.EqualValues(t, 50, queryOne(t, conn, "SELECT count(DISTINCT ref) FROM invoices WHERE id<100"))
	require.EqualValues(t, 2, queryOne(t, conn, `SELECT count(*) FROM invoices WHERE po_number IS NULL
 AND (id=100 AND ref ~ '^[a-z]{16}$' AND ref NOT LIKE 'tkt%' OR id=101 AND ref='')`))
	require.Positive(t, queryOne(t, conn, "SELECT count(*) FROM invoices WHERE code NOT LIKE 'PO-%'"))
	_, err = conn.Exec(ctx, `ALTER TABLE invoices ALTER COLUMN po_number TYPE bigint USING replace(po_number, 'PO-', '')::bigint`)
	require.NoError(t, err)
}

func TestCodePrefixWholeColumn(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
CREATE EXTENSION citext;
CREATE TABLE orders (id int PRIMARY KEY, code text, ref citext, serial text, sku text, ticket text);
INSERT INTO orders SELECT i, (CASE WHEN i%2=0 THEN 'INV-' ELSE 'PO-' END)||i,
 (CASE WHEN i=100 THEN 'po-' ELSE 'PO-' END)||i, CASE WHEN i=100 THEN '123' ELSE 'PO-'||i END,
 'HIV-'||i, (CASE WHEN i=100 THEN 'Po-' ELSE 'PO-' END)||i FROM generate_series(100,199) i;
CREATE TABLE accounts AS SELECT 'PO-'||id AS loan_number FROM orders;
CREATE TABLE patients AS SELECT 'PO-'||id AS code FROM orders;
CREATE TABLE shipments (id int PRIMARY KEY, code text);
INSERT INTO shipments SELECT i, (CASE WHEN i=5100 THEN 'SO-' ELSE 'PO-' END)||(100000+i)
 FROM generate_series(1,10000) i;`)
	defer done()
	// The shape sample reads only slots 1 to 8 and both ends of the key.
	require.EqualValues(t, 1, queryOne(t, conn, `SELECT count(*) FROM shipments
 WHERE id=5100 AND split_part(trim(both '()' from ctid::text), ',', 2)::int > 8`))
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	p := masking.NewPostgresProber(conn)
	got, plan := planWithSample(t, p, nil, tables...)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	for _, name := range []string{"orders.code", "orders.ref", "orders.serial", "orders.sku", "orders.ticket", "accounts.loan_number", "patients.code", "shipments.code"} {
		a := got[name]
		require.Equal(t, shapeMode, a.Transform, name)
		require.NotContains(t, a.Why, prefixNote, name)
		col := (*masking.Keys)(nil).Column(a.Table, a)
		require.Equal(t, apply(t, shapeMode, masking.Column{Link: a.Link}, "PO-107"), apply(t, shapeMode, col, "PO-107"), name)
	}
	_, err = conn.Exec(ctx, "UPDATE shipments SET code='PO-105100' WHERE id=5100")
	require.NoError(t, err)
	require.Contains(t, assignIn(t, nil, p, tables, "public", "shipments", "code").Why, prefixNote)
}

func TestCodePrefixKeys(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
CREATE EXTENSION citext;
CREATE TABLE orders (id int PRIMARY KEY, code citext UNIQUE);
INSERT INTO orders SELECT i, 'PO-'||lpad(i::text,2,'0') FROM generate_series(0,99) i;
CREATE TABLE items (id int PRIMARY KEY, order_code citext REFERENCES orders(code));
INSERT INTO items SELECT id,lower(code) FROM orders;
ANALYZE orders;`)
	defer done()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	p := masking.NewPostgresProber(conn)
	// These keys join, but their prefixes disagree byte for byte.
	got, plan := planWithSample(t, p, nil, tables...)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	require.NotContains(t, plan.Explain(), prefixNote)
	for _, name := range []string{"orders.code", "items.order_code"} {
		require.Equal(t, shapeMode, got[name].Transform)
	}
	_, err = conn.Exec(ctx, "UPDATE items SET order_code=upper(order_code)")
	require.NoError(t, err)
	got, plan = planWithSample(t, p, nil, tables...)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	require.Contains(t, got["orders.code"].Why, prefixNote)
	require.Contains(t, got["items.order_code"].Why, prefixNote)
	// All 100 target values are already in the unique index.
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New(), AllowDeferredKeys: true})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.EqualValues(t, 100, queryOne(t, conn, `SELECT count(DISTINCT code) FROM orders JOIN items USING(id)
 WHERE code::text=order_code::text AND code::text ~ '^PO-[0-9]{2}$' AND code::text <> 'PO-'||lpad(id::text,2,'0')`))
}

func TestCodePrefixRowPolicy(t *testing.T) {
	conn, _ := openLiveDatabase(t, `
CREATE TABLE orders (code text);
INSERT INTO orders SELECT 'PO-'||i FROM generate_series(100,199) i;
INSERT INTO orders VALUES ('SO-100');
ALTER TABLE orders ENABLE ROW LEVEL SECURITY;
CREATE POLICY visible ON orders USING (code LIKE 'PO-%');`)
	tables, err := masking.ReadCatalog(t.Context(), conn)
	require.NoError(t, err)
	defer asRoleWithoutOwnership(t, conn, "orders")()
	require.EqualValues(t, 100, queryOne(t, conn, "SELECT count(*) FROM orders"))
	a := assignIn(t, nil, masking.NewPostgresProber(conn), tables, "public", "orders", "code")
	require.Equal(t, shapeMode, a.Transform)
	require.NotContains(t, a.Why, prefixNote)
}

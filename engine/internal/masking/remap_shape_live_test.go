package masking_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/masking"
)

func TestPlainTextMigrationParity(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
 CREATE EXTENSION IF NOT EXISTS citext;
 CREATE DOMAIN ticket AS varchar(16) CHECK (char_length(VALUE) <= 16);
 CREATE DOMAIN label AS citext;
 CREATE SCHEMA original;
 CREATE SCHEMA masked;`)
	defer done()
	// Row 3 breaks just the migration under test. Vary the other values
	// enough to avoid the privacy fallback for a short list of choices.
	cases := []struct{ name, typ, rows, change, state string }{
		{"required", "text", "(1,''),(2,'A1'),(3,NULL),(4,'4'),(5,'5'),(6,'6'),(7,'7')", "ALTER COLUMN v SET NOT NULL", "23502"},
		{"convert", "varchar(16)", "(1,'0012'),(2,'-2147483648'),(3,'PO-17-draft'),(4,'4'),(5,'5'),(6,'6'),(7,'7')", "ALTER COLUMN v TYPE integer USING v::integer", "22P02"},
		{"decimals", "text", "(1,'-0012'),(2,'09'),(3,'PO-17'),(4,'4'),(5,'5'),(6,'6'),(7,'7')", "ALTER COLUMN v TYPE numeric USING v::numeric", "22P02"},
		{"overflowing", "text", "(1,'2147483647'),(2,'-2147483648'),(3,'2147483648'),(4,'4'),(5,'5'),(6,'6'),(7,'7')", "ALTER COLUMN v TYPE integer USING v::integer", "22003"},
		{"shorten", "text NOT NULL", "(1,'A1'),(2,'A2'),(3,'A12'),(4,'A4'),(5,'A5'),(6,'A6')", "ALTER COLUMN v TYPE varchar(2)", "22001"},
		{"distinct_codes", "ticket", "(1,'AB1'),(2,'AC2'),(3,'AB1')", "ADD UNIQUE (v)", "23505"},
		{"case_fold", "label", "(1,'AA1'),(2,'BB2'),(3,'aa1')", "ADD UNIQUE (v)", "23505"},
		{"pattern", "varchar(16)", "(1,'AB-12'),(2,'XY-00'),(3,'Aa-44')", `ADD CHECK (v ~ '^[A-Z]{2}-[0-9]{2}$')`, "23514"},
		{"joined", "varchar(16)", "(1,'1'),(2,'7'),(3,'X9')", "ADD FOREIGN KEY (v) REFERENCES %s.parent (v)", "23503"},
	}
	for _, schema := range []string{"original", "masked"} {
		// The entire digit domain is occupied, so some rows must move twice.
		_, err := conn.Exec(ctx, fmt.Sprintf(`CREATE TABLE %s.parent (v varchar(16) PRIMARY KEY);
    INSERT INTO %s.parent SELECT i::text FROM generate_series(0,99) i;
    CREATE TABLE %s.check_now (id integer PRIMARY KEY, v text CHECK (v ~ '^[A-Z][0-9]{2}$'));
    INSERT INTO %s.check_now VALUES (1,'A07'),(2,NULL),(3,'A01'),(4,'A02'),(5,'A03'),(6,'A04'),(7,'A05'),(8,'A06'),(9,'A08');
    INSERT INTO %s.check_now SELECT 10+i,'A'||i::text FROM generate_series(10,49) i;`, schema, schema, schema, schema, schema))
		require.NoError(t, err)
		for _, tc := range cases {
			table := schema + "." + tc.name
			// Keep row 3 as the single counterexample. Supply enough real
			// rows to exercise the shape decision as well as the migration.
			extra := "i::text"
			if tc.name == "pattern" {
				extra = "'CD-'||i::text"
			}
			_, err = conn.Exec(ctx, "CREATE TABLE "+table+" (id integer PRIMARY KEY, v "+tc.typ+"); INSERT INTO "+table+" VALUES "+tc.rows+"; INSERT INTO "+table+" SELECT i,"+extra+" FROM generate_series(10,79) i")
			require.NoError(t, err)
		}
	}
	_, err := conn.Exec(ctx, "ANALYZE masked.parent")
	require.NoError(t, err)
	all, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	var tables []masking.Table
	for _, tb := range all {
		if tb.Schema == "masked" {
			tables = append(tables, tb)
		}
	}
	require.Len(t, tables, len(cases)+2)
	rs, err := masking.NewRuleSet([]masking.Rule{
		{Table: "masked.parent", Column: "v", Transform: shapeMode, Link: "join_inputs"},
		{Table: "masked.joined", Column: "v", Transform: shapeMode, Link: "join_inputs"},
	})
	require.NoError(t, err)
	first := rs.WithDeferredKeys().Probing(masking.NewPostgresProber(conn)).Assign(tables)
	for _, a := range first {
		if a.Column.Name == "v" {
			want := shapeMode
			if a.Table.Name == "check_now" {
				want = "nullify"
			}
			require.Equal(t, want, a.Transform, a.Table.String())
		}
	}
	plan := masking.BuildPlan(tables, first, "test")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New(), AllowDeferredKeys: true})
	require.NoError(t, err)
	result, err := exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.False(t, result.Refused)
	require.Equal(t, int64(49), queryOne(t, conn, "SELECT count(*) FROM masked.check_now WHERE v IS NULL"))
	require.Equal(t, int64(10), queryOne(t, conn, "SELECT count(*) FROM masked.parent WHERE v ~ '^[0-9]$'"))
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// Prove the twin was rewritten, including the one bad row.
			require.Zero(t, queryOne(t, conn, "SELECT count(*) FROM masked."+tc.name+" m JOIN original."+tc.name+" o USING(id) WHERE (m.v IS NULL) <> (o.v IS NULL) OR (o.v::text <> '' AND m.v::text = o.v::text)"))
			for _, broken := range []bool{false, true} {
				for _, schema := range []string{"original", "masked"} {
					tx, err := conn.Begin(ctx)
					require.NoError(t, err)
					t.Cleanup(func() { _ = tx.Rollback(ctx) })
					table := schema + "." + tc.name
					if !broken {
						tag, err := tx.Exec(ctx, "DELETE FROM "+table+" WHERE id=3")
						require.NoError(t, err)
						require.Equal(t, int64(1), tag.RowsAffected())
					}
					change := tc.change
					if tc.name == "joined" {
						change = fmt.Sprintf(change, schema)
					}
					_, err = tx.Exec(ctx, "ALTER TABLE "+table+" "+change)
					require.NoError(t, tx.Rollback(ctx))
					if !broken {
						require.NoError(t, err, table)
						continue
					}
					var failure *pgconn.PgError
					require.True(t, errors.As(err, &failure), table)
					require.Equal(t, tc.state, failure.Code, table)
				}
			}
		})
	}
}

func TestPlainTextUniqueSwaps(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
 CREATE TABLE keyed (id integer PRIMARY KEY, v char(16) UNIQUE);
 CREATE TABLE keyless (n integer NOT NULL, v varchar(16) UNIQUE);
 CREATE TABLE guarded (id integer PRIMARY KEY, v varchar(16) UNIQUE);
 INSERT INTO keyed SELECT i,i::text FROM generate_series(1,260) i;
 INSERT INTO keyless SELECT id,v::text FROM keyed;
 INSERT INTO guarded SELECT id,v::text FROM keyed;
 ANALYZE keyed; ANALYZE keyless; ANALYZE guarded;`)
	defer done()
	catalog, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs = rs.Probing(masking.NewPostgresProber(conn))
	for _, name := range []string{"keyed", "keyless", "guarded"} {
		tables := []masking.Table{findTable(catalog, name)}
		plan := masking.BuildPlan(tables, rs.Assign(tables), "test")
		require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
		require.Len(t, plan.Tables, 1)
		if name == "keyed" {
			plan.Tables[0].ChunkSize = 2
		}
		exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
		require.NoError(t, err)
		if name == "guarded" {
			// A new check can invalidate an existing plan. A rejected
			// swap must roll back, then a fresh plan must finish.
			_, err = conn.Exec(ctx, "ALTER TABLE guarded ADD CHECK (v ~ '^[0-9]{1,3}$')")
			require.NoError(t, err)
			_, err = exec.Apply(ctx, conn, plan)
			require.ErrorContains(t, err, "public.guarded.v")
			require.NotContains(t, err.Error(), "violates check constraint")
			require.Equal(t, int64(260), queryOne(t, conn, "SELECT count(*) FROM guarded WHERE v=id::text"))
			fresh, err := masking.ReadCatalog(ctx, conn)
			require.NoError(t, err)
			tables = []masking.Table{findTable(fresh, name)}
			plan = masking.BuildPlan(tables, rs.Assign(tables), "test")
			require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
			require.Equal(t, "nullify", plan.Tables[0].Columns[0].Transform)
			_, err = exec.Apply(ctx, conn, plan)
			require.NoError(t, err)
			require.Equal(t, int64(260), queryOne(t, conn, "SELECT count(*) FROM guarded WHERE v IS NULL"))
			continue
		}
		_, err = exec.Apply(ctx, conn, plan)
		require.NoError(t, err)
		id := "id"
		if name == "keyless" {
			id = "n"
		}
		require.Equal(t, int64(260), queryOne(t, conn, "SELECT count(DISTINCT v) FROM "+name+" WHERE v::text ~ '^[0-9]{1,3}$' AND v::text<>"+id+"::text"))
	}
}

func TestPlainTextSamplesBeyondTheFirstPage(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
 CREATE TABLE choices (id integer PRIMARY KEY, answer text, material text, code text);
 INSERT INTO choices SELECT i, CASE WHEN i>9990 THEN 'no' ELSE 'yes' END,
    CASE WHEN i BETWEEN 4000 AND 6000 THEN repeat('private sentence ',14) ELSE 'short' END,
    'CODE-'||i FROM generate_series(1,10000) i;
 CREATE TABLE heap_choices AS TABLE choices;`)
	defer done()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	prober := masking.NewPostgresProber(conn)
	choices := findTable(tables, "choices")
	head, err := prober.Sample(ctx, choices, choices.Columns[1], 32)
	require.NoError(t, err)
	require.Len(t, head, 1, "the check sample sees only the first answer")
	for _, name := range []string{"choices", "heap_choices"} {
		a := assignIn(t, nil, prober, tables, "public", name, "material")
		require.Equal(t, "nullify", a.Transform)
		require.Contains(t, a.Why, "prose")
		require.NotContains(t, a.Why, "private sentence")
		require.Equal(t, shapeMode, assignIn(t, nil, prober, tables, "public", name, "code").Transform)
	}
	a := assignIn(t, nil, prober, tables, "public", "choices", "answer")
	require.Equal(t, "nullify", a.Transform)
	require.Contains(t, a.Why, "short list")
	require.NotContains(t, a.Why, "yes")
}

func TestPlainTextUnknownEstimateKeepsCheckpoints(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
 CREATE TABLE items (id int PRIMARY KEY, sku text UNIQUE) WITH (autovacuum_enabled=false);
 INSERT INTO items SELECT i, i::text FROM generate_series(1,9) i;
 CREATE TABLE parts (id int, sku text, UNIQUE(id,sku)) PARTITION BY RANGE(id);
 CREATE TABLE known_part PARTITION OF parts FOR VALUES FROM (0) TO (10);
 CREATE TABLE unknown_part PARTITION OF parts FOR VALUES FROM (10) TO (20);
 INSERT INTO parts SELECT i,i::text FROM generate_series(1,19) i;
 ANALYZE known_part;`)
	defer done()
	catalog, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	require.Equal(t, int64(-1), findTable(catalog, "parts").Rows)
	items := findTable(catalog, "items")
	require.Equal(t, int64(-1), items.Rows)
	tables := []masking.Table{items}
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rs.Assign(tables), "test")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	require.Equal(t, "string_remap", plan.Tables[0].Columns[0].Transform)
	plan.Tables[0].ChunkSize = 2
	cp := &memoryCheckpoints{saved: map[string]string{}}
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New(), Checkpoints: cp})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.NotEmpty(t, cp.saved["public.items"])
	require.Equal(t, int64(9), queryOne(t, conn, "SELECT count(DISTINCT sku) FROM items WHERE sku ~ '^[a-z]{16}$'"))
	_, err = conn.Exec(ctx, "ANALYZE items; ANALYZE unknown_part")
	require.NoError(t, err)
	catalog, err = masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	require.Equal(t, int64(19), findTable(catalog, "parts").Rows)
	require.Equal(t, int64(9), findTable(catalog, "items").Rows)
	require.Equal(t, "string_remap", assignIn(t, nil, masking.NewPostgresProber(conn), catalog, "public", "items", "sku").Transform)
	_, err = conn.Exec(ctx, "UPDATE items SET sku=id::text; INSERT INTO items SELECT i,i::text FROM generate_series(10,40) i; ANALYZE items")
	require.NoError(t, err)
	catalog, err = masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	require.Equal(t, shapeMode, assignIn(t, nil, masking.NewPostgresProber(conn), catalog, "public", "items", "sku").Transform)
}

// The estimate was small at planning time. No swap may start after
// the table grows past the limit.
func TestPlainTextStaleEstimateStopsBeforeWriting(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
 CREATE TABLE expanding (id int PRIMARY KEY, sku text UNIQUE) WITH (autovacuum_enabled=false);
 INSERT INTO expanding SELECT i,i::text FROM generate_series(1,30) i;
 ANALYZE expanding;`)
	defer done()
	catalog, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	tables := []masking.Table{findTable(catalog, "expanding")}
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rs.Probing(masking.NewPostgresProber(conn)).Assign(tables), "test")
	require.True(t, plan.Runnable())
	require.Equal(t, shapeMode, plan.Tables[0].Columns[0].Transform)
	_, err = conn.Exec(ctx, "INSERT INTO expanding SELECT n, n::text FROM generate_series(31,200001) n")
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	require.ErrorContains(t, err, "ANALYZE")
	require.Zero(t, queryOne(t, conn, "SELECT count(*) FROM expanding WHERE sku IS DISTINCT FROM id::text"))
}

func TestShapeSamplingPartitionsAndSparseEnds(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
 CREATE TABLE samples (id int PRIMARY KEY, head text, tail text, many text, sparse text)
 PARTITION BY RANGE (id);
 CREATE TABLE samples_a PARTITION OF samples FOR VALUES FROM (1) TO (5001);
 CREATE TABLE samples_b PARTITION OF samples FOR VALUES FROM (5001) TO (10001);
 INSERT INTO samples SELECT i,
   CASE WHEN i BETWEEN 100 AND 131 THEN 'head-'||i END,
   CASE WHEN i BETWEEN 9900 AND 9931 THEN 'tail-'||i END,
   CASE WHEN i BETWEEN 6800 AND 8200 THEN repeat('private words ',20) ELSE 'code-'||i END,
   CASE WHEN i BETWEEN 100 AND 106 THEN 'short-'||i END
 FROM generate_series(1,10000) i;
 CREATE TABLE empty_sample(v text);
 CREATE TABLE tasks(label text);
 INSERT INTO tasks SELECT CASE WHEN i%2=0 THEN '' END FROM generate_series(1,100) i;
 CREATE TABLE codes (status text CHECK (status IN ('open','closed')), country_code text, currency text);
 INSERT INTO codes VALUES ('open','GB','GBP'),('closed','US','USD');`)
	defer done()
	catalog, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	p := masking.NewPostgresProber(conn)
	for _, name := range []string{"head", "tail"} {
		require.Equal(t, shapeMode, assignIn(t, nil, p, catalog, "public", "samples", name).Transform)
	}
	a := assignIn(t, nil, p, catalog, "public", "samples", "many")
	require.Equal(t, "nullify", a.Transform)
	require.Contains(t, a.Why, "prose")
	require.Equal(t, "nullify", assignIn(t, nil, p, catalog, "public", "samples", "sparse").Transform)
	require.Equal(t, "nullify", assignIn(t, nil, p, catalog, "public", "empty_sample", "v").Transform)
	// An empty string is a non-null value and can stay empty.
	require.Equal(t, "preserve", assignIn(t, nil, p, catalog, "public", "tasks", "label").Transform)
	for _, name := range []string{"status", "currency", "country_code"} {
		require.Equal(t, "preserve", assignIn(t, nil, p, catalog, "public", "codes", name).Transform)
	}
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	plan := masking.BuildPlan(catalog, rs.Probing(p).Assign(catalog), "test")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.Equal(t, int64(32), queryOne(t, conn, "SELECT count(head) FROM samples WHERE many IS NULL AND sparse IS NULL"))
	require.Equal(t, int64(32), queryOne(t, conn, "SELECT count(tail) FROM samples WHERE many IS NULL AND sparse IS NULL"))
	_, err = conn.Exec(ctx, `CREATE TYPE ticket_state AS ENUM ('open','closed');
 ALTER TABLE codes ADD CHECK (country_code IN ('US','GB') AND currency IN ('USD','GBP'));
 SELECT status::ticket_state FROM codes;`)
	require.NoError(t, err)
}

func TestNumberedCodeOutliersInUniqueCopy(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
CREATE TABLE ordinals (id int PRIMARY KEY, serial varchar(16) UNIQUE, batch text);
INSERT INTO ordinals SELECT i, CASE WHEN i=30 THEN 'Ann Smith' ELSE i::text END,
  CASE WHEN i=30 THEN '🦉' ELSE 'INV-'||i END FROM generate_series(1,60) i;
ANALYZE ordinals;`)
	defer done()
	catalog, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	table := findTable(catalog, "ordinals")
	got, plan := planWithSample(t, masking.NewPostgresProber(conn), nil, table)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	for _, name := range []string{"serial", "batch"} {
		a := got["ordinals."+name]
		require.Equal(t, shapeMode, a.Transform)
		require.False(t, a.KeptFacts().Length)
		require.False(t, a.KeptFacts().CharacterKinds)
	}
	// Values arriving after planning must also use the fallback. One old
	// value occupies another's exact target, forcing a staging write.
	target := apply(t, shapeMode, masking.Column{Link: got["ordinals.serial"].Link}, "Ann Smith")
	_, err = conn.Exec(ctx, `INSERT INTO ordinals VALUES
 (61, $1, 'PO-17-draft'), (62, 'a@example.test', '411111111111-1111')`, target)
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	result, err := exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.False(t, result.Refused)
	require.Equal(t, int64(62), queryOne(t, conn, "SELECT count(DISTINCT serial) FROM ordinals"))
	require.Equal(t, int64(59), queryOne(t, conn, `SELECT count(*) FROM ordinals
 WHERE serial ~ '^[0-9]+$' AND serial <> id::text AND batch ~ '^[A-Z]{3}-[0-9]+$' AND batch <> 'INV-'||id`))
	require.Equal(t, int64(3), queryOne(t, conn, `SELECT count(*) FROM ordinals
 WHERE id IN (30,61,62) AND serial ~ '^[a-z]{16}$' AND batch ~ '^[a-z]{16}$'`))
}

func TestNumberedCodeCatalogRestrictions(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
CREATE TABLE ranged (serial text, batch text) PARTITION BY RANGE(serial);
CREATE TABLE ranged_leaf PARTITION OF ranged DEFAULT;
CREATE TABLE listed (serial text, batch text) PARTITION BY LIST(serial);
CREATE TABLE listed_leaf PARTITION OF listed DEFAULT;
CREATE TABLE excluded (serial text, batch text, EXCLUDE USING btree (serial WITH =));
CREATE TABLE triggered (serial text);
CREATE FUNCTION test_tile() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF length(NEW.serial) > 12 THEN RAISE EXCEPTION 'too long'; END IF;
  RETURN NEW;
END; $$;
CREATE CONSTRAINT TRIGGER test_limit AFTER UPDATE ON triggered
 FOR EACH ROW EXECUTE FUNCTION test_tile();
CREATE DOMAIN short_code AS varchar(10);
CREATE TABLE limited (serial short_code, batch text);
INSERT INTO ranged SELECT 'INV-'||i,'ORD-'||i FROM generate_series(10,69) i;
INSERT INTO listed SELECT * FROM ranged;
INSERT INTO excluded SELECT * FROM ranged;
INSERT INTO triggered SELECT serial FROM ranged;
INSERT INTO limited SELECT * FROM ranged;`)
	defer done()
	catalog, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	triggered := findTable(catalog, "triggered")
	require.True(t, triggered.ColumnNamed("serial").ShapeBlocked)
	got, plan := planWithSample(t, masking.NewPostgresProber(conn), nil, triggered)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	require.Equal(t, "nullify", got["triggered.serial"].Transform)
	for _, name := range []string{"ranged", "listed", "excluded", "limited"} {
		table := findTable(catalog, name)
		for _, rules := range [][]masking.Rule{nil, {{Column: "serial", Transform: shapeMode}}} {
			got, plan := planWithSample(t, masking.NewPostgresProber(conn), rules, table)
			require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
			require.Equal(t, "nullify", got[name+".serial"].Transform, name)
			require.Equal(t, shapeMode, got[name+".batch"].Transform, name)
		}
	}
}

func TestNumberedCodeNondeterministicCollation(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
CREATE COLLATION test_fold (provider=icu, locale='und-u-ks-level2', deterministic=false);
CREATE TABLE folded (direct text COLLATE test_fold, indexed text, expression text, ordinary text);
CREATE INDEX ON folded (indexed COLLATE test_fold);
CREATE INDEX ON folded (lower(expression) COLLATE test_fold);
INSERT INTO folded SELECT i::text,i::text,i::text,i::text FROM generate_series(10,69) i;`)
	defer done()
	catalog, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	got, plan := planWithSample(t, masking.NewPostgresProber(conn), nil, findTable(catalog, "folded"))
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	for _, name := range []string{"direct", "indexed", "expression"} {
		require.Equal(t, "nullify", got["folded."+name].Transform, name)
	}
	require.Equal(t, shapeMode, got["folded.ordinary"].Transform)
}

// At 200,200 rows the real unique index takes the existing chunked path.
// Exercise the shape writer on the same inputs beside it. Both mappings
// must remain distinct, including across chunks and after late changes.
func TestNumberedCodeLargeUniqueCopy(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
CREATE TABLE many_codes (id int PRIMARY KEY, serial text UNIQUE, batch text);
INSERT INTO many_codes SELECT i*2, i::text, i::text FROM generate_series(1,200000) i;
INSERT INTO many_codes SELECT i*2000-1, (200000+i)::text, (200000+i)::text FROM generate_series(1,200) i;
ANALYZE many_codes;`)
	defer done()
	catalog, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	got, plan := planWithSample(t, masking.NewPostgresProber(conn), nil, findTable(catalog, "many_codes"))
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	require.Equal(t, "string_remap", got["many_codes.serial"].Transform)
	require.Equal(t, shapeMode, got["many_codes.batch"].Transform)
	tag, err := conn.Exec(ctx, `UPDATE many_codes SET serial='t'||id||'@x.test',batch='t'||id||'@x.test' WHERE id%2=1`)
	require.NoError(t, err)
	require.Equal(t, int64(200), tag.RowsAffected())
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	result, err := exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.False(t, result.Refused)
	require.Equal(t, int64(200200), queryOne(t, conn, "SELECT count(DISTINCT serial) FROM many_codes"))
	require.Equal(t, int64(200200), queryOne(t, conn, "SELECT count(DISTINCT batch) FROM many_codes"))
	require.Equal(t, int64(200000), queryOne(t, conn, `SELECT count(*) FROM many_codes
 WHERE id%2=0 AND batch ~ '^[0-9]+$' AND batch<>(id/2)::text AND serial<>(id/2)::text`))
	require.Equal(t, int64(200), queryOne(t, conn, `SELECT count(*) FROM many_codes
 WHERE id%2=1 AND batch ~ '^[a-z]{16}$' AND serial ~ '^[a-z]{16}$'`))
}

func TestNumberedCodeChecksBeforeWriting(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
CREATE DOMAIN tile_label AS text CHECK (VALUE ~ '[0-9]');
CREATE TABLE tiles (
  id int PRIMARY KEY,
  painted text CHECK (painted = upper(painted)),
  stamped text CHECK (stamped ~ '^[A-Z0-9]+$'),
  narrow text CHECK (length(narrow) <= 10),
  counted text CHECK (counted ~ '[0-9]'),
  paired text,
  tagged tile_label,
  flexible text CHECK (length(flexible) <= 16),
  required_code text NOT NULL CHECK (length(required_code) <= 10),
  CHECK (id < 0 OR length(paired) <= 10)
);
INSERT INTO tiles SELECT i, v, v, v, v, v, v, v, v
FROM (SELECT i, 'BOX'||i AS v FROM generate_series(101,360) i) codes;`)
	defer done()
	catalog, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	got, plan := planWithSample(t, masking.NewPostgresProber(conn), nil, findTable(catalog, "tiles"))
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	for _, name := range []string{"painted", "stamped", "narrow", "counted", "paired", "tagged"} {
		require.Equal(t, "nullify", got["tiles."+name].Transform, name)
	}
	require.Equal(t, shapeMode, got["tiles.flexible"].Transform)
	require.Equal(t, "free_text", got["tiles.required_code"].Transform)

	// All sampled rows were codes. Each original constraint allows this later row.
	_, err = conn.Exec(ctx, `INSERT INTO tiles VALUES
(361, 'TILE7X', 'TILE7X', 'TILE7X', 'TILE7X', 'TILE7X', 'TILE7X', 'TILE7X', 'TILE7X')`)
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	result, err := exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.False(t, result.Refused)
	require.Equal(t, int64(261), queryOne(t, conn, `SELECT count(*) FROM tiles
 WHERE painted IS NULL AND stamped IS NULL AND narrow IS NULL
 AND counted IS NULL AND paired IS NULL AND tagged IS NULL
 AND length(required_code) = 6 AND required_code <> 'TILE7X'`))
	require.Equal(t, int64(1), queryOne(t, conn, "SELECT count(*) FROM tiles WHERE id=361 AND flexible ~ '^[a-z]{16}$'"))
}

func maskSampledTable(t *testing.T, conn *pgx.Conn) map[string]masking.Assignment {
	t.Helper()
	tables, err := masking.ReadCatalog(t.Context(), conn)
	require.NoError(t, err)
	got, plan := planWithSample(t, masking.NewPostgresProber(conn), nil, tables...)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	result, err := exec.Apply(t.Context(), conn, plan)
	require.NoError(t, err)
	require.False(t, result.Refused)
	return got
}

func TestCodeViewRefresh(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE q (id int PRIMARY KEY, v text, w text, other text);
INSERT INTO q SELECT i, x, x, i::text FROM
 (SELECT i, CASE WHEN i=3000 THEN '12.50' ELSE (1000+i)::text END x FROM generate_series(1,5000) i) s;
CREATE VIEW via AS SELECT w FROM q;
CREATE VIEW plain AS SELECT other FROM q;
CREATE MATERIALIZED VIEW direct_sum AS SELECT sum(v::numeric) AS n FROM q;
CREATE MATERIALIZED VIEW indirect_sum AS SELECT sum(w::numeric) AS n FROM via;`)
	defer done()
	got := maskSampledTable(t, conn)
	require.Equal(t, shapeMode, got["q.other"].Transform)
	require.EqualValues(t, 1, queryOne(t, conn, "SELECT count(*) FROM direct_sum d, indirect_sum i WHERE d.n IS NULL AND i.n IS NULL"))
}

func TestCodeCheckExemptRows(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE q (id int PRIMARY KEY, v text, CHECK (id < 1000 OR v ~ '[0-9]'));
INSERT INTO q SELECT i, CASE WHEN i=3000 THEN 'PO-7X' ELSE 'PO-'||(100000+i) END FROM generate_series(1,5000) i;
CREATE TABLE small_q (LIKE q INCLUDING ALL);
INSERT INTO small_q SELECT * FROM q WHERE id <= 200;`)
	defer done()
	got := maskSampledTable(t, conn)
	require.Equal(t, shapeMode, got["small_q.v"].Transform)
	require.EqualValues(t, 5000, queryOne(t, conn, "SELECT count(*) FROM q WHERE v IS NULL"))
}

func TestCodeWholeRowIndex(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE q (id int PRIMARY KEY, v text, other text);
INSERT INTO q SELECT i, CASE WHEN i=3000 THEN '12.50' ELSE (1000+i)::text END, i::text FROM generate_series(1,5000) i;
CREATE FUNCTION amount(q) RETURNS numeric IMMUTABLE LANGUAGE sql AS 'SELECT ($1).v::numeric';
CREATE INDEX ON q (amount(q));`)
	defer done()
	got := maskSampledTable(t, conn)
	require.True(t, got["q.other"].Column.ShapeBlocked)
	require.EqualValues(t, 5000, queryOne(t, conn, "SELECT count(*) FROM q WHERE v IS NULL AND other IS NULL"))
}

func TestBuiltinFormsOnCopy(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
CREATE TABLE indexed (ip varchar(15));
CREATE INDEX ON indexed ((ip::inet));
CREATE TABLE viewed (ip varchar(15));
CREATE TABLE computed (ip varchar(15), addr inet GENERATED ALWAYS AS (ip::inet) STORED NOT NULL);
CREATE TABLE contacts (ip varchar(15), ip_address varchar(15) NOT NULL,
 email varchar(30), home_email varchar(30) NOT NULL, work_email varchar(30) UNIQUE);
INSERT INTO indexed VALUES ('203.0.113.5');
INSERT INTO viewed TABLE indexed;
CREATE MATERIALIZED VIEW addresses AS SELECT ip::inet AS addr FROM viewed;
INSERT INTO computed (ip) TABLE indexed;
INSERT INTO contacts SELECT ip, ip, 'a@b.test', 'a@b.test', 'a@b.test' FROM indexed;
CREATE TABLE mixed (ip varchar(15), email varchar(30));
INSERT INTO mixed SELECT '203.0.113.5', 'a@b.test' FROM generate_series(1,3000);
INSERT INTO mixed VALUES ('::1','a+t@b.test');`)
	defer done()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	got, plan := planWithSample(t, masking.NewPostgresProber(conn), nil, tables...)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	require.Equal(t, "nullify", got["mixed.ip"].Transform)
	require.Equal(t, "nullify", got["mixed.email"].Transform)
	require.Empty(t, masking.DraftRules(tables, []masking.Assignment{got["mixed.ip"], got["contacts.email"]}))
	_, err = conn.Exec(ctx, `INSERT INTO contacts VALUES ('::1','::1','a+t@b.test','a+t@b.test','a+t@b.test')`)
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	result, err := exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.False(t, result.Refused)
	for _, tc := range []struct{ table, column, rule, input string }{
		{"indexed", "ip", "ip", "203.0.113.5"},
		{"viewed", "ip", "ip", "203.0.113.5"},
		{"computed", "ip", "ip", "203.0.113.5"},
		{"contacts", "ip", "ip", "203.0.113.5"},
		{"contacts", "ip_address", "ip", "203.0.113.5"},
		{"contacts", "email", "email", "a@b.test"},
		{"contacts", "home_email", "email", "a@b.test"},
		{"contacts", "work_email", "email", "a@b.test"},
	} {
		a := got[tc.table+"."+tc.column]
		require.Equal(t, tc.rule, a.Transform, tc)
		want := apply(t, tc.rule, masking.Column{Link: a.Link}, tc.input)
		var count int
		require.NoError(t, conn.QueryRow(ctx, "SELECT count(*) FROM "+tc.table+" WHERE "+tc.column+"=$1", want).Scan(&count))
		require.Positive(t, count, tc)
	}
	require.EqualValues(t, 1, queryOne(t, conn, "SELECT count(*) FROM addresses, viewed WHERE addr=ip::inet"))
	require.EqualValues(t, 2, queryOne(t, conn, `SELECT count(*) FROM contacts
 WHERE ip::inet << inet '192.0.2.0/24' AND ip_address=ip
 AND email ~ '^[a-z0-9]{13}@example[.]test$' AND home_email=email AND work_email=email`))
	require.EqualValues(t, 3001, queryOne(t, conn, "SELECT count(*) FROM mixed WHERE ip IS NULL AND email IS NULL"))
}

func TestShortBuiltinCopy(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE TABLE contacts (id int PRIMARY KEY, workemail varchar(20) NOT NULL, work_email varchar(30) NOT NULL UNIQUE,
 email varchar(31) NOT NULL, photo_url varchar(20), firstname varchar(2) NOT NULL);
INSERT INTO contacts VALUES (1,'x@y.test','x+t@y.test','x+t@y.test','https://x.test','AB');`)
	defer done()
	got := maskSampledTable(t, conn)
	require.Equal(t, "free_text", got["contacts.workemail"].Transform)
	require.Equal(t, "string_remap", got["contacts.work_email"].Transform)
	require.Equal(t, "email", got["contacts.email"].Transform)
	require.EqualValues(t, 1, queryOne(t, conn, `SELECT count(*) FROM contacts WHERE workemail <> 'x@y.test'
 AND work_email ~ '^[a-z]{16}$' AND length(email)=31 AND photo_url IS NULL AND firstname <> 'AB'`))
}

func TestNumberedCodeExpressionInputs(t *testing.T) {
	ctx := t.Context()
	conn, done := openLiveDatabase(t, `
CREATE TABLE bins (
  id int PRIMARY KEY, indexed_code text, filtered_code text, computed_code text,
  slot bigint GENERATED ALWAYS AS (computed_code::bigint) STORED,
  ordinary text, local_code text
) PARTITION BY RANGE (id);
CREATE TABLE bin_leaf PARTITION OF bins DEFAULT;
ALTER TABLE bin_leaf ADD CHECK (length(local_code) <= 8);
CREATE INDEX ON bin_leaf ((indexed_code::bigint));
CREATE INDEX ON bin_leaf (id) WHERE filtered_code::bigint > 0;
CREATE INDEX ON bin_leaf (ordinary);
INSERT INTO bins (id, indexed_code, filtered_code, computed_code, ordinary, local_code)
 SELECT i, i::text, i::text, i::text, i::text, i::text FROM generate_series(101,180) i;`)
	defer done()
	catalog, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	table := findTable(catalog, "bins")
	require.False(t, table.ColumnNamed("ordinary").ShapeBlocked)
	got, plan := planWithSample(t, masking.NewPostgresProber(conn), nil, table)
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	require.Equal(t, shapeMode, got["bins.ordinary"].Transform)
	for _, name := range []string{"indexed_code", "filtered_code", "computed_code", "local_code"} {
		require.True(t, table.ColumnNamed(name).ShapeBlocked, name)
		require.Equal(t, "nullify", got["bins."+name].Transform, name)
	}
	_, err = conn.Exec(ctx, `INSERT INTO bins (id, indexed_code, filtered_code, computed_code, ordinary, local_code)
 VALUES (181, '000000000000042', '000000000000042', '000000000000042', '181', 'TILE7X')`)
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	result, err := exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.False(t, result.Refused)
	require.Equal(t, int64(81), queryOne(t, conn, `SELECT count(*) FROM bins
 WHERE indexed_code IS NULL AND filtered_code IS NULL AND computed_code IS NULL
 AND slot IS NULL AND local_code IS NULL AND ordinary ~ '^[0-9]{3}$' AND ordinary <> id::text`))
}

package insights_test

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

// namesSchema is a database that sets lock_timeout, so that only the rule about the
// statement itself can speak.
func namesSchema() insights.Schema {
	return insights.Schema{
		LockTimeout: "3s",
		Rows:        map[string]int64{"orders": 10, "User": 7},
		Columns: map[string]string{
			"orders.created_at": "timestamp", "orders.legacy_id": "bpchar(36)", "orders.email": "varchar(64)",
			"orders.note": "text", "orders.total": "int4", "orders.type": "varchar(16)",
			"User.email": "varchar(64)", "User.createdAt": "timestamp",
		},
	}
}

func TestLint_ATypeChangeThatRewritesIsSaid(t *testing.T) {
	t.Parallel()
	for name, sql := range map[string]string{
		"a time zone worked out for every row": "ALTER TABLE orders ALTER COLUMN created_at TYPE timestamptz USING created_at AT TIME ZONE 'UTC'",
		"a precision, as Prisma writes it":     `ALTER TABLE "User" ALTER COLUMN "createdAt" SET DATA TYPE TIMESTAMPTZ(3)`,
		"char to text":                         "ALTER TABLE orders ALTER COLUMN legacy_id TYPE text",
		"char to varchar":                      "ALTER TABLE orders ALTER COLUMN legacy_id TYPE varchar(36)",
		"a value worked out for every row":     "ALTER TABLE orders ALTER COLUMN email TYPE text USING lower(email)",
		"the second change of two":             "ALTER TABLE orders ALTER COLUMN email TYPE text, ALTER COLUMN total TYPE bigint",
		"without the word COLUMN":              "ALTER TABLE orders ALTER total TYPE bigint",
		"a shorter varchar":                    "ALTER TABLE orders ALTER COLUMN email TYPE character varying(16)",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := insights.Lint(insights.Split("1.sql", sql), namesSchema(), 1000)
			require.Equal(t, []insights.Rule{insights.RuleAlterColumnType}, rulesIn(f))
		})
	}
}

func TestLint_ATypeChangeThatKeepsTheRowsIsNotAFinding(t *testing.T) {
	t.Parallel()
	for _, sql := range []string{
		"ALTER TABLE orders ALTER COLUMN email TYPE text",
		"ALTER TABLE orders ALTER COLUMN email TYPE text USING email::text",
		"ALTER TABLE orders ALTER COLUMN email TYPE text USING CAST(email AS text)",
		"ALTER TABLE orders ALTER COLUMN email TYPE character varying(128)",
		`ALTER TABLE "User" ALTER COLUMN "email" SET DATA TYPE TEXT`,
		`ALTER TABLE "public"."User" ALTER COLUMN "email" SET DATA TYPE VARCHAR(255)`,
		"SET timezone = 'UTC'; ALTER TABLE orders ALTER COLUMN created_at TYPE timestamptz",
		"SET TIME ZONE 'UTC'; ALTER TABLE orders ALTER COLUMN created_at TYPE timestamp with time zone",
		"ALTER TABLE orders ALTER COLUMN email TYPE pg_catalog.text USING orders.email",
		`ALTER TABLE orders ALTER COLUMN email TYPE text USING "public"."orders"."email"`,
		"ALTER TABLE orders ALTER COLUMN email TYPE text USING orders.email::text",
		"ALTER TABLE orders ALTER COLUMN note TYPE varchar",
		"ALTER TABLE orders ALTER COLUMN note TYPE citext",
		`ALTER TABLE orders ALTER COLUMN note TYPE text COLLATE "C"`,
	} {
		require.Empty(t, insights.Lint(insights.Split("1.sql", sql), namesSchema(), 1000), sql)
	}
}

// The rows stay, and an index on the column does not: Postgres builds it again while nobody can
// use the table.
func TestLint_ANewOrderBuildsTheIndexAgain(t *testing.T) {
	t.Parallel()
	for sql, again := range map[string]bool{
		"ALTER TABLE orders ALTER COLUMN note TYPE citext":                                  true,
		`ALTER TABLE orders ALTER note TYPE text COLLATE "C"`:                               true,
		"SET timezone = 'UTC'; ALTER TABLE orders ALTER COLUMN created_at TYPE timestamptz": true,
		"ALTER TABLE orders ALTER COLUMN note TYPE varchar":                                 false,
		"ALTER TABLE orders ALTER COLUMN created_at TYPE timestamp(6)":                      false,
	} {
		schema := namesSchema()
		schema.IndexesUsing = map[string][]string{"orders.note": {"orders_note_idx"}, "orders.created_at": {"orders_note_idx"}}
		found := insights.Lint(insights.Split("1.sql", sql), schema, 1000)
		if !again {
			require.Empty(t, found, sql)
			continue
		}
		require.Equal(t, []insights.Rule{insights.RuleAlterColumnType}, rulesIn(found), sql)
		require.Contains(t, found[0].Detail, "builds orders_note_idx again under an ACCESS EXCLUSIVE lock", sql)
	}
}

// Nobody knows the time zone of the session in production, so the file has to say it.
func TestLint_AZoneThatNobodyKnowsIsSaid(t *testing.T) {
	t.Parallel()
	for _, before := range []string{"", "SET timezone = 'Asia/Tokyo'; ", "SET timezone = 'UTC'; RESET timezone; ", "SET LOCAL timezone = 'UTC'; COMMIT; ",
		"SET LOCAL timezone = 'UTC'; ", "SET timezone = 'UTC'; SELECT set_config('TimeZone', 'Asia/Tokyo', false); ", "SET timezone = 'UTC'; SET TIME ZONE INTERVAL '-08:00' HOUR TO MINUTE; ",
		`SET timezone = 'UTC'; SET "timezone" = 'Asia/Tokyo'; `, "SET timezone = 'UTC'; ROLLBACK; "} {
		for _, name := range []string{"timestamptz", "timestamp with time zone"} {
			found := insights.Lint(insights.Split("1.sql", before+"ALTER TABLE orders ALTER COLUMN created_at TYPE "+name), namesSchema(), 1000)
			require.Equal(t, []insights.Rule{insights.RuleAlterColumnType}, rulesIn(found), before+name)
			require.Contains(t, found[0].Fix, "SET timezone = 'UTC'")
		}
	}
	found := insights.Lint(append(insights.Split("1.sql", "SET timezone = 'UTC'"),
		insights.Split("2.sql", "ALTER TABLE orders ALTER COLUMN created_at TYPE timestamptz")...), namesSchema(), 1000)
	require.Len(t, found, 1, "another file can be another session")
}

func TestLint_ANameIsNotAKeyword(t *testing.T) {
	t.Parallel()
	for sql, want := range map[string]insights.Rule{
		"ALTER TABLE orders ALTER COLUMN type SET NOT NULL":                                insights.RuleSetNotNull,
		"ALTER TABLE orders ADD CONSTRAINT payments_checkout_id_key UNIQUE (checkout_id)":  insights.RuleUniqueConstraint,
		`ALTER TABLE orders ADD CONSTRAINT "payments_checkout_id_key" UNIQUE ("checkout")`: insights.RuleUniqueConstraint,
		"ALTER TABLE orders ADD COLUMN is_default boolean NOT NULL":                        insights.RuleNotNullNoDefault,
		`ALTER TABLE "orders" ADD COLUMN "isDefault" BOOLEAN NOT NULL`:                     insights.RuleNotNullNoDefault,
		"CREATE INDEX concurrently_idx ON orders (total)":                                  insights.RuleIndexNotConcurrent,
		"DROP INDEX not_concurrently_idx":                                                  insights.RuleDropIndexNotConcurrent,
	} {
		require.Equal(t, []insights.Rule{want},
			rulesIn(insights.Lint(insights.Split("1.sql", sql), namesSchema(), 1000)), sql)
	}
	for _, sql := range []string{
		"ALTER TABLE orders ALTER COLUMN type SET DEFAULT 'web'",
		"ALTER TABLE orders ALTER COLUMN type DROP NOT NULL",
		"ALTER TABLE orders ADD COLUMN unique_visitors int",
		"ALTER TABLE orders ADD COLUMN check_in_at timestamptz",
		"ALTER TABLE orders ADD CONSTRAINT payments_checkout_id_key UNIQUE USING INDEX payments_checkout_id_key",
	} {
		require.Empty(t, insights.Lint(insights.Split("1.sql", sql), namesSchema(), 1000), sql)
	}
}

func TestLint_AQuotedTableKeepsItsName(t *testing.T) {
	t.Parallel()
	for _, sql := range []string{
		`ALTER TABLE "User" ALTER COLUMN "email" SET NOT NULL`,
		`ALTER TABLE "public"."User" ALTER COLUMN "email" SET NOT NULL`,
		`CREATE INDEX "User_email_idx" ON "User"("email")`,
		`DROP TABLE "public"."User"`,
		`VACUUM (FULL) "User"`,
		`REINDEX TABLE "User"`,
	} {
		f := insights.Lint(insights.Split("1.sql", sql), namesSchema(), 1000)
		require.Len(t, f, 1, sql)
		require.Equal(t, "User", f[0].Table, sql)
		require.EqualValues(t, 7, f[0].Rows, sql)
	}
}

// The second half of the safe form is the one that everybody can go on working beside.
func TestLint_ValidatingAConstraintNeedsNoTimeout(t *testing.T) {
	t.Parallel()
	s := namesSchema()
	s.LockTimeout = "0"
	require.Empty(t, insights.Lint(insights.Split("1.sql", "ALTER TABLE orders VALIDATE CONSTRAINT orders_total_check"), s, 1000))
}

// ON CONFLICT DO UPDATE SET, FOR UPDATE SKIP LOCKED and the like change no table called "set" or
// "skip". The first statement takes a lock, so a change of rows after it would be a finding.
func TestLint_AWordAfterUpdateIsNoTable(t *testing.T) {
	t.Parallel()
	const lock = "ALTER TABLE orders ADD COLUMN a int; "
	for _, sql := range []string{
		"WITH v AS (SELECT 5 AS id) INSERT INTO users (id) SELECT id FROM v ON CONFLICT (id) DO UPDATE SET email = excluded.email",
		"WITH v AS (SELECT id FROM users WHERE id = 1 FOR UPDATE SKIP LOCKED) SELECT count(*) FROM v",
		"WITH v AS (SELECT id FROM users FOR NO KEY UPDATE) SELECT count(*) FROM v",
		"INSERT INTO users (id) VALUES (5) ON CONFLICT (id) DO UPDATE SET email = 'x'",
	} {
		require.Empty(t, insights.Lint(insights.Split("1.sql", lock+sql), namesSchema(), 1000), sql)
	}
	f := insights.Lint(insights.Split("1.sql", lock+"WITH v AS (SELECT 5 AS id) UPDATE users SET email = 'x' FROM v WHERE users.id = v.id"), namesSchema(), 1000)
	require.Equal(t, []insights.Rule{insights.RuleBackfillWithDDL}, rulesIn(f))
	require.Equal(t, "users", f[0].Table)
}

func TestLint_ATenantColumnInQuotesCountsToo(t *testing.T) {
	t.Parallel()
	for _, sql := range []string{`ALTER TABLE invoices DROP COLUMN account_id`, `ALTER TABLE "invoices" DROP COLUMN "account_id"`} {
		require.Equal(t, []insights.Rule{insights.RuleTenantColumnRemoved}, rulesIn(insights.Lint(insights.Split("1.sql", sql), namesSchema(), 1000)), sql)
	}
}

// A text between dollar signs, a comment in a block, brackets and a coded name hide no table.
func TestLint_WhatStandsBeforeANameHidesNothing(t *testing.T) {
	t.Parallel()
	for sql, want := range map[string]string{
		`ALTER TABLE orders ADD COLUMN size text DEFAULT $$"$$, DROP COLUMN org_id`:                  "orders",
		"DO $$ BEGIN -- 5\" pipes\n ALTER TABLE orders DISABLE ROW LEVEL SECURITY; END $$":           "orders",
		"DO $$ BEGIN RAISE NOTICE '5\" pipe'; ALTER TABLE orders DISABLE ROW LEVEL SECURITY; END $$": "orders",
		"TRUNCATE ONLY (orders)":                                                   "orders",
		"CLUSTER (VERBOSE) orders USING orders_pkey":                               "orders",
		"ALTER TABLE orders * ALTER COLUMN total TYPE bigint":                      "orders",
		`CREATE TABLE U&"a\0062" (id int); CREATE INDEX ON U&"order\0073" (total)`: "orders",
		`DROP TABLE U&"order\0073"`:                                                "orders",
		`ALTER TABLE U&"order!0073" UESCAPE '!' DROP COLUMN org_id`:                "orders",
		`ALTER TABLE U&"app".orders ADD CONSTRAINT U&"c" CHECK (total > 0)`:        "orders",
		`DROP TABLE U&"order\00"`:                                                  "",
	} {
		found := insights.Lint(insights.Split("1.sql", sql), namesSchema(), 1000)
		require.Len(t, found, 1, sql)
		require.Equal(t, want, found[0].Table, sql)
	}
}

// A lock on a table that the same file creates makes nobody wait. A new foreign key still locks
// the other table.
func TestLint_ANewTableIsNotInUse(t *testing.T) {
	t.Parallel()
	const made = `CREATE TABLE "Plan" (id bigint, org_id bigint); `
	untimed := func(rows map[string]int64) insights.Schema {
		schema := namesSchema()
		schema.LockTimeout, schema.Rows = "", rows
		return schema
	}
	for _, sql := range []string{
		`ALTER TABLE "Plan" ADD b int NOT NULL`,
		`ALTER TABLE "Plan" ALTER id SET DEFAULT 1, ALTER id DROP DEFAULT`,
		`CREATE INDEX ON "Plan" (id); COMMIT`,
		`ALTER TABLE "Plan" ALTER COLUMN id TYPE text, ALTER COLUMN id SET NOT NULL, ADD CHECK (id > ''), ADD UNIQUE (id), ADD PRIMARY KEY (id)`,
		`CREATE INDEX ON "Plan" (id)`,
		`CREATE INDEX ON "Plan" (id); WITH v AS (SELECT 1 AS id) UPDATE "Plan" SET id = 2 FROM v`,
	} {
		// It is so whatever else the copy has.
		for _, rows := range []map[string]int64{nil, {"orders": 10}} {
			require.Empty(t, insights.Lint(insights.Split("1.sql", made+sql), untimed(rows), 1000), sql)
		}
		require.NotEmpty(t, insights.Lint(insights.Split("1.sql", made+sql), untimed(map[string]int64{"Plan": 0}), 1000), "the database has it: %s", sql)
		require.NotEmpty(t, insights.Lint(append(insights.Split("1.sql", made), insights.Split("2.sql", sql)...), untimed(nil), 1000),
			"production can have run the first file: %s", sql)
		for _, other := range []string{
			`CREATE TABLE IF NOT EXISTS "Plan" (id bigint); `, `CREATE TEMP TABLE "Plan" (id bigint); `, `CREATE TABLE app."Plan" (id bigint); `,
			`CREATE TABLE plan (id bigint); `, `CREATE TABLE "Plan" AS SELECT 1 AS id; `, `CREATE TABLE "Plan" PARTITION OF orders DEFAULT; `,
			`BEGIN; CREATE TABLE "Plan" (id bigint); ROLLBACK; `, `CREATE TABLE "Plan" (id bigint); ALTER TABLE "Plan" RENAME TO p; ALTER TABLE orders RENAME TO "Plan"; `,
			`CREATE TABLE "Plan" (id bigint); DROP TABLE "Plan"; `, `SET search_path = app; CREATE TABLE "Plan" (id bigint); `,
			`DO $$ BEGIN CREATE TABLE "Plan" (id bigint); END $$; `, `CREATE TABLE public."Plan" (id bigint); `,
			// The file has something in it that can change what the name stands for, or who sees the table.
			made + `COMMIT; `, made + `DO $$ BEGIN END $$; `, made + `CREATE FUNCTION f() RETURNS int LANGUAGE sql AS 'SELECT 1'; `,
			made + `SELECT f(); `, made + `ALTER TABLE orders INHERIT "Plan"; `, made + `ALTER TABLE orders RENAME TO o; `,
			made + `SET ROLE app; `, made + `RESET ALL; `, made + `ALTER SCHEMA public RENAME TO p; `, made + `ALTER SEQUENCE s OWNED BY "Plan".id; `,
			made + `CREATE TRIGGER t BEFORE INSERT ON orders EXECUTE FUNCTION f(); `,
		} {
			require.NotEmpty(t, insights.Lint(insights.Split("1.sql", other+sql), untimed(nil), 1000), other+sql)
		}
	}
	for sql, want := range map[string][]insights.Rule{
		made + `ALTER TABLE "Plan" ADD FOREIGN KEY (id) REFERENCES users (id)`:                                           {insights.RuleNoLockTimeout, insights.RuleForeignKeyNotValid},
		made + `ALTER TABLE "Plan" DROP COLUMN id`:                                                                       {insights.RuleNoLockTimeout},
		made + `ALTER TABLE "Plan" RENAME COLUMN id TO key`:                                                              {insights.RuleNoLockTimeout, insights.RuleRenameColumnInUse},
		`CREATE TABLE l (o int REFERENCES orders (id)); ALTER TABLE l ALTER o TYPE bigint`:                               {insights.RuleNoLockTimeout, insights.RuleAlterColumnType},
		`CREATE TABLE l (o int REFERENCES orders (id)); CREATE INDEX ON l (o)`:                                           {},
		`CREATE TABLE l (o int REFERENCES orders (id)); ALTER TABLE l ALTER o SET NOT NULL; UPDATE orders SET total = 1`: {insights.RuleNoLockTimeout, insights.RuleSetNotNull, insights.RuleBackfillWithDDL},
		made + `ALTER TABLE "Plan" ADD COLUMN u bigint REFERENCES users (id)`:                                            {insights.RuleNoLockTimeout},
		made + `ALTER TABLE orders ALTER COLUMN total TYPE bigint`:                                                       {insights.RuleNoLockTimeout, insights.RuleAlterColumnType},
		made + `INSERT INTO "Plan" SELECT 1; ALTER TABLE "Plan" ADD COLUMN b int NOT NULL`:                               {insights.RuleNoLockTimeout, insights.RuleNotNullNoDefault},
		made + `ALTER TABLE "Plan" DROP COLUMN "org_id"`:                                                                 {insights.RuleNoLockTimeout, insights.RuleTenantColumnRemoved},
		made + `ALTER TABLE "Plan" DISABLE ROW LEVEL SECURITY`:                                                           {insights.RuleNoLockTimeout, insights.RuleRLSDisabled},
		`SET search_path = ''; CREATE TABLE public.p (id int); CREATE INDEX ON public.p (id)`:                            {insights.RuleNoLockTimeout, insights.RuleIndexNotConcurrent},
		`CREATE TABLE p (id int); CREATE INDEX ON app.p (id)`:                                                            {insights.RuleNoLockTimeout, insights.RuleIndexNotConcurrent},
		`CREATE TABLE p (id int); ALTER TABLE ONLY (app.p) ALTER id SET NOT NULL`:                                        {insights.RuleNoLockTimeout, insights.RuleSetNotNull},
	} {
		require.Equal(t, want, rulesIn(insights.Lint(insights.Split("1.sql", sql), untimed(map[string]int64{"orders": 10}), 1000)), sql)
	}
}

// A new number for each row and the key on it are one change, and one finding.
func TestLint_APrimaryKeyBuildsItsIndex(t *testing.T) {
	t.Parallel()
	const swap = `ALTER TABLE orders DROP CONSTRAINT orders_pkey, ADD COLUMN "newId" SERIAL NOT NULL, ADD CONSTRAINT orders_pkey PRIMARY KEY ("newId")`
	found := insights.Lint(insights.Split("1.sql", swap), namesSchema(), 1000)
	require.Equal(t, []insights.Rule{insights.RuleUniqueConstraint}, rulesIn(found))
	require.Contains(t, found[0].Detail, "writes the whole table again first")
	found = insights.Lint(insights.Split("1.sql", "ALTER TABLE orders ADD PRIMARY KEY (total)"), namesSchema(), 1000)
	require.Equal(t, []insights.Rule{insights.RuleUniqueConstraint}, rulesIn(found))
	require.NotContains(t, found[0].Detail, "writes the whole table")
	require.Empty(t, insights.Lint(insights.Split("1.sql", "ALTER TABLE orders ADD CONSTRAINT k PRIMARY KEY USING INDEX k"), namesSchema(), 1000))
}

func TestLint_EveryDroppedColumnIsLookedAt(t *testing.T) {
	t.Parallel()
	for _, sql := range []string{
		`ALTER TABLE invoices DROP COLUMN note, DROP COLUMN account_id`,
		`ALTER TABLE invoices ADD COLUMN note text, DROP IF EXISTS "account_id" CASCADE`,
	} {
		require.Equal(t, []insights.Rule{insights.RuleTenantColumnRemoved}, rulesIn(insights.Lint(insights.Split("1.sql", sql), namesSchema(), 1000)), sql)
	}
	require.Empty(t, insights.Lint(insights.Split("1.sql", `ALTER TABLE invoices DROP CONSTRAINT account_id`), namesSchema(), 1000))
}

// Postgres does not refuse these, it writes the whole table again.
func TestLint_AValueForEveryRowWritesTheTableAgain(t *testing.T) {
	t.Parallel()
	for sql, want := range map[string]insights.Rule{
		"ALTER TABLE orders ADD COLUMN n BIGSERIAL NOT NULL":                         insights.RuleTableRewrite,
		"ALTER TABLE orders ADD n int GENERATED ALWAYS AS IDENTITY":                  insights.RuleTableRewrite,
		"ALTER TABLE orders ADD COLUMN n int GENERATED ALWAYS AS (total * 2) STORED": insights.RuleTableRewrite,
		"ALTER TABLE orders ADD COLUMN n bigserial PRIMARY KEY":                      insights.RuleUniqueConstraint,
		"ALTER TABLE orders ADD COLUMN n uuid PRIMARY KEY DEFAULT gen_random_uuid()": insights.RuleUniqueConstraint,
		`ALTER TABLE orders ADD COLUMN "isPaid" boolean NOT NULL, ADD COLUMN n int`:  insights.RuleNotNullNoDefault,
	} {
		found := insights.Lint(insights.Split("1.sql", sql), namesSchema(), 1000)
		require.Equal(t, []insights.Rule{want}, rulesIn(found), sql)
		require.NotEmpty(t, found[0].Fix, sql)
	}
	require.Empty(t, insights.Lint(insights.Split("1.sql", "ALTER TABLE orders ADD COLUMN identity int, ADD COLUMN stored int"), namesSchema(), 1000))
}

// What an earlier statement did to the column is not in the database yet.
func TestLint_ATypeThatIsNotCertainIsSaid(t *testing.T) {
	t.Parallel()
	const longer = "ALTER TABLE orders ALTER COLUMN email TYPE varchar(255)"
	require.Empty(t, insights.Lint(insights.Split("1.sql", longer), namesSchema(), 1000))
	for _, before := range []string{
		longer, "ALTER TABLE orders RENAME COLUMN email TO old", "ALTER TABLE users RENAME TO orders", "ALTER TABLE orders DROP COLUMN email, ADD COLUMN email text",
		"DROP TABLE orders; CREATE TABLE orders (email text)", "DO $$ BEGIN ALTER TABLE orders ALTER COLUMN email TYPE text; END $$", "ALTER TABLE app.orders SET SCHEMA public",
	} {
		stmts := append(insights.Split("1.sql", before), insights.Split("2.sql", longer)...)
		found := insights.Lint(stmts, namesSchema(), 1000)
		require.Equal(t, insights.RuleAlterColumnType, found[len(found)-1].Rule, before)
		require.Equal(t, "2.sql", found[len(found)-1].Migration, before)
	}
	for _, name := range []string{"interval", "bpchar(5)", "char", "email", "varchar[]"} {
		schema := namesSchema()
		schema.Columns["orders.email"] = name
		require.Len(t, insights.Lint(insights.Split("1.sql", "ALTER TABLE orders ALTER COLUMN email TYPE "+name), schema, 1000), 1, name)
	}
}

// A lock on a table in use lasts until the file is done, so what comes after it makes people wait.
func TestLint_ANewTableBesideALockAndAChangeOfRows(t *testing.T) {
	t.Parallel()
	const made, index = "CREATE TABLE n (id int, o int); ", "CREATE INDEX ON n (o)"
	for sql, speaks := range map[string]bool{
		made + "INSERT INTO n SELECT 1, 1; " + index:                                           false,
		made + "CREATE TABLE m (a int REFERENCES n (id)); INSERT INTO n SELECT 1, 1; " + index: false,
		made + "ALTER TABLE orders ADD COLUMN x int; " + index:                                 false,
		made + "CREATE TYPE k AS ENUM ('a'); CREATE TABLE m (a int REFERENCES orders (id) ON DELETE CASCADE ON UPDATE CASCADE); CREATE POLICY p ON n AS PERMISSIVE FOR INSERT WITH CHECK (true); " + index: false,
		made + "ALTER TABLE orders ADD COLUMN x int; INSERT INTO n SELECT 1, 1; " + index:                                                                                                                  true,
		made + "INSERT INTO n SELECT 1, 1; " + index + "; ALTER TABLE orders ADD COLUMN x int":                                                                                                             true,
		made + "CREATE TABLE m (a int REFERENCES orders (id)); COPY n FROM STDIN; " + index:                                                                                                                true,
		made + "CREATE TABLE m (a int REFERENCES orders (id)); UPDATE users SET id = 1; " + index:                                                                                                          true,
		made + "CREATE POLICY p ON orders USING (true); DELETE FROM users WHERE id = 1; " + index:                                                                                                          true,
		made + "DROP INDEX i; WITH x AS (SELECT 1) INSERT INTO n SELECT 1, 1; " + index:                                                                                                                    true,
		made + "CREATE TABLE m PARTITION OF orders DEFAULT; INSERT INTO n SELECT 1, 1; " + index:                                                                                                           true,
		made + "CREATE TABLE m (a int REFERENCES orders (id)); CREATE TABLE c AS SELECT * FROM users; " + index:                                                                                            true,
	} {
		found := rulesIn(insights.Lint(insights.Split("1.sql", sql), namesSchema(), 1000))
		require.Equal(t, speaks, slices.Contains(found, insights.RuleIndexNotConcurrent), sql)
	}
}

// The database does not have the index of an earlier statement yet, and Postgres builds it again
// all the same. Its name is said, so that nobody has to look for it.
func TestLint_AnIndexOfAnEarlierStatementCountsToo(t *testing.T) {
	t.Parallel()
	const citext, longer = "ALTER TABLE orders ALTER COLUMN note TYPE citext", "ALTER TABLE orders ALTER COLUMN email TYPE varchar(128)"
	for _, tc := range []struct{ before, change, name string }{
		{"CREATE INDEX CONCURRENTLY n ON orders (note)", citext, "n"},
		{`CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS "N" ON public."orders" USING btree ("note")`, citext, "N"},
		{"CREATE INDEX CONCURRENTLY ON orders (total) INCLUDE (note)", citext, "the index that an earlier statement adds"},
		{"ALTER TABLE orders ADD CONSTRAINT once UNIQUE (total, note)", citext, "once"},
		{"ALTER TABLE orders ADD PRIMARY KEY (note)", citext, "the index that an earlier statement adds"},
		{"ALTER TABLE orders ADD CONSTRAINT apart EXCLUDE USING btree (note WITH =)", citext, "apart"},
		{"CREATE INDEX CONCURRENTLY n ON orders (total) WHERE email <> ''", longer, "n"},
		{"CREATE INDEX CONCURRENTLY n ON orders (lower(email))", longer, "n"},
	} {
		found := insights.Lint(append(insights.Split("1.sql", tc.before), insights.Split("2.sql", tc.change)...), namesSchema(), 1000)
		require.NotEmpty(t, found, tc.before)
		last := found[len(found)-1]
		require.Equal(t, "2.sql", last.Migration, tc.before)
		require.Equal(t, insights.RuleAlterColumnType, last.Rule, tc.before)
		require.Contains(t, last.Detail, "Postgres builds "+tc.name+" again", tc.before)
	}
	for before, change := range map[string]string{
		"CREATE INDEX CONCURRENTLY n ON orders (email)":  longer, // a longer one keeps the index
		"CREATE INDEX CONCURRENTLY n ON orders (total)":  citext,
		"CREATE INDEX CONCURRENTLY n ON invoices (note)": citext,
		// An index that is gone again is not built.
		"CREATE INDEX CONCURRENTLY n ON orders (note); DROP INDEX CONCURRENTLY IF EXISTS other, public.n":                                              citext,
		"CREATE INDEX CONCURRENTLY n ON orders (lower(email)); DROP INDEX CONCURRENTLY n":                                                              longer,
		"ALTER TABLE orders ADD CONSTRAINT n UNIQUE USING INDEX o; CREATE INDEX CONCURRENTLY n ON orders (note); ALTER TABLE orders DROP CONSTRAINT n": citext,
	} {
		schema := namesSchema()
		schema.IndexesUsing = map[string][]string{}
		require.Empty(t, insights.Lint(append(insights.Split("1.sql", before), insights.Split("2.sql", change)...), schema, 1000), before)
		require.Empty(t, schema.IndexesUsing, "what one run reads is not there for the next")
	}
}

// The index of an earlier statement is found under the name of its table, also when a function with
// a schema in front stands in it.
func TestLint_ADroppedIndexOfAnEarlierStatementNamesItsTable(t *testing.T) {
	t.Parallel()
	for range 20 { // a map has another order every time
		found := insights.Lint(insights.Split("1.sql", "CREATE INDEX CONCURRENTLY n ON orders (app.f(email, 'x')); DROP INDEX n"), namesSchema(), 1000)
		require.Equal(t, []insights.Rule{insights.RuleDropIndexNotConcurrent}, rulesIn(found))
		require.Equal(t, "orders", found[0].Table)
	}
}

// Two actions of one statement can break the same rule, and only one is said: the one that costs most.
func TestLint_TheWorseOfTwoIsSaid(t *testing.T) {
	t.Parallel()
	schema := namesSchema()
	schema.Checks = map[string][]string{"orders.email": {"short"}}
	schema.IndexesUsing = map[string][]string{"orders.note": {"orders_note_idx"}}
	for _, tc := range []struct{ one, two, says string }{
		{"ALTER COLUMN email TYPE varchar(128)", "ALTER COLUMN total TYPE bigint", "Changing a column to bigint rewrites the whole table"},
		{"ALTER COLUMN note TYPE citext", "ALTER COLUMN total TYPE bigint", "Changing a column to bigint rewrites the whole table"},
		{"ALTER COLUMN created_at TYPE timestamptz", "ALTER COLUMN total TYPE bigint", "Changing a column to bigint rewrites the whole table"},
		{"ADD UNIQUE (email)", "ADD COLUMN n bigserial PRIMARY KEY", "writes the whole table again first"},
	} {
		for _, sql := range []string{tc.one + ", " + tc.two, tc.two + ", " + tc.one} {
			found := insights.Lint(insights.Split("1.sql", "ALTER TABLE orders "+sql), schema, 1000)
			require.Len(t, found, 1, sql)
			require.Contains(t, found[0].Detail, tc.says, sql)
		}
	}
}

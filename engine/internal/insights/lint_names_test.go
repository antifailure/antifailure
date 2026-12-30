package insights_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

// statements are one for each thing the lint reads a name for: {t} is a table, {c} one of
// its columns that a view and an index use, and {i} that index.
var statements = []struct {
	sql  string
	rule insights.Rule
}{
	{`ALTER TABLE {t} ALTER COLUMN {c} TYPE bigint`, insights.RuleAlterColumnType},
	{`ALTER TABLE ONLY {t} ALTER COLUMN {c} SET DATA TYPE bigint`, insights.RuleAlterColumnType},
	{`ALTER TABLE {t} ALTER COLUMN {c} SET NOT NULL`, insights.RuleSetNotNull},
	{`ALTER TABLE {t} ADD COLUMN paid boolean NOT NULL`, insights.RuleNotNullNoDefault},
	{`ALTER TABLE {t} ADD CONSTRAINT k FOREIGN KEY ({c}) REFERENCES users(id)`, insights.RuleForeignKeyNotValid},
	{`ALTER TABLE {t} ADD CONSTRAINT k CHECK ({c} > 0)`, insights.RuleCheckNotValid},
	{`ALTER TABLE {t} ADD CONSTRAINT k UNIQUE ({c})`, insights.RuleUniqueConstraint},
	{`ALTER TABLE {t} RENAME COLUMN {c} TO amount`, insights.RuleRenameColumnInUse},
	{`ALTER TABLE {t} RENAME {c} TO amount`, insights.RuleRenameColumnInUse},
	{`ALTER TABLE IF EXISTS {t} DROP COLUMN IF EXISTS {c}`, insights.RuleDropColumnInView},
	{`ALTER TABLE {t} DROP COLUMN {c},DROP COLUMN note`, insights.RuleDropColumnInView},
	{`ALTER TABLE {t} DISABLE ROW LEVEL SECURITY`, insights.RuleRLSDisabled},
	{`CREATE INDEX i ON {t}({c})`, insights.RuleIndexNotConcurrent},
	{`CREATE UNIQUE INDEX ON ONLY {t} USING btree ({c})`, insights.RuleIndexNotConcurrent},
	{`CREATE INDEX "sorted on other,day" ON {t} ({c})`, insights.RuleIndexNotConcurrent},
	{`CREATE POLICY p ON {t} USING (true)`, insights.RuleRLSPolicyPermissive},
	{`GRANT SELECT ON TABLE {t} TO PUBLIC`, insights.RuleBroadGrant},
	{`DROP TABLE IF EXISTS {t} CASCADE`, insights.RuleDropTable},
	{`DROP TABLE {t}, other`, insights.RuleDropTable},
	{`TRUNCATE TABLE ONLY {t}`, insights.RuleTruncate},
	{`TRUNCATE {t},other`, insights.RuleTruncate},
	{`TRUNCATE ONLY ({t}), other`, insights.RuleTruncate},
	{`ALTER TABLE ONLY ( {t} ) ALTER COLUMN {c} SET NOT NULL`, insights.RuleSetNotNull},
	{`CLUSTER {t} USING {i}`, insights.RuleCluster},
	{`CLUSTER (VERBOSE) {t} USING {i}`, insights.RuleCluster},
	{`DROP INDEX IF EXISTS {i}`, insights.RuleDropIndexNotConcurrent},
	{`REINDEX (VERBOSE) TABLE {t}`, insights.RuleReindexNotConcurrent},
	{`REINDEX INDEX {i}`, insights.RuleReindexNotConcurrent},
	{`VACUUM FULL VERBOSE {t}`, insights.RuleVacuumFull},
	{`VACUUM (FULL, ANALYZE) {t}`, insights.RuleVacuumFull},
	{`ALTER TABLE {t} ADD COLUMN paid boolean; UPDATE {t} SET paid = true`, insights.RuleBackfillWithDDL},
	{`ALTER TABLE {t} ADD COLUMN paid boolean; DELETE FROM {t} WHERE {c} = 0`, insights.RuleBackfillWithDDL},
	{`REINDEX TABLE {t}; UPDATE {t} SET {c} = 0`, insights.RuleBackfillWithDDL},
}

// Prisma and Drizzle put every name in quotes. The lint read those in capitals, so it said
// that a table of 900,000 rows holds about 0, and did not know that a view uses the column
// that goes.
func TestLint_ATableIsTheSameOneInQuotes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		table, column, index string
		spelled              [][3]string
	}{
		{"orders", "total", "orders_total", [][3]string{
			{`orders`, `total`, `orders_total`},
			{`public.Orders`, `TOTAL`, `public.orders_total`},
			{`"orders"`, `"total"`, `"orders_total"`},
			{`public."orders"`, `"total"`, `public."orders_total"`},
			{`"public"."orders"`, `"total"`, `"public"."orders_total"`},
		}},
		{"Order", "totalCents", "Order_totalCents_idx", [][3]string{
			{`"Order"`, `"totalCents"`, `"Order_totalCents_idx"`},
			{`"public"."Order"`, `"totalCents"`, `"public"."Order_totalCents_idx"`},
		}},
		{"Übersicht-2", "größe", "Größe", [][3]string{{`"Übersicht-2"`, `"größe"`, `"Größe"`}}},
	} {
		schema := insights.Schema{
			Rows:         map[string]int64{c.table: 900_000, "other": 3},
			Columns:      map[string]string{c.table + "." + c.column: "int4"},
			ViewsUsing:   map[string][]string{c.table + "." + c.column: {"monthly_sales"}},
			IndexesUsing: map[string][]string{c.table + "." + c.column: {c.index}},
		}
		for _, spelled := range c.spelled {
			for _, statement := range statements {
				sql := strings.NewReplacer("{t}", spelled[0], "{c}", spelled[1], "{i}", spelled[2]).Replace(statement.sql)
				said := insights.Lint(insights.Split("1.sql", sql), schema, 1000)
				require.True(t, slices.ContainsFunc(said, func(f insights.LintFinding) bool { return f.Rule == statement.rule }),
					"%s: no %s", sql, statement.rule)
				for _, f := range said {
					require.Equal(t, c.table, f.Table, "%s: %s", sql, f.Rule)
					if f.Rule.Class() == insights.ClassAvailability { // the others count no rows
						require.EqualValues(t, 900_000, f.Rows, "%s: %s", sql, f.Rule)
					}
					require.NotContains(t, f.Detail, " 0 rows", sql)
					if f.Rule == insights.RuleRenameColumnInUse {
						require.Contains(t, f.Detail, "monthly_sales, "+c.index, sql)
					}
					if f.Rule == insights.RuleBackfillWithDDL {
						require.Contains(t, f.Detail, "takes on "+c.table+" is held", sql)
					}
				}
			}
		}
	}
}

// The rules look for their words in the whole statement, names included. That warns once too
// often, but it also warns about a primary key on unique_visitors, whose index is built under
// a lock. In quotes it is the same.
func TestLint_AWordInANameCountsTheSameInQuotes(t *testing.T) {
	t.Parallel()
	all := []string{
		`ALTER TABLE {t} ADD CONSTRAINT {i} PRIMARY KEY ({c})`,
		`ALTER TABLE {t} ADD COLUMN {i} serial NOT NULL, ALTER COLUMN {c} TYPE bigint`,
	}
	for _, statement := range statements {
		all = append(all, statement.sql)
	}
	found := 0
	for _, word := range []string{"unique", "default", "check", "cascade", "concurrently", "superuser", "plain"} {
		table, column, index := word+"_t", word+"_c", word+"_i"
		schema := insights.Schema{
			Rows:         map[string]int64{table: 900_000},
			Columns:      map[string]string{table + "." + column: "int4"},
			ViewsUsing:   map[string][]string{table + "." + column: {"monthly_sales"}},
			IndexesUsing: map[string][]string{table + "." + column: {index}},
		}
		for _, sql := range all {
			var said [2][]string
			for i, q := range []string{``, `"`} {
				written := strings.NewReplacer("{t}", q+table+q, "{c}", q+column+q, "{i}", q+index+q).Replace(sql)
				for _, f := range insights.Lint(insights.Split("1.sql", written), schema, 1000) {
					said[i] = append(said[i], string(f.Rule)+" "+strings.ReplaceAll(f.Detail, `"`, ""))
				}
			}
			require.Equal(t, said[0], said[1], "%s: %s", word, sql)
			found += len(said[0])
		}
	}
	require.Greater(t, found, 300)
}

// A name that is no plain word is not found in the database, but it is never cut into another
// one: whoever reads the finding, or decides whether it may be shown, sees the whole name.
func TestLint_AnOddNameStaysWhole(t *testing.T) {
	t.Parallel()
	for written, want := range map[string]string{
		`"parts,old"`: "PARTS,OLD", `"parts,old",other`: "PARTS,OLD", `"v1.0"`: "V1.0", `"public"."v1.0",other`: "V1.0", `"a(b"`: "A(B",
		`"say""hi"`: `say"hi`, `"1"",2"`: `1",2`, `"a.b"."c"`: "c", `orders,other`: "orders", `"orders",other`: "orders",
		`"public"."Line Items"`: `"line`,  // the words of a statement are cut at every space
		`items" ON "orders"`:    `items"`, // the end of such a name
		`U&"orders"`:            `u&"orders"`,
	} {
		for _, keyword := range []string{"DROP TABLE ", "TRUNCATE ", "DROP TABLE IF EXISTS "} {
			said := lintOne(t, keyword+written)
			require.NotEmpty(t, said, written)
			require.Equal(t, want, said[0].Table, keyword+written)
		}
	}
}

// The column that keeps customers apart is known by its name, in quotes too.
func TestLint_DroppingATenantColumnIsFoundInQuotes(t *testing.T) {
	t.Parallel()
	for _, sql := range []string{
		`ALTER TABLE "Order" DROP COLUMN "org_id"`,
		"ALTER TABLE \"Order\"\n  DROP\n    COLUMN \"org_id\"",
		`ALTER TABLE "public"."Order" DROP COLUMN IF EXISTS "org_id", ADD COLUMN "paid" boolean`,
	} {
		found := slices.ContainsFunc(lintOne(t, sql), func(f insights.LintFinding) bool {
			return f.Rule == insights.RuleTenantColumnRemoved && f.Table == "Order"
		})
		require.True(t, found, sql)
	}
}

// Whether a new type copies the table is not known for certain here, so in quotes nothing is
// called harmless but what was so before. The gate drops the warning when the rehearsal saw a
// short lock.
func TestLint_ATypeChangeInQuotesKeepsItsWarning(t *testing.T) {
	t.Parallel()
	for sql, warns := range map[string]bool{
		`ALTER TABLE users ALTER COLUMN code TYPE text`:                                  false,
		`ALTER TABLE users ADD COLUMN kind public."Status", ALTER COLUMN code TYPE text`: false,
		`ALTER TABLE users ALTER COLUMN code TYPE text USING "public"."users"."code"`:    false,
		`ALTER TABLE "users" ALTER COLUMN code TYPE text`:                                true,
		`ALTER TABLE users ALTER COLUMN "code" SET DATA TYPE text`:                       true,
		`ALTER TABLE users ALTER age TYPE text, ALTER COLUMN "code" TYPE text`:           true,
		"ALTER TABLE \"users\"\n  ALTER  COLUMN code\n  TYPE text":                       true,
		`ALTER TABLE "public"."users" ALTER COLUMN "code" SET DATA TYPE VARCHAR(300)`:    true,
		`ALTER TABLE "USERS" ALTER COLUMN "CODE" TYPE text`:                              false,
		`ALTER TABLE "public"."USERS" ALTER COLUMN "CODE" TYPE text`:                     true,
		`ALTER TABLE public."USERS" ALTER COLUMN "CODE" TYPE text`:                       true,
	} {
		said := insights.Lint([]insights.Statement{{Migration: "1.sql", SQL: sql}},
			insights.Schema{Columns: map[string]string{"users.code": "bpchar(10)", "USERS.CODE": "bpchar(10)"}, LockTimeout: "2s"}, 1000)
		require.Equal(t, warns, len(said) == 1 && said[0].Rule == insights.RuleAlterColumnType, sql)
	}
}

// A quote in a text begins no name, so it hides nothing of what comes after it.
func TestLint_AQuoteInATextHidesNothing(t *testing.T) {
	t.Parallel()
	for _, text := range []string{`'5"'`, `'5" or 6"'`, `E'\'"'`, `$$"$$`, `$size$5" pipe$size$`, `'"' || '"'`, `U&'5"'`, `'"a" "b'`} {
		for _, name := range []string{`org_id`, `"org_id"`} {
			sql := `alter table "Order" add column size text default ` + text + `, drop column ` + name
			found := slices.ContainsFunc(lintOne(t, sql), func(f insights.LintFinding) bool {
				return f.Rule == insights.RuleTenantColumnRemoved && f.Table == "Order"
			})
			require.True(t, found, sql)
		}
	}
	// In a block, whole statements come after the text.
	const off = `ALTER TABLE "Order" DISABLE ROW LEVEL SECURITY; `
	for _, block := range []string{
		`RAISE NOTICE '5" pipe'; ` + off, `RAISE NOTICE E'it\'s 5"'; ` + off, "-- don't use 5\" pipes\n" + off, "-- 5\" pipes\n" + off,
		`RAISE NOTICE '5" pipe'; ` + off + `RAISE NOTICE '6" pipe'; ALTER TABLE other DISABLE ROW LEVEL SECURITY; `,
		"-- 5\" pipes\n" + off + `ALTER TABLE other DISABLE ROW LEVEL SECURITY; `,
		`RAISE NOTICE 'next'; DROP VIEW "before alter table notes"; ` + off,
	} {
		said := lintOne(t, "DO $$ BEGIN "+block+"END $$")
		require.Len(t, said, 1, block)
		require.Equal(t, "Order", said[0].Table, block)
	}
}

// A role has a name like a table has.
func TestLint_NamesARoleAsItIsWritten(t *testing.T) {
	t.Parallel()
	for sql, want := range map[string]string{
		`ALTER ROLE App SUPERUSER`: "app", `ALTER ROLE "App" SUPERUSER`: "App", `CREATE ROLE "sales-team" WITH SUPERUSER`: "sales-team",
	} {
		said := lintOne(t, sql)
		require.Len(t, said, 1, sql)
		require.Equal(t, want, said[0].Table, sql)
	}
}

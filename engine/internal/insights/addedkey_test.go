package insights

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func keyFile(sql string) MigrationSet {
	return MigrationSet{Tool: ToolSQLDir, Migrations: []Migration{{Name: "002.sql", Version: "002", Path: "migrations/002.sql", SQL: sql}}}
}

func TestRolledBackKey(t *testing.T) {
	a, b := FailureTarget{"", "t", "a"}, FailureTarget{"", "t", "b"}
	c, d := FailureTarget{"", "u", "c"}, FailureTarget{"", "u", "d"}
	pk := FailureTarget{"", "u", ""}
	for _, tc := range []struct {
		name, sql      string
		foreign, added bool
		want           []FailureTarget
	}{
		{"named unique", "ALTER TABLE t ADD CONSTRAINT n UNIQUE (a,b)", false, false, []FailureTarget{a, b}},
		{"unnamed unique", "ALTER TABLE t ADD UNIQUE (a,b)", false, false, []FailureTarget{a, b}},
		{"primary", "ALTER TABLE t ADD PRIMARY KEY (a,b)", false, false, []FailureTarget{a, b}},
		{"named primary", "ALTER TABLE t ADD CONSTRAINT n PRIMARY KEY (b,a)", false, false, []FailureTarget{b, a}},
		{"index", "CREATE UNIQUE INDEX n ON t (a,b)", false, false, []FailureTarget{a, b}},
		{"options", "CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS n ON ONLY t USING btree (b,a)", false, false, []FailureTarget{b, a}},
		{"named among several", "ALTER TABLE t ADD CONSTRAINT x UNIQUE(b), ADD CONSTRAINT n UNIQUE (a)", false, false, []FailureTarget{a}},
		{"quoted", `ALTER TABLE ONLY "Shop"."Order Lines" ADD CONSTRAINT "n" UNIQUE ("Item Code","a""b")`, false, false, []FailureTarget{{"Shop", "Order Lines", "Item Code"}, {"Shop", "Order Lines", `a"b`}}},
		{"foreign", "ALTER TABLE t ADD CONSTRAINT n FOREIGN KEY(a,b) REFERENCES u(c,d)", true, false, []FailureTarget{a, c, b, d}},
		{"implicit parent", "ALTER TABLE t ADD FOREIGN KEY(a,b) REFERENCES u", true, false, []FailureTarget{a, pk, b, pk}},
		{"qualified foreign", `ALTER TABLE "Q".t ADD UNIQUE(b), ADD CONSTRAINT n FOREIGN KEY(a) REFERENCES other."U" ("Id")`, true, false, []FailureTarget{{"Q", "t", "a"}, {"other", "U", "Id"}}},
		{"inline unique", "ALTER TABLE t ADD COLUMN a text UNIQUE", false, true, []FailureTarget{a}},
		{"inline reference", "ALTER TABLE t ADD COLUMN a int DEFAULT 5 REFERENCES u(c)", true, true, []FailureTarget{a, c}},
		{"wrong name", "ALTER TABLE t ADD CONSTRAINT x UNIQUE (a)", false, false, nil},
		{"wrong case", `CREATE UNIQUE INDEX "N" ON t(a)`, false, false, nil},
		{"two unnamed", "ALTER TABLE t ADD UNIQUE(a), ADD UNIQUE(b)", false, false, nil},
		{"complex sibling", "ALTER TABLE t ADD UNIQUE(a), ADD COLUMN b int DEFAULT f() UNIQUE", false, false, nil},
		{"another named", "ALTER TABLE t ADD UNIQUE(a), ADD CONSTRAINT x UNIQUE(b)", false, false, nil},
		{"expression", "CREATE UNIQUE INDEX n ON t(lower(a))", false, false, nil},
		{"partial", "CREATE UNIQUE INDEX n ON t(a) WHERE b IS NOT NULL", false, false, nil},
		{"distinct", "CREATE UNIQUE INDEX n ON t(a) NULLS NOT DISTINCT", false, false, nil},
		{"nulls", "ALTER TABLE t ADD UNIQUE NULLS NOT DISTINCT(a)", false, false, nil},
		{"include", "CREATE UNIQUE INDEX n ON t(a) INCLUDE(b)", false, false, nil},
		{"using index", "ALTER TABLE t ADD CONSTRAINT n UNIQUE USING INDEX other", false, false, nil},
		{"dynamic", "DO $$ BEGIN CREATE UNIQUE INDEX n ON t(a); END $$", false, false, nil},
		{"function", "CREATE FUNCTION f() RETURNS void AS $$ ALTER TABLE t ADD UNIQUE(a); $$ LANGUAGE sql", false, false, nil},
		{"generated", "ALTER TABLE t ADD COLUMN a int GENERATED ALWAYS AS (b+1) STORED UNIQUE", false, false, nil},
		{"wrong width", "ALTER TABLE t ADD FOREIGN KEY(a,b) REFERENCES u(c)", true, false, nil},
		{"wrong kind", "ALTER TABLE t ADD UNIQUE(a)", true, false, nil},
		{"validate", "ALTER TABLE t VALIDATE CONSTRAINT n", true, false, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			set := keyFile("SELECT ';';\n" + tc.sql + ";")
			got := set.FailureKey("/app/migrations/002.sql:2", "n", "", tc.foreign, nil)
			require.Equal(t, tc.want, got.Columns)
			require.Equal(t, tc.added, got.NewColumn)
			require.Empty(t, set.FailureKey("002.sql:1", "n", "", tc.foreign, nil))
		})
	}
}

func TestPendingKey(t *testing.T) {
	set := keyFile("ALTER TABLE t ADD CONSTRAINT n FOREIGN KEY(a) REFERENCES u(c);")
	set.Migrations = append(set.Migrations, Migration{Name: "001.sql", Version: "001", Path: "001.sql", SQL: "ALTER TABLE earlier ADD CONSTRAINT n FOREIGN KEY(b) REFERENCES u(d)"})
	pending := func(table string, applied map[string]bool) AddedKey {
		return set.FailureKey("", "n", table, true, applied)
	}
	require.Empty(t, set.FailureKey("wrong.sql", "n", "t", true, map[string]bool{"001": true}))
	require.Empty(t, pending("t", nil))
	require.Empty(t, pending("t", map[string]bool{}))
	require.Empty(t, pending("t", map[string]bool{"001": true, "002": true}))
	require.Empty(t, pending("other", map[string]bool{"001": true}))
	got := pending("t", map[string]bool{"001": true})
	require.Equal(t, "migrations/002.sql statement 1", got.Where)
	require.Equal(t, []FailureTarget{{"", "t", "a"}, {"", "u", "c"}}, got.Columns)
	require.Empty(t, keyFile("ALTER TABLE t ADD UNIQUE(a)").FailureKey("", "n", "", false, map[string]bool{}))
}

func TestConversionSource(t *testing.T) {
	require.Empty(t, keyFile("DO $$ BEGIN UPDATE t SET a=b::int; END $$").FailureTargets("002.sql:1"))
	for _, tc := range []struct{ expr, want string }{
		{"c", "c"}, {"c::bigint", "c"}, {"trim(c)::bigint", "c"}, {"btrim(c)::bigint", "c"}, {"nullif(c,'')::int", "c"},
		{"replace(c,' ','')::int", "c"}, {"CAST(trim(c) AS bigint)", "c"}, {"nullif(btrim(replace(c,'a','b')),'')::text::bigint", "c"},
		{"c::numeric(9,2)", "c"}, {"CAST(c AS varchar(8))", "c"}, {"c::pg_catalog.int8", "c"}, {"c::numeric(d)", ""},
		{"replace(c,d,'')::bigint", ""}, {"replace(c,'a',d)::bigint", ""}, {"nullif(c,'other')::int", ""}, {"c+d", ""}, {"trim(c,d)", ""}, {"f(c)", ""}, {"1", ""}, {"'c'", ""},
	} {
		t.Run(tc.expr, func(t *testing.T) {
			for _, sql := range []string{"ALTER TABLE t ALTER COLUMN c TYPE bigint USING " + tc.expr, "UPDATE t SET a = " + tc.expr} {
				require.Equal(t, []FailureTarget{{"", "t", tc.want}}, keyFile(sql).FailureTargets("002.sql:1"), sql)
			}
		})
	}
	for _, sql := range []string{"ALTER TABLE t ALTER c TYPE int USING other::int", "UPDATE t SET a=c::int, b=d", "UPDATE t SET a=c::int WHERE b>1"} {
		require.Equal(t, []FailureTarget{{"", "t", ""}}, keyFile(sql).FailureTargets("002.sql:1"))
	}
}

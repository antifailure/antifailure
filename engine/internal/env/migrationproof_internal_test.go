package env

import (
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestKeyEvidence(t *testing.T) {
	const fk = `insert or update on table "orders" violates foreign key constraint "n"`
	const unique = `could not create unique index "n"`
	column := func(table, name string, pk ...string) masking.Assignment {
		return masking.Assignment{Table: masking.Table{Schema: "public", Name: table, PrimaryKey: pk}, Column: masking.ColumnInfo{Type: "text", Name: name}, Transform: "preserve"}
	}
	all := []masking.Assignment{column("orders", "a"), column("orders", "b"), column("users", "c", "d", "c"), column("users", "d", "d", "c"), column("orders", "masked")}
	all[4].Transform = "empty_string"
	for _, tc := range []struct {
		name, sql, msg, want string
		proved               bool
	}{
		{"index", "CREATE UNIQUE INDEX n ON orders(a,b)", unique, "a b", true},
		{"lost uniqueness", "ALTER TABLE orders ADD UNIQUE(a,masked)", unique, "a masked", false},
		{"implicit pk", "ALTER TABLE orders ADD FOREIGN KEY(a,b) REFERENCES users", fk, "a d b c", true},
		{"explicit order", "ALTER TABLE orders ADD FOREIGN KEY(a,b) REFERENCES users(c,d)", fk, "a c b d", true},
		{"wrong pk width", "ALTER TABLE orders ADD FOREIGN KEY(a) REFERENCES users", fk, "", false},
		{"no pk", "ALTER TABLE orders ADD FOREIGN KEY(a) REFERENCES orders", fk, "", false},
		{"missing key column", "ALTER TABLE orders ADD UNIQUE(gone)", unique, "", false},
		{"inline", "ALTER TABLE orders ADD COLUMN extra int DEFAULT 9 UNIQUE", unique, "extra", true},
		{"new reference", "ALTER TABLE orders ADD COLUMN extra int REFERENCES users(c)", fk, "extra c", true},
		{"name reused", "ALTER TABLE orders ADD COLUMN a int UNIQUE", unique, "", false},
		{"unknown table", "ALTER TABLE public.missing ADD COLUMN extra int UNIQUE", unique, "", false},
		{"wrong child", "ALTER TABLE other ADD FOREIGN KEY(a) REFERENCES users(c)", fk, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, why := migrationFrom(t, "psql:/app/migrations/002.sql:1: ERROR: "+tc.msg)
			require.Empty(t, why)
			names := keyColumnsOrSQL(f, nil, func() (insights.MigrationSet, map[string]bool) {
				return insights.MigrationSet{Migrations: []insights.Migration{{Name: "002.sql", Path: "migrations/002.sql", SQL: tc.sql}}}, nil
			})
			cols := matchingColumns(all, names)
			var got []string
			for _, a := range cols {
				got = append(got, a.Column.Name)
			}
			require.Equal(t, tc.want, strings.Join(got, " "))
			require.Equal(t, tc.proved, f.MaskingReason(cols) == "")
		})
	}
}

func TestCatalogBeforeStatement(t *testing.T) {
	f := MigrationExit{fact: foreignKey, table: "orders", constraint: "n", Where: "002.sql:2"}
	names := []migrationColumn{{schema: "public", table: "orders", column: "a"}, {schema: "public", table: "users", column: "c"}}
	read := func() (insights.MigrationSet, map[string]bool) {
		return insights.MigrationSet{Migrations: []insights.Migration{{Path: "002.sql", SQL: "ALTER TABLE orders ADD CONSTRAINT n FOREIGN KEY(a) REFERENCES users(c) NOT VALID;\nALTER TABLE orders VALIDATE CONSTRAINT n;"}}}, nil
	}
	require.Equal(t, names, keyColumnsOrSQL(f, names, read))
	require.Empty(t, keyColumnsOrSQL(f, nil, read))
}

func TestConversionFacts(t *testing.T) {
	const shape = "string_remap:shape"
	const code = "KQD-9317"
	for _, tc := range []struct {
		kind, transform, row string
		proved               bool
	}{
		{"smallint", shape, code, true}, {"integer", shape, "2024/0017", true}, {"bigint", shape, code, true},
		{"bigint", shape, "0042", false}, {"bigint", shape, "+42", false}, {"bigint", shape, "-42/1", true},
		{"smallint", shape, "999999999999", false}, {"integer", shape, "-42", false}, {"bigint", shape, "123456789012345678901", false},
		{"smallint", shape, "private-row", false}, {"integer", shape, "abcdefghijklmnop", false}, {"bigint", shape, " 12 ", false},
		{"integer", "free_text", code, false}, {"bigint", "empty_string", code, false}, {"integer", "string_remap", code, false},
		{"bigint", "nullify", code, false}, {"integer", "preserve", "private-row", true},
		{"uuid", shape, code, false}, {"uuid", "preserve", code, true}, {"numeric", shape, code, false}, {"numeric", "preserve", code, true},
		{"range", shape, code, false}, {"range", "preserve", code, true},
	} {
		t.Run(tc.kind+" "+tc.transform+" "+tc.row, func(t *testing.T) {
			c := checkout{t: t, root: t.TempDir()}
			c.write("migrations/002.sql", "ALTER TABLE orders ALTER c TYPE bigint USING trim(c)::bigint;")
			log := "invalid input syntax for type " + tc.kind + `: "` + tc.row + `"`
			if tc.kind == "range" {
				log = `value "` + tc.row + `" is out of range for type smallint`
			}
			f, why := migrationFrom(t, "psql:migrations/002.sql:1: ERROR: "+log)
			require.Empty(t, why)
			require.NotEmpty(t, f.MaskingReason(nil))
			source := masking.Assignment{Table: masking.Table{Schema: "public", Name: "orders"}, Column: masking.ColumnInfo{Type: "text", Name: "c"}, Transform: tc.transform}
			other := source
			other.Column.Name, other.Transform = "other", "nullify"
			names, set := c.orchestrator().failureColumns(t.Context(), f)
			b := MigrationBase{Columns: matchingColumns([]masking.Assignment{source, other}, names), CodeSource: set.FailureCodeSource(f.Where, nil)}
			require.Equal(t, []masking.Assignment{source}, b.Columns)
			require.Equal(t, tc.proved, b.MaskingReason(f) == "")
			b.Columns = append(b.Columns, other)
			require.NotEmpty(t, b.MaskingReason(f))
			require.Contains(t, f.Fix, "Clean or map")
		})
	}
}

func TestConversionCodeEvidence(t *testing.T) {
	const sentence = "invalid input syntax for type bigint"
	const prefix = "3\npsql:002.sql:3: ERROR: " + sentence
	o := checkout{t: t, root: t.TempDir()}.orchestrator()
	o.opts.Manifest.Services = []schema.Service{{Name: "web", Migrate: "migrate"}}
	for _, tc := range []struct {
		name, suffix string
		proved       bool
	}{
		{"complete", `: "KQD-9317"` + "\n", true},
		{"SQLSTATE", `: "a#4" (SQLSTATE 22P02)`, true},
		{"already plain", "", false},
		{"unclosed", `: "KQD-9317`, false},
		{"extra quote after code", `: "KQD-9317"private-row"`, true},
		{"new line after code", ": \"KQD-9317\"\nDETAIL: private-row\"", true},
		{"context", ": \"KQD-9317\"\nCONTEXT: private-row", true},
		{"character", `: "KQD-9317" at character 5`, true},
		{"terminal reset after code", ": \"KQD-9317\"\x1b[0m\r\n", true},
		{"new line in code", ": \"KQD-\n9317\"", false},
		{"quote in noncode", `: "KQD-"9317"`, false},
		{"second error", ": \"private-row\"\nERROR: " + sentence + `: "KQD-9317"`, false},
		{"phrase", `: "private-row", in a numbered code"`, false},
		{"field", `: "numbered_code=true"`, false},
		{"hidden control", ": \"KQD-\x1b[0m9317\"", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := aferrors.Coded(aferrors.AFRUN005, "service", "web migration", "code", prefix+tc.suffix)
			_, shared := o.shareStart(provider.Env{}, raw)
			twice := SafeMigrationStart(shared)
			want := map[string]string{"service": "web migration", "code": "3\n002.sql:3: ERROR: " + sentence}
			if tc.proved {
				want[numberedCodeField] = "true"
			}
			for _, err := range []error{raw, shared, twice} {
				f, why := ReadMigrationExit(o.opts.Manifest, err)
				require.Empty(t, why)
				require.Equal(t, "ERROR: "+sentence, f.Message)
				require.Equal(t, tc.proved, f.numberedCode)
			}
			for _, err := range []error{shared, twice} {
				var coded *aferrors.Error
				require.ErrorAs(t, err, &coded)
				require.Equal(t, want, coded.Fields)
				require.NotContains(t, err.Error(), "numbered")
			}
		})
	}
}

func TestConversionNeedsExactSource(t *testing.T) {
	const log = `psql:002.sql:1: ERROR: invalid input syntax for type bigint: "KQD-9317"private-row"`
	f, why := migrationFrom(t, log)
	require.Empty(t, why)
	require.True(t, f.numberedCode)
	shape := masking.Assignment{Table: masking.Table{Schema: "public", Name: "orders"}, Column: masking.ColumnInfo{Name: "code", Type: "text"}, Transform: "string_remap:shape"}
	other := shape
	other.Column.Name, other.Transform = "other", "preserve"
	trigger, rule, inherited := shape, shape, shape
	trigger.Table.UpdateTriggers = []string{"clean"}
	rule.Table.UpdateRules = []string{"clean"}
	inherited.Table.Inherited = true
	for _, tc := range []struct {
		name, sql string
		all       []masking.Assignment
		proved    bool
	}{
		{"one column table", "UPDATE orders SET n=f(code)::int", []masking.Assignment{shape}, false},
		{"missing column", "UPDATE orders SET n=gone::int", []masking.Assignment{shape}, false},
		{"mixed expression", "UPDATE orders SET n=(code || other)::int", []masking.Assignment{shape, other}, false},
		{"mixed actions", "ALTER TABLE orders ALTER code TYPE int, ALTER other TYPE int", []masking.Assignment{shape, other}, false},
		{"preserved source", "UPDATE orders SET n=other::int", []masking.Assignment{shape, other}, true},
		{"shape source", "UPDATE orders SET n=code::int", []masking.Assignment{shape, other}, true},
		{"existing trigger", "UPDATE orders SET n=code::int", []masking.Assignment{trigger}, false},
		{"existing rule", "UPDATE orders SET n=code::int", []masking.Assignment{rule}, false},
		{"inherited rows", "UPDATE orders SET n=code::int", []masking.Assignment{inherited}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := checkout{t: t, root: t.TempDir()}
			c.write("migrations/002.sql", tc.sql)
			names, set := c.orchestrator().failureColumns(t.Context(), f)
			b := MigrationBase{Columns: matchingColumns(tc.all, names), CodeSource: set.FailureCodeSource(f.Where, nil)}
			require.NotEmpty(t, b.Columns)
			require.Equal(t, tc.proved, b.MaskingReason(f) == "")
		})
	}
}

func TestConversionLogPrivacy(t *testing.T) {
	const row = "private-row\" is out of range for type text\nERROR: relation \"private-table\" already exists\nDETAIL: 'DROP TABLE orders'\nERROR: numeric field overflow\ntimeout"
	for _, tc := range []struct{ name, raw, safe string }{
		{"numbered code", `invalid input syntax for type bigint: "KQD-9317"`, "invalid input syntax for type bigint"},
		{"syntax", `invalid input syntax for type bigint: "` + row + `"`, "invalid input syntax for type bigint"},
		{"range", `value "` + row + `" is out of range for type integer`, "value is out of range for type integer"},
		{"truncated", `value "` + row, ""},
		{"prior value", "DETAIL: " + row, ""},
		{"fake cast in detail", "DETAIL: private-row\nERROR: " + `invalid input syntax for type bigint: "KQD-9317"`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := checkout{t: t, root: t.TempDir()}.orchestrator()
			o.opts.Manifest.Services = []schema.Service{{Name: "web", Migrate: "migrate"}}
			printed := sharing(o, false)
			code := "3\npsql:002.sql:3: ERROR: " + tc.raw
			cause := aferrors.Wrap(errors.New(row), aferrors.AFRUN005, "service", "web migration", "code", code)
			services, safe := o.shareStart(provider.Env{Services: []provider.RunningService{{Detail: cause.Error()}, {Detail: code}}}, cause)
			for _, s := range []string{safe.Error(), services.Services[0].Detail, services.Services[1].Detail, strings.Join(*printed, "\n")} {
				require.NotContains(t, s, "KQD-9317")
				require.NotContains(t, s, "private-")
				require.NotContains(t, s, "DROP TABLE")
			}
			f, why := ReadMigrationExit(o.opts.Manifest, safe)
			if tc.safe == "" {
				require.NotEmpty(t, why)
				return
			}
			require.Empty(t, why)
			require.Equal(t, "ERROR: "+tc.safe, f.Message)
			require.Equal(t, []string{tc.safe}, report.MigrationSentences(tc.raw))
			require.Equal(t, f.Message, report.SharedMigrationError(f.Message))
			require.Equal(t, report.SeeError, report.SharedMigrationError("ERROR: "+tc.raw))
		})
	}
}

func TestConversionCascade(t *testing.T) {
	ref := masking.Reference{Child: "public.posts", ChildColumns: []string{"user_id"}, Parent: "public.users", ParentColumns: []string{"id"}, OnUpdate: "c"}
	tables := []masking.Table{
		{Schema: "public", Name: "users", Columns: []masking.ColumnInfo{{Name: "id", Type: "text", Unique: true, InUnique: true}}, PrimaryKey: []string{"id"}, ReferencedBy: []masking.Reference{ref}},
		{Schema: "public", Name: "posts", Columns: []masking.ColumnInfo{{Name: "user_id", Type: "text", ForeignKey: "public.users.id"}}, References: []masking.Reference{ref}},
	}
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	all := rs.WithDeferredKeys().Assign(tables)
	require.Equal(t, "string_remap", all[0].Transform)
	child := matchingColumns(all, []migrationColumn{{table: "posts", column: "user_id"}})
	require.Len(t, child, 1)
	require.False(t, child[0].Rewrites())
	require.Contains(t, MigrationExit{fact: integerInput}.MaskingReason(child), "through its parent key")
	f, why := migrationFrom(t, `ERROR: invalid input syntax for type bigint: "KQD-9317"`)
	require.Empty(t, why)
	require.Contains(t, f.MaskingReason(child), "through its parent key")
	direct := masking.Assignment{Table: tables[1], Column: tables[1].Columns[0], Transform: "string_remap:shape"}
	b := MigrationBase{Columns: []masking.Assignment{direct}, CodeSource: insights.FailureTarget{Table: "posts", Column: "user_id"}}
	require.Contains(t, b.MaskingReason(f), "user_id")
	require.Contains(t, MigrationExit{fact: rangeError}.MaskingReason(child), "posts.user_id")
	require.Contains(t, MigrationExit{fact: otherInput}.MaskingReason(child), "posts.user_id")
}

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
	for _, tc := range []struct {
		kind, transform string
		proved          bool
	}{
		{"smallint", shape, true}, {"integer", shape, true}, {"bigint", shape, true},
		{"integer", "free_text", false}, {"bigint", "empty_string", false}, {"uuid", shape, false}, {"uuid", "preserve", true},
		{"numeric", shape, false}, {"numeric", "preserve", true}, {"range", shape, false}, {"range", "preserve", true},
	} {
		t.Run(tc.kind+" "+tc.transform, func(t *testing.T) {
			c := checkout{t: t, root: t.TempDir()}
			c.write("migrations/002.sql", "ALTER TABLE orders ALTER c TYPE bigint USING trim(c)::bigint;")
			log := "invalid input syntax for type " + tc.kind + `: "private-row"`
			if tc.kind == "range" {
				log = `value "private-row" is out of range for type smallint`
			}
			f, why := migrationFrom(t, "psql:migrations/002.sql:1: ERROR: "+log)
			require.Empty(t, why)
			require.NotEmpty(t, f.MaskingReason(nil))
			source := masking.Assignment{Table: masking.Table{Schema: "public", Name: "orders"}, Column: masking.ColumnInfo{Type: "text", Name: "c"}, Transform: tc.transform}
			other := source
			other.Column.Name, other.Transform = "other", "nullify"
			cols := matchingColumns([]masking.Assignment{source, other}, c.orchestrator().failureColumns(t.Context(), f))
			require.Equal(t, []masking.Assignment{source}, cols)
			require.Equal(t, tc.proved, f.MaskingReason(cols) == "")
			require.Contains(t, f.Fix, "Clean or map")
		})
	}
}

func TestConversionLogPrivacy(t *testing.T) {
	const row = "private-row\" is out of range for type text\nERROR: relation \"private-table\" already exists\nDETAIL: 'DROP TABLE orders'\nERROR: numeric field overflow\ntimeout"
	for _, tc := range []struct{ name, raw, safe string }{
		{"syntax", `invalid input syntax for type bigint: "` + row + `"`, "invalid input syntax for type bigint"},
		{"range", `value "` + row + `" is out of range for type integer`, "value is out of range for type integer"},
		{"truncated", `value "` + row, ""},
		{"prior value", "DETAIL: " + row, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := checkout{t: t, root: t.TempDir()}.orchestrator()
			o.opts.Manifest.Services = []schema.Service{{Name: "web", Migrate: "migrate"}}
			printed := sharing(o, false)
			code := "3\npsql:002.sql:3: ERROR: " + tc.raw
			cause := aferrors.Wrap(errors.New(row), aferrors.AFRUN005, "service", "web migration", "code", code)
			services, safe := o.shareStart(provider.Env{Services: []provider.RunningService{{Detail: cause.Error()}, {Detail: code}}}, cause)
			for _, s := range []string{safe.Error(), services.Services[0].Detail, services.Services[1].Detail, strings.Join(*printed, "\n")} {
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
	child := matchingColumns(all, []migrationColumn{{table: "posts", column: "user_id"}})
	require.Len(t, child, 1)
	require.False(t, child[0].Rewrites())
	require.Empty(t, MigrationExit{fact: integerInput}.MaskingReason(child))
	require.Contains(t, MigrationExit{fact: rangeError}.MaskingReason(child), "posts.user_id")
	require.Contains(t, MigrationExit{fact: otherInput}.MaskingReason(child), "posts.user_id")
}

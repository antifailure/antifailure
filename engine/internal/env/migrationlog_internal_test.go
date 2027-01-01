package env

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const (
	noNulls  = `column "region" of relation "orders" contains null values`
	newIndex = `could not create unique index "orders_email_key"`
	tooLong  = "value too long for type character varying(12)"
	overflow = "numeric field overflow"
)

func migrationFrom(t *testing.T, log string) (MigrationExit, string) {
	t.Helper()
	m := &schema.Manifest{Services: []schema.Service{{Name: "web", Migrate: "migrate"}}}
	err := aferrors.Coded(aferrors.AFRUN005, "service", "web migration", "code", "1\n"+log)
	o, buildErr := New(Options{Manifest: m, Getenv: func(string) string { return "true" }})
	require.NoError(t, buildErr)
	_, safe := o.shareStart(provider.Env{}, err)
	require.NotContains(t, safe.Error(), "private-row")
	require.NotContains(t, safe.Error(), "DETAIL:")
	f, why := ReadMigrationExit(m, safe)
	require.Equal(t, safe.Error(), SafeMigrationStart(safe).Error())
	return f, why
}

func TestMigrationTools(t *testing.T) {
	const detail = "\nDETAIL: Key (email)=(private-row) is duplicated."
	for _, tc := range []struct{ name, log, want string }{
		{"Rails", "ActiveRecord::RecordNotUnique: PG::UniqueViolation: ERROR:  " + newIndex + detail, newIndex},
		{"Django", "django.db.utils.IntegrityError: " + noNulls, noNulls},
		{"psycopg", "psycopg2.errors.NotNullViolation: " + noNulls, noNulls},
		{"Alembic", "sqlalchemy.exc.IntegrityError: (psycopg2.errors.UniqueViolation) " + newIndex + detail, newIndex},
		{"Prisma", "Error: P3018\nA migration failed to apply.\nDatabase error code: 23502\n\nDatabase error:\nERROR: " + noNulls, noNulls},
		{"TypeORM", "QueryFailedError: " + noNulls + "\n    at PostgresQueryRunner.query (...)\n  driverError: error: " + noNulls, noNulls},
		{"Sequelize", "SequelizeDatabaseError: " + noNulls + "\n  parent: error: " + noNulls, noNulls},
		{"Knex", `error: alter table "orders" alter column "region" set not null - ` + noNulls, noNulls},
		{"Drizzle", "DrizzleQueryError: Failed query: ALTER TABLE orders ALTER COLUMN region SET NOT NULL\n  cause: error: " + noNulls, noNulls},
		{"node-pg-migrate", "Error executing:\nALTER TABLE orders ALTER COLUMN region SET NOT NULL;\nerror: " + noNulls, noNulls},
		{"golang-migrate", "error: migration failed: " + noNulls + " in line 0: ALTER TABLE orders ... (details: pq: " + noNulls + ")", noNulls},
		{"goose", `ERROR 0002.sql: failed to run SQL migration: failed to execute SQL query "ALTER TABLE ...": ERROR: ` + noNulls + " (SQLSTATE 23502)", noNulls},
		{"libpq", "pq: " + noNulls, noNulls},
		{"Flyway", "SQL State  : 23502\nError Code : 0\nMessage    : ERROR: " + noNulls, noNulls},
		{"Liquibase", "Caused by: liquibase.exception.DatabaseException: ERROR: " + newIndex + detail, newIndex},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, why := migrationFrom(t, tc.log)
			require.Empty(t, why)
			require.Equal(t, "ERROR: "+tc.want, f.Message)
			require.Equal(t, f.Message, report.SharedMigrationError(f.Message))
			require.NotEmpty(t, f.MaskingReason(nil))
		})
	}
}

func TestMigrationEvidenceBoundaries(t *testing.T) {
	const notice = `psql:001.sql:1: NOTICE: relation "schema_migrations" already exists, skipping`
	for _, tc := range []struct{ name, log, want string }{
		{"notice only", notice, ""},
		{"notice before error", notice + "\nERROR: " + noNulls, noNulls},
		{"notice without skipping", `NOTICE: relation "ignored" already exists`, ""},
		{"same twice", "error: " + noNulls + "\n" + noNulls + " (SQLSTATE 23502)", noNulls},
		{"different", "ERROR: " + noNulls + "\nERROR: " + newIndex, ""},
		{"different after detail", "ERROR: " + noNulls + "\nDETAIL: private-row\nERROR: " + newIndex, ""},
		{"repeated after detail", "ERROR: " + noNulls + "\nDETAIL: private-row\nERROR: " + noNulls, noNulls},
		{"different same line", noNulls + " (details: pq: " + newIndex + ")", ""},
		{"detail alone", "DETAIL: " + noNulls + " private-row", ""},
		{"unknown", "ERROR: password authentication failed", ""},
		{"ambiguous syntax", "ERROR: " + noNulls + "\nERROR: syntax error at or near \"private-row\"", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, why := migrationFrom(t, tc.log)
			if tc.want == "" {
				require.NotEmpty(t, why)
				require.Empty(t, f)
				return
			}
			require.Empty(t, why)
			require.Equal(t, "ERROR: "+tc.want, f.Message)
		})
	}
}

func TestMigrationSchemaErrors(t *testing.T) {
	check := func(t *testing.T, sentence string) {
		t.Helper()
		log := "psql:/app/migrations/002.sql:4: ERROR:  " + sentence
		if sentence == "syntax error" {
			log += ` at or near "private-row"`
		}
		f, why := migrationFrom(t, log)
		require.Empty(t, why)
		require.Equal(t, "/app/migrations/002.sql:4", f.Where)
		require.Empty(t, f.MaskingReason(nil))
		require.NotEmpty(t, f.Fix)
		require.Equal(t, "ERROR: "+sentence, report.SharedMigrationError(f.Message))
		require.Equal(t, report.SeeError, report.SharedMigrationError(f.Message+" private-row"))
	}
	for _, kind := range []string{"relation", "column", "constraint", "type", "function", "schema", "index"} {
		for _, verb := range []string{"already exists", "does not exist"} {
			t.Run(kind+" "+verb, func(t *testing.T) { check(t, kind+` "item" `+verb) })
		}
	}
	for _, sentence := range []string{
		`column "id" of relation "orders" already exists`,
		`constraint "valid" for relation "orders" already exists`,
		`constraint "valid" of relation "orders" does not exist`,
		"function public.total(integer, text) does not exist",
		"syntax error", `column "amount" is of type integer but expression is of type text`,
		`column "amount" cannot be cast automatically to type numeric(10,2)`,
		"cannot drop table orders because other objects depend on it",
		"cannot drop column id of table orders because other objects depend on it",
		"permission denied for relation orders", "permission denied for table orders",
	} {
		t.Run(sentence, func(t *testing.T) { check(t, sentence) })
	}
}

func TestMigrationSizeEvidence(t *testing.T) {
	const file = "migrations/0002_change.sql"
	for _, tc := range []struct{ name, sql, msg, transform, reason string }{
		{"length copied", "ALTER TABLE orders ALTER COLUMN item TYPE varchar(12);", tooLong, "", ""},
		{"length kept", "ALTER TABLE orders ALTER COLUMN item TYPE varchar(12);", tooLong, "free_text", ""},
		{"length changed", "ALTER TABLE orders ALTER COLUMN item TYPE varchar(12);", tooLong, "email", "orders.item"},
		{"number copied", "ALTER TABLE orders ALTER item TYPE numeric(6,2);", overflow, "preserve", ""},
		{"number changed", "ALTER TABLE orders ALTER item TYPE numeric(6,2);", overflow, "numeric_noise", "orders.item"},
		{"whole table", "UPDATE orders SET item = upper(item);", tooLong, "preserve", "orders.other"},
		{"joined table", "INSERT INTO totals SELECT * FROM orders;", overflow, "preserve", "orders.other"},
		{"all kept", "UPDATE totals SET total = total * 100;", overflow, "preserve", ""},
		{"no table", "SELECT 1;", overflow, "preserve", "Could not tie"},
		{"missing column", "ALTER TABLE orders ALTER gone TYPE varchar(12);", tooLong, "preserve", "orders.other"},
		{"missing table", "ALTER TABLE missing ALTER gone TYPE varchar(12);", tooLong, "preserve", "Could not tie"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := checkout{t: t, root: t.TempDir()}
			c.write(file, tc.sql)
			o := c.orchestrator()
			f, why := migrationFrom(t, "psql:/app/"+file+":1: ERROR:  "+tc.msg+"\nDETAIL: private-row")
			require.Empty(t, why)
			require.Equal(t, "ERROR: "+tc.msg, report.SharedMigrationError(f.Message))
			column := func(table, name, transform string) masking.Assignment {
				return masking.Assignment{Table: masking.Table{Schema: "public", Name: table}, Column: masking.ColumnInfo{Name: name, Type: "text"}, Transform: transform}
			}
			all := []masking.Assignment{column("orders", "item", tc.transform), column("orders", "other", "email"), column("totals", "total", "preserve")}
			names, _ := o.failureColumns(t.Context(), f)
			got := f.MaskingReason(matchingColumns(all, names))
			if tc.reason == "" {
				require.Empty(t, got)
			} else {
				require.Contains(t, got, tc.reason)
			}
			if strings.Contains(tc.reason, "orders.") {
				require.NotContains(t, got, "totals.")
			}
		})
	}
}

func TestMigrationEmailCase(t *testing.T) {
	f, why := migrationFrom(t, "ERROR: "+newIndex)
	require.Empty(t, why)
	cols := []masking.Assignment{{Transform: "preserve"}, {Transform: "email"}}
	require.Empty(t, f.MaskingReason(cols))
	require.Equal(t, f.Message+". Two addresses that differ only in capital letters count as equal in the copy.", report.SharedMigrationError(f.Detail(cols)))
	require.Equal(t, f.Message, f.Detail(cols[:1]))
}

func TestMigrationReplacementLengths(t *testing.T) {
	for _, tc := range []struct {
		name, transform, kind, sql string
		kept                       bool
	}{
		{"bounded digest", "hash_hex", "character varying", "character varying(128)", true},
		{"truncated digest", "hash_hex", "character varying", "character varying(129)", false},
		{"unbounded digest", "hash_hex", "text", "text", false},
		{"integer digits", "int_fpe", "bigint", "bigint", true},
		{"uuid", "uuid_remap", "uuid", "uuid", true},
		{"text uuid", "uuid_remap", "text", "text", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := masking.Assignment{Column: masking.ColumnInfo{Type: tc.kind, SQLType: tc.sql}, Transform: tc.transform}
			require.Equal(t, tc.kept, keepsMigrationFact(a, valueLength))
		})
	}
}

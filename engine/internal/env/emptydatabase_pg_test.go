package env

import (
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// The catalog answers here, not a stand in for it.
func TestCreateRunsOnlyWithoutTables(t *testing.T) {
	base := os.Getenv("AF_TEST_DATABASE_URL")
	if base == "" {
		if os.Getenv("AF_REQUIRE_DATABASE") != "" {
			t.Fatal("AF_REQUIRE_DATABASE is set and AF_TEST_DATABASE_URL is not")
		}
		t.Skip("AF_TEST_DATABASE_URL names no Postgres")
	}
	for name, tc := range map[string]struct {
		sql  string
		runs bool
	}{
		"nothing":                 {"SELECT 1", true},
		"a view":                  {"CREATE VIEW v AS SELECT 1", true},
		"a table of an extension": {"CREATE TABLE spatial_ref_sys (id int); CREATE EXTENSION hstore; ALTER EXTENSION hstore ADD TABLE spatial_ref_sys", true},
		"an empty table":          {"CREATE TABLE users (id int)", false},
		"another schema":          {"CREATE SCHEMA app; CREATE TABLE app.users (id int)", false},
		"beside an extension":     {"CREATE TABLE users (id int); CREATE TABLE spatial_ref_sys (id int); CREATE EXTENSION hstore; ALTER EXTENSION hstore ADD TABLE spatial_ref_sys", false},
	} {
		t.Run(name, func(t *testing.T) {
			admin, err := pgx.Connect(t.Context(), base)
			require.NoError(t, err)
			defer func() { _ = admin.Close(t.Context()) }()
			db := "af_empty_" + strings.NewReplacer(" ", "_").Replace(name)
			_, err = admin.Exec(t.Context(), "DROP DATABASE IF EXISTS "+db+" WITH (FORCE)")
			require.NoError(t, err)
			_, err = admin.Exec(t.Context(), "CREATE DATABASE "+db)
			require.NoError(t, err)
			defer func() { _, _ = admin.Exec(t.Context(), "DROP DATABASE "+db+" WITH (FORCE)") }()

			cfg, err := pgx.ParseConfig(base)
			require.NoError(t, err)
			own := strings.Replace(base, "/"+cfg.Database, "/"+db, 1)
			conn, err := pgx.Connect(t.Context(), own)
			require.NoError(t, err)
			_, err = conn.Exec(t.Context(), tc.sql)
			require.NoError(t, err)
			require.NoError(t, conn.Close(t.Context()))

			ran := false
			require.NoError(t, emptyDatabaseCheck(secrets.New(own))(t.Context(), func() error { ran = true; return nil }))
			require.Equal(t, tc.runs, ran)
		})
	}
}

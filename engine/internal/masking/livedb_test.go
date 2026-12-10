package masking_test

import (
	"context"
	"os"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// openLiveDatabase connects to a Postgres server given by AF_MASKING_TEST_PG,
// creates a uniquely named database, runs ddl, and returns the connection
// with a cleanup that drops the database. If AF_MASKING_TEST_PG is not set,
// it falls back to openDatabase (Docker).
func openLiveDatabase(t testing.TB, ddl string) (*pgx.Conn, func()) {
	t.Helper()

	pgURL := os.Getenv("AF_MASKING_TEST_PG")
	if pgURL == "" {
		// Fall back to Docker-based helper.
		return openDatabase(t, ddl, func(string, string) {})
	}

	// Connect to the admin database to create our test database.
	adminConn, err := pgx.Connect(context.Background(), pgURL)
	require.NoError(t, err, "connect to admin database")

	// Generate a unique database name from test name + timestamp.
	testName := regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(t.Name()), "_")
	dbName := "test_" + testName + "_" + strings.ReplaceAll(time.Now().Format("150405"), ":", "") + "_" + strings.ReplaceAll(time.Now().Format(".000000000"), ".", "")[:9]
	// Sanitize: only alphanumeric and underscore, max 63 chars.
	dbName = regexp.MustCompile(`[^a-z0-9_]`).ReplaceAllString(dbName, "")
	if len(dbName) > 63 {
		dbName = dbName[:63]
	}

	// Create the database.
	_, err = adminConn.Exec(context.Background(), "CREATE DATABASE "+pgx.Identifier{dbName}.Sanitize())
	require.NoError(t, err, "create test database")
	_ = adminConn.Close(context.Background())

	// Connect to the new database.
	testURL := pgURL
	if strings.Contains(testURL, "/") {
		// Replace the database name in the URL.
		parts := strings.Split(testURL, "/")
		testURL = strings.Join(parts[:len(parts)-1], "/") + "/" + dbName
	} else {
		testURL = testURL + "/" + dbName
	}
	conn, err := pgx.Connect(context.Background(), testURL)
	require.NoError(t, err, "connect to test database")

	// Run the DDL.
	_, err = conn.Exec(context.Background(), ddl)
	require.NoError(t, err, "run DDL")

	// Cleanup function that drops the database.
	cleanup := func() {
		_ = conn.Close(context.Background())
		// Reconnect to admin to drop the database.
		dropConn, err := pgx.Connect(context.Background(), pgURL)
		if err == nil {
			// DROP DATABASE ... WITH (FORCE) requires Postgres 13+.
			_, _ = dropConn.Exec(context.Background(), "DROP DATABASE IF EXISTS "+pgx.Identifier{dbName}.Sanitize()+" WITH (FORCE)")
			_ = dropConn.Close(context.Background())
		}
	}
	t.Cleanup(cleanup)

	return conn, cleanup
}

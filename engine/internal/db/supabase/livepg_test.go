package supabase

import (
	"os"
	"testing"
)

// requireSupabasePG returns a Postgres admin URL for live tests.
//
// Priority: AF_SUPABASE_TEST_PG, then AF_SUPABASE_FIXTURE_URL.
// If neither is set and AF_REQUIRE_DATABASE is set, the test fails with a
// message naming both variables. Otherwise it skips naming both variables
// and suggesting `just supabase-db`.
func requireSupabasePG(t *testing.T) string {
	t.Helper()
	if url := os.Getenv("AF_SUPABASE_TEST_PG"); url != "" {
		return url
	}
	if url := os.Getenv("AF_SUPABASE_FIXTURE_URL"); url != "" {
		return url
	}
	msg := "neither AF_SUPABASE_TEST_PG nor AF_SUPABASE_FIXTURE_URL is set"
	if os.Getenv("AF_REQUIRE_DATABASE") != "" {
		t.Fatalf("%s (AF_REQUIRE_DATABASE is set)", msg)
	}
	t.Skipf("%s (run `just supabase-db` to start a local fixture)", msg)
	return ""
}

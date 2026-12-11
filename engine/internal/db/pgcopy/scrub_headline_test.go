package pgcopy

import (
	"strings"
	"testing"
)

// The use-list restore, which is the one a Supabase golden takes, handed
// pg_restore's whole transcript to the error, and Tail kept its last six lines:
// the body of the CREATE FUNCTION that failed, not the reason (P4-2). It now goes
// through scrub, which keeps the headline.
func TestScrubKeepsTheErrorHeadlineNotTheCommandTrailer(t *testing.T) {
	transcript := strings.Join([]string{
		"pg_restore: warning: errors ignored on restore: 1",
		`pg_restore: error: could not execute query: ERROR:  function "claim_free" already exists with same argument types`,
		`Command was: CREATE FUNCTION "public"."claim_free"() RETURNS void AS $$`,
		"insert into public.free_claims values ('a-real-person@example.com');",
		"update public.subscriptions set free_status = 'x';",
		"end $$;",
	}, "\n")
	got := scrub(transcript)
	if !strings.Contains(got, `function "claim_free" already exists`) {
		t.Fatalf("the headline is missing: %q", got)
	}
	for _, leak := range []string{"a-real-person", "free_claims", "end $$"} {
		if strings.Contains(got, leak) {
			t.Fatalf("%q leaked through the scrub: %q", leak, got)
		}
	}
	if strings.Contains(got, "warning") {
		t.Fatalf("a warning was kept instead of the error: %q", got)
	}
}

func TestScrubFallsBackToTheFirstLineWhenNothingSaysError(t *testing.T) {
	if got := scrub("\n\npg_restore: connection to server failed\nmore"); got != "pg_restore: connection to server failed" {
		t.Fatalf("got %q", got)
	}
}

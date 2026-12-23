package manifest_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// The mistake everybody makes first, including this repository's own example:
// counting the violations rather than returning them. count(*) returns one row
// saying zero, one row is a violation, so the invariant is red forever.
func TestABareCountInvariantIsRefusedBecauseItCanNeverHold(t *testing.T) {
	_, err := parse(t, strings.TrimSpace(`
version: 1
name: shop
services:
  - name: web
    port: 3000
invariants:
  - name: no-orphan-orders
    sql: |
      SELECT count(*) AS violations
      FROM orders o LEFT JOIN users u ON u.id = o.user_id
      WHERE u.id IS NULL
`))
	require.Error(t, err)
	require.Contains(t, err.Error(), "can never hold")
	require.Contains(t, err.Error(), "returns no rows")
}

func TestReturningTheViolatingRowsIsAccepted(t *testing.T) {
	_, err := parse(t, strings.TrimSpace(`
version: 1
name: shop
services:
  - name: web
    port: 3000
invariants:
  - name: no-orphan-orders
    sql: |
      SELECT o.id FROM orders o
      LEFT JOIN users u ON u.id = o.user_id
      WHERE u.id IS NULL
`))
	require.NoError(t, err)
}

// A correct invariant is allowed to mention an aggregate. Refusing this would
// be worse than missing the bare-count case, so the check stays narrow.
func TestAnAggregateInASubqueryIsNotMistakenForABareCount(t *testing.T) {
	_, err := parse(t, strings.TrimSpace(`
version: 1
name: shop
services:
  - name: web
    port: 3000
invariants:
  - name: no-wild-totals
    sql: |
      SELECT id FROM orders
      WHERE total_cents > (SELECT avg(total_cents) * 1000 FROM orders)
`))
	require.NoError(t, err)
}

// A grouped aggregate returns a row per group and no rows when nothing
// matches, which is the shape that works.
func TestAGroupedAggregateIsAccepted(t *testing.T) {
	_, err := parse(t, strings.TrimSpace(`
version: 1
name: shop
services:
  - name: web
    port: 3000
invariants:
  - name: no-duplicate-emails
    sql: |
      SELECT email, count(*) FROM users GROUP BY email HAVING count(*) > 1
`))
	require.NoError(t, err)
}

func parseInvariant(t *testing.T, lines string) error {
	t.Helper()
	_, err := parse(t, "version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\ninvariants:\n  - name: rule\n"+lines)
	return err
}

func TestAlwaysAndMustHappenAreAcceptedAndContradictionsAreRefused(t *testing.T) {
	const rows = "    sql: SELECT id FROM orders WHERE total < 0\n"
	require.NoError(t, parseInvariant(t, rows+"    always: true\n"))
	require.NoError(t, parseInvariant(t, rows+"    must_happen: true\n"))
	require.NoError(t, parseInvariant(t, rows+"    must_happen: true\n    timeout: 30s\n"))

	require.ErrorContains(t, parseInvariant(t, rows+"    always: true\n    timeout: 30s\n"), "says always and also has a timeout")
	require.ErrorContains(t, parseInvariant(t, rows+"    always: true\n    must_happen: true\n"), "says always and also must_happen")
}

// A count is one row whatever happened, so it would be met by nothing at all.
func TestABareCountWithMustHappenIsRefusedForItsOwnReason(t *testing.T) {
	err := parseInvariant(t, "    sql: SELECT count(*) FROM orders\n    must_happen: true\n")
	require.ErrorContains(t, err, "whether or not the thing happened")
	require.NotContains(t, err.Error(), "can never hold")
}

func TestAnInvariantThatWouldReachIntoAnotherSessionIsRefused(t *testing.T) {
	for _, call := range []string{
		"pg_terminate_backend(1)", "pg_cancel_backend(1)", "pg_advisory_lock(1)", "pg_try_advisory_xact_lock(1)",
	} {
		require.ErrorContains(t, parseInvariant(t, "    sql: SELECT "+call+"\n"), "not read only", call)
	}
}

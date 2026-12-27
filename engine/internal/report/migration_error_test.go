package report_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
)

func TestAMigrationErrorIsSharedWithoutValuesFromRows(t *testing.T) {
	const again = "Run af ci locally on this commit to see the database message."
	const words = `ERROR: null value in column "email" of relation "users" violates not-null constraint (SQLSTATE 23502)`
	for _, tc := range []struct{ name, in, want string }{
		{"a value", `3_age.sql statement 2: ERROR: invalid input syntax for type integer: "canary" (SQLSTATE 22P02)`, "3_age.sql statement 2 failed with SQLSTATE 22P02. " + again},
		{"raised by the migration", "3_age.sql statement 1: ERROR: canary\nis wrong (SQLSTATE P0001)", "3_age.sql statement 1 failed with SQLSTATE P0001. " + again},
		{"a constraint", "3_age.sql statement 1: " + words, "3_age.sql statement 1: " + words},
		{"a constraint 2", `3_age.sql statement 1: ERROR: duplicate key value violates unique constraint "users_email_key" (SQLSTATE 23505)`, `3_age.sql statement 1: ERROR: duplicate key value violates unique constraint "users_email_key" (SQLSTATE 23505)`},
		{"a constraint 3", `3_age.sql statement 1: ERROR: insert or update on table "orders" violates foreign key constraint "orders_user" (SQLSTATE 23503)`, `3_age.sql statement 1: ERROR: insert or update on table "orders" violates foreign key constraint "orders_user" (SQLSTATE 23503)`},
		{"a constraint 4", `3_age.sql statement 1: ERROR: check constraint "adult" of relation "users" is violated by some row (SQLSTATE 23514)`, `3_age.sql statement 1: ERROR: check constraint "adult" of relation "users" is violated by some row (SQLSTATE 23514)`},
		{"raised with the code of a constraint", "3_age.sql statement 1: ERROR: canary is taken (SQLSTATE 23505)", "3_age.sql statement 1 failed with SQLSTATE 23505. " + again},
		{"SQL made from a row", `3_age.sql statement 1: ERROR: column "canary" does not exist (SQLSTATE 42703)`, "3_age.sql statement 1 failed with SQLSTATE 42703. " + again},
		{"cut short", "3_age.sql statement 1: ERROR: canary and so on…", "3_age.sql statement 1 failed. " + again},
		{"another tool", "the migration command exited 2: DETAIL: Key (email)=(canary) already exists.", "The migration command exited 2. " + again},
		{"another tool that names a statement", "the migration command exited 2: canary statement 3: no", "The migration command exited 2. " + again},
		{"a file that did not commit", "3_age.sql: ERROR: canary statement 3: no (SQLSTATE P0001)", again},
		{"another tool that says our sentence", "the migration command exited 2: canary\n" + again, "The migration command exited 2. " + again},
		{"anything that says our sentence", "canary. " + again, again},
		{"anything else", "canary", again},
	} {
		t.Run(tc.name, func(t *testing.T) {
			run := report.Run{Findings: []report.Finding{{Rule: "migration_failed", Level: report.LevelFail, Title: "It did not apply.", Detail: tc.in}}}
			require.Equal(t, tc.want, run.ForSharing().Findings[0].Detail)
			require.NotContains(t, run.Comment(), "canary")
			require.Equal(t, tc.in, run.Findings[0].Detail, "the local run keeps the words")
		})
	}
}

func TestAMigrationErrorUnderThePreviousReleaseIsSharedWithoutValues(t *testing.T) {
	const said = `while the previous release was running, ` + report.NotApplied + `3_age.sql statement 2: ERROR: "canary" (SQLSTATE 22P02)`
	run := report.Run{Findings: []report.Finding{{Rule: "rolling_compatibility_unverified", Title: "Nobody could check it.", Detail: said}}}
	shared := run.ForSharing()
	require.NotContains(t, shared.Findings[0].Detail, "canary")
	require.Contains(t, shared.Findings[0].Detail, "against: 3_age.sql statement 2 failed with SQLSTATE 22P02.")
	require.Equal(t, shared.Findings[0].Detail, shared.ForSharing().Findings[0].Detail, "sharing twice changes nothing")
	require.NotContains(t, run.Comment(), "canary")
}

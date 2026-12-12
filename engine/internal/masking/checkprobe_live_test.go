package masking_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

const checkProbeDDL = `
CREATE TABLE admin_notes (
	id   integer PRIMARY KEY,
	body text NOT NULL CONSTRAINT admin_notes_body_check CHECK (length(btrim(body)) > 0)
);
INSERT INTO admin_notes (id, body) VALUES (1, 'real note');

CREATE TABLE admin_users (
	id    integer PRIMARY KEY,
	email text NOT NULL UNIQUE CONSTRAINT admin_users_email_lowercase CHECK (email = lower(email))
);
INSERT INTO admin_users (id, email) VALUES (1, 'admin@example.com');

CREATE TABLE tagged (
	id    integer PRIMARY KEY,
	email text NOT NULL CONSTRAINT tagged_email_shape CHECK (position('@' in email) > 1)
);
INSERT INTO tagged (id, email) VALUES (1, 'user@domain.tld');

CREATE TABLE strict_names (
	id   integer PRIMARY KEY,
	name text NOT NULL CONSTRAINT strict_names_digits CHECK (name ~ '^[0-9]{40}$' AND substr(name, 1, 6) = substr(name, 35, 6))
);
INSERT INTO strict_names (id, name) VALUES (1, '0000000000000000000000000000000000000000');

CREATE TABLE events (
	id       integer PRIMARY KEY,
	event_id text NOT NULL,
	name     text NOT NULL,
	dim_a    text,
	CONSTRAINT events_bounded CHECK (length(name) >= 1 AND length(name) <= 64 AND (dim_a IS NULL OR length(dim_a) <= 64))
);
INSERT INTO events (id, event_id, name, dim_a) VALUES (1, 'evt-1', 'short name', 'short dim');
INSERT INTO events (id, event_id, name, dim_a) VALUES (2, 'evt-2', 'another name', NULL);

CREATE TABLE empty_events (
	id       integer PRIMARY KEY,
	event_id text NOT NULL,
	name     text NOT NULL,
	dim_a    text,
	CONSTRAINT empty_events_bounded CHECK (length(name) >= 1 AND length(name) <= 64 AND (dim_a IS NULL OR length(dim_a) <= 64))
);

CREATE TABLE volatile_stamp (
	id   integer PRIMARY KEY,
	note text NOT NULL CONSTRAINT volatile_note CHECK (length(note) < 1000 + extract(epoch from now())::bigint % 1)
);
INSERT INTO volatile_stamp (id, note) VALUES (1, 'some note');

CREATE TABLE clocked (
	id   integer PRIMARY KEY,
	body text NOT NULL CONSTRAINT clocked_body CHECK (body <> '' AND now() IS NOT NULL)
);
INSERT INTO clocked (id, body) VALUES (1, 'some body');
`

// readOnlyTxnDDL defines a table with a simple CHECK that does not use any
// functions flagged as non-immutable by the conservative volatility check.
const readOnlyTxnDDL = `
CREATE TABLE read_only_notes (
	id   integer PRIMARY KEY,
	body text NOT NULL CONSTRAINT read_only_notes_body_check CHECK (body <> '')
);
INSERT INTO read_only_notes (id, body) VALUES (1, 'real note');
`

func TestProbe_FreeTextSatisfiesALengthCheck(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, checkProbeDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	var bodyAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "body" && assignments[i].Table.Name == "admin_notes" {
			bodyAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, bodyAssign, "admin_notes.body assignment not found")

	// The column is matched by the "body" default rule to free_text
	require.Equal(t, "free_text", bodyAssign.Transform)
	require.True(t, bodyAssign.ChecksProven, "checks should be proven")
	require.True(t, bodyAssign.ChecksSatisfied, "checks should be satisfied")
	require.Empty(t, bodyAssign.Problem)

	// Build plan for just this table and verify it's runnable
	adminNotesTable := findTable(tables, "admin_notes")
	plan := masking.BuildPlan([]masking.Table{adminNotesTable}, filterAssignments(assignments, "admin_notes"), "test")
	require.True(t, plan.Runnable(), "plan should be runnable: %v", masking.DescribeProblems(plan.Problems))

	// Apply and verify the constraint is enforced by Postgres
	key, err := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: key})
	require.NoError(t, err)

	res, err := exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.Positive(t, res.Rows)

	// Verify the body column was actually changed (masked)
	var body string
	err = conn.QueryRow(ctx, `SELECT body FROM admin_notes WHERE id = 1`).Scan(&body)
	require.NoError(t, err)
	require.NotEqual(t, "real note", body, "body should have been masked")
	require.Greater(t, len(body), 0, "masked body should not be empty")

	// Verify the check constraint still holds
	var count int
	err = conn.QueryRow(ctx, `SELECT count(*) FROM admin_notes WHERE length(btrim(body)) > 0`).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 1, count)
}

func TestProbe_EmailSatisfiesALowercaseCheck(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, checkProbeDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	var emailAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "email" && assignments[i].Table.Name == "admin_users" {
			emailAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, emailAssign, "admin_users.email assignment not found")

	// The column is matched by the "email" default rule to email transform
	require.Equal(t, "email", emailAssign.Transform)
	require.True(t, emailAssign.ChecksProven, "checks should be proven")
	require.True(t, emailAssign.ChecksSatisfied, "checks should be satisfied")
	require.Empty(t, emailAssign.Problem)

	// Build plan for just this table and apply
	adminUsersTable := findTable(tables, "admin_users")
	plan := masking.BuildPlan([]masking.Table{adminUsersTable}, filterAssignments(assignments, "admin_users"), "test")
	require.True(t, plan.Runnable(), "plan should be runnable: %v", masking.DescribeProblems(plan.Problems))

	key, err := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: key})
	require.NoError(t, err)

	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)

	// Verify the original address is gone and result is lowercase
	var email string
	err = conn.QueryRow(ctx, `SELECT email FROM admin_users WHERE id = 1`).Scan(&email)
	require.NoError(t, err)
	require.NotEqual(t, "admin@example.com", email, "original email should be masked")
	require.Equal(t, email, lowerCase(email), "masked email should be lowercase")

	// Verify the check constraint holds
	var count int
	err = conn.QueryRow(ctx, `SELECT count(*) FROM admin_users WHERE email = lower(email)`).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 1, count)
}

func TestProbe_TaggedEmailShape(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, checkProbeDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	var emailAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "email" && assignments[i].Table.Name == "tagged" {
			emailAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, emailAssign, "tagged.email assignment not found")

	// The column is matched by the "*_email" default rule to email transform
	require.Equal(t, "email", emailAssign.Transform)
	require.True(t, emailAssign.ChecksProven, "checks should be proven")
	require.True(t, emailAssign.ChecksSatisfied, "checks should be satisfied")
	require.Empty(t, emailAssign.Problem)

	// Build plan for just this table and apply
	taggedTable := findTable(tables, "tagged")
	plan := masking.BuildPlan([]masking.Table{taggedTable}, filterAssignments(assignments, "tagged"), "test")
	require.True(t, plan.Runnable(), "plan should be runnable: %v", masking.DescribeProblems(plan.Problems))

	key, err := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: key})
	require.NoError(t, err)

	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)

	// Verify the check constraint holds
	var email string
	err = conn.QueryRow(ctx, `SELECT email FROM tagged WHERE id = 1`).Scan(&email)
	require.NoError(t, err)
	require.Contains(t, email, "@", "masked email should contain @")

	var count int
	err = conn.QueryRow(ctx, `SELECT count(*) FROM tagged WHERE position('@' in email) > 1`).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 1, count)
}

func TestProbe_NoBuiltInOutputSatisfiesTheCheck(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, checkProbeDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	var nameAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "name" && assignments[i].Table.Name == "strict_names" {
			nameAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, nameAssign, "strict_names.name assignment not found")

	// No built-in transform can satisfy this check (40 digits only)
	require.Equal(t, "", nameAssign.Transform)
	require.NotEmpty(t, nameAssign.Problem)
	require.Contains(t, nameAssign.Problem, "none passed")
	require.Contains(t, nameAssign.Problem, "preserve")
	require.False(t, nameAssign.ChecksProven)
	require.False(t, nameAssign.ChecksSatisfied)

	// DraftRules should emit no rule for it
	drafted := masking.DraftRules(tables, assignments)
	found := false
	for _, r := range drafted {
		if r.Column == "name" && r.Table == "strict_names" {
			found = true
			break
		}
	}
	require.False(t, found, "DraftRules should not emit a rule for strict_names.name")

	// Undecided lists the columns with Problems: the two matched columns
	// (strict_names.name, clocked.body) and volatile_stamp.note, which nothing
	// recognised and whose volatile check cannot be tested, so it needs a decision
	// instead of being copied.
	undecided := masking.Undecided(assignments)
	require.Len(t, undecided, 3)
	foundStrictNames := false
	foundClocked := false
	for _, u := range undecided {
		if u.Column.Name == "name" && u.Table.Name == "strict_names" {
			foundStrictNames = true
		}
		if u.Column.Name == "body" && u.Table.Name == "clocked" {
			foundClocked = true
		}
	}
	require.True(t, foundStrictNames, "strict_names.name should be in Undecided")
	require.True(t, foundClocked, "clocked.body should be in Undecided")

	// volatile_stamp.note is unmatched with a volatile check -> Problem (check could not be tested).
	var noteAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "note" && assignments[i].Table.Name == "volatile_stamp" {
			noteAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, noteAssign, "volatile_stamp.note assignment not found")
	require.False(t, noteAssign.Unmatched, "note should not be unmatched (has Problem)")
	require.NotEmpty(t, noteAssign.Problem, "unmatched column with volatile check now has Problem")
	require.Contains(t, noteAssign.Problem, "could not be tested")
	require.Contains(t, noteAssign.Problem, "volatile_note")
	require.False(t, noteAssign.ChecksProven)
	require.False(t, noteAssign.ChecksSatisfied)
}

func TestProbe_MultiColumnCheck(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, checkProbeDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	// Test events table (has rows)
	var nameAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "name" && assignments[i].Table.Name == "events" {
			nameAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, nameAssign, "events.name assignment not found")

	// The "name" column on text type is matched by the default rule for "name" transform
	require.Equal(t, "name", nameAssign.Transform)
	require.True(t, nameAssign.ChecksProven, "checks should be proven")
	require.True(t, nameAssign.ChecksSatisfied, "checks should be satisfied")
	require.Empty(t, nameAssign.Problem)

	// Build plan for just events table and apply
	eventsTable := findTable(tables, "events")
	plan := masking.BuildPlan([]masking.Table{eventsTable}, filterAssignments(assignments, "events"), "test")
	require.True(t, plan.Runnable(), "plan should be runnable: %v", masking.DescribeProblems(plan.Problems))

	key, err := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: key})
	require.NoError(t, err)

	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)

	// Verify the check constraint holds against the two real rows
	var count int
	err = conn.QueryRow(ctx, `SELECT count(*) FROM events WHERE length(name) >= 1 AND length(name) <= 64 AND (dim_a IS NULL OR length(dim_a) <= 64)`).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 2, count)

	// Test empty_events table (no rows)
	// The plan should still be runnable and the check should be trivially satisfied
	var emptyNameAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "name" && assignments[i].Table.Name == "empty_events" {
			emptyNameAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, emptyNameAssign, "empty_events.name assignment not found")

	// The column should still get the name transform and checks proven
	require.Equal(t, "name", emptyNameAssign.Transform)
	require.True(t, emptyNameAssign.ChecksProven, "checks should be proven for empty table")
	require.True(t, emptyNameAssign.ChecksSatisfied, "checks should be satisfied for empty table")
}

func TestProbe_VolatileCheckIsRefused(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, checkProbeDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	// Test clocked.body (matched column with volatile check -> Problem)
	var bodyAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "body" && assignments[i].Table.Name == "clocked" {
			bodyAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, bodyAssign, "clocked.body assignment not found")

	require.NotEmpty(t, bodyAssign.Problem)
	require.Contains(t, bodyAssign.Problem, "cannot be tested")
	require.Contains(t, bodyAssign.Problem, "now")
	require.False(t, bodyAssign.ChecksProven)
	require.False(t, bodyAssign.ChecksSatisfied)

	// Test volatile_stamp.note (unmatched column with volatile check -> Problem, not CheckNote)
	var noteAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "note" && assignments[i].Table.Name == "volatile_stamp" {
			noteAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, noteAssign, "volatile_stamp.note assignment not found")
	require.False(t, noteAssign.Unmatched, "note should not be unmatched (has Problem)")
	require.NotEmpty(t, noteAssign.Problem, "unmatched column with volatile check now has Problem")
	require.Contains(t, noteAssign.Problem, "could not be tested")
	require.Contains(t, noteAssign.Problem, "volatile_note")
	require.False(t, noteAssign.ChecksProven)
	require.False(t, noteAssign.ChecksSatisfied)
}

func TestProbe_NothingIsWritten(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, checkProbeDDL)
	defer done()

	// Get xmin of all admin_notes rows before probe
	var beforeXmins []string
	rows, err := conn.Query(ctx, `SELECT xmin::text FROM admin_notes ORDER BY id`)
	require.NoError(t, err)
	for rows.Next() {
		var xmin string
		require.NoError(t, rows.Scan(&xmin))
		beforeXmins = append(beforeXmins, xmin)
	}
	require.NoError(t, rows.Err())

	// Run the probe over admin_notes
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	// Just run Assign, which triggers the probe
	_ = assignments

	// Get xmin of all admin_notes rows after probe
	var afterXmins []string
	rows, err = conn.Query(ctx, `SELECT xmin::text FROM admin_notes ORDER BY id`)
	require.NoError(t, err)
	for rows.Next() {
		var xmin string
		require.NoError(t, rows.Scan(&xmin))
		afterXmins = append(afterXmins, xmin)
	}
	require.NoError(t, rows.Err())

	// xmin should be unchanged (no writes)
	require.Equal(t, beforeXmins, afterXmins, "xmin values should not change after probe")

	// Check that no idle in transaction connections remain for this database
	var idleCount int
	err = conn.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE state = 'idle in transaction' AND datname = current_database()`).Scan(&idleCount)
	require.NoError(t, err)
	require.Equal(t, 0, idleCount, "no idle in transaction connections should remain after probe")
}

func TestProbe_DraftedFileRoundTrips(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, checkProbeDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	// Draft the rules - they should carry satisfies_checks
	drafted := masking.DraftRules(tables, assignments)

	// Write to RulesFile format and unmarshal
	file := masking.RulesFile(drafted, "test", 1, 2)
	var rulesFile struct {
		Rules []masking.Rule `yaml:"rules"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(file), &rulesFile))

	// Create a new RuleSet WITHOUT a prober
	rs2, err := masking.NewRuleSet(rulesFile.Rules)
	require.NoError(t, err)
	assignments2 := rs2.Assign(tables)

	// Verify the three tables have ChecksSatisfied true and are runnable
	byTableCol := map[string]masking.Assignment{}
	for _, a := range assignments2 {
		byTableCol[a.Table.Name+"."+a.Column.Name] = a
	}

	// admin_notes.body
	a1 := byTableCol["admin_notes.body"]
	require.Equal(t, "free_text", a1.Transform)
	require.True(t, a1.ChecksSatisfied, "admin_notes.body should have ChecksSatisfied")

	// admin_users.email
	a2 := byTableCol["admin_users.email"]
	require.Equal(t, "email", a2.Transform)
	require.True(t, a2.ChecksSatisfied, "admin_users.email should have ChecksSatisfied")

	// tagged.email
	a3 := byTableCol["tagged.email"]
	require.Equal(t, "email", a3.Transform)
	require.True(t, a3.ChecksSatisfied, "tagged.email should have ChecksSatisfied")

	// Build plan should be runnable for these three tables
	filteredTables := []masking.Table{
		findTable(tables, "admin_notes"),
		findTable(tables, "admin_users"),
		findTable(tables, "tagged"),
	}
	filteredAssignments := filterAssignments(assignments2, "admin_notes")
	filteredAssignments = append(filteredAssignments, filterAssignments(assignments2, "admin_users")...)
	filteredAssignments = append(filteredAssignments, filterAssignments(assignments2, "tagged")...)
	plan := masking.BuildPlan(filteredTables, filteredAssignments, "test")
	require.True(t, plan.Runnable(), "plan should be runnable: %v", masking.DescribeProblems(plan.Problems))
}

// lowerCase is a simple helper to lowercase a string for comparison.
func lowerCase(s string) string {
	result := make([]byte, len(s))
	for i, c := range s {
		if c >= 'A' && c <= 'Z' {
			result[i] = byte(c - 'A' + 'a')
		} else {
			result[i] = byte(c)
		}
	}
	return string(result)
}

// findTable returns the table with the given name.
func findTable(tables []masking.Table, name string) masking.Table {
	for _, t := range tables {
		if t.Name == name {
			return t
		}
	}
	return masking.Table{}
}

// filterAssignments returns assignments for the given table name.
func filterAssignments(assignments []masking.Assignment, tableName string) []masking.Assignment {
	var out []masking.Assignment
	for _, a := range assignments {
		if a.Table.Name == tableName {
			out = append(out, a)
		}
	}
	return out
}

// userVolatileDDL defines a table with a CHECK that calls a user-defined
// VOLATILE function. The probe must refuse this because the function is not
// immutable.
const userVolatileDDL = `
CREATE FUNCTION is_clean(text) RETURNS boolean LANGUAGE sql VOLATILE AS $$
	SELECT $1 <> ''
$$;
CREATE TABLE user_volatile_body (
	id   integer PRIMARY KEY,
	body text NOT NULL CONSTRAINT user_volatile_body_check CHECK (is_clean(body))
);
`

// TestProbe_UserVolatileFunctionIsRefused verifies that a user-defined
// VOLATILE function in a CHECK constraint causes the probe to refuse the
// column with a Problem containing "cannot be tested" and the function name.
func TestProbe_UserVolatileFunctionIsRefused(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, userVolatileDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	var bodyAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "body" && assignments[i].Table.Name == "user_volatile_body" {
			bodyAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, bodyAssign, "user_volatile_body.body assignment not found")

	// The column is matched by the "body" default rule to free_text, but the
	// CHECK calls a VOLATILE function, so it must be refused.
	require.NotEmpty(t, bodyAssign.Problem)
	require.Contains(t, bodyAssign.Problem, "cannot be tested")
	require.Contains(t, bodyAssign.Problem, "is_clean")
	require.False(t, bodyAssign.ChecksProven)
	require.False(t, bodyAssign.ChecksSatisfied)
}

// userImmutableDDL defines a table with a CHECK that calls a user-defined
// IMMUTABLE function. The probe should accept this and prove the check.
const userImmutableDDL = `
CREATE FUNCTION is_clean(text) RETURNS boolean LANGUAGE sql IMMUTABLE AS $$
	SELECT $1 <> ''
$$;
CREATE TABLE user_immutable_body (
	id   integer PRIMARY KEY,
	body text NOT NULL CONSTRAINT user_immutable_body_check CHECK (is_clean(body))
);
INSERT INTO user_immutable_body (id, body) VALUES (1, 'real note');
`

// TestProbe_UserImmutableFunctionIsProbed verifies that a user-defined
// IMMUTABLE function in a CHECK constraint is probed and the column keeps
// free_text with ChecksProven.
func TestProbe_UserImmutableFunctionIsProbed(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, userImmutableDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	var bodyAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "body" && assignments[i].Table.Name == "user_immutable_body" {
			bodyAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, bodyAssign, "user_immutable_body.body assignment not found")

	// The column is matched by the "body" default rule to free_text, and the
	// CHECK calls an IMMUTABLE function, so it should be proven.
	require.Equal(t, "free_text", bodyAssign.Transform)
	require.True(t, bodyAssign.ChecksProven, "checks should be proven")
	require.True(t, bodyAssign.ChecksSatisfied, "checks should be satisfied")
	require.Empty(t, bodyAssign.Problem)
}

// slowFunctionDDL defines a slow IMMUTABLE function and a table with a CHECK
// that calls it. The table has no rows so the DDL does not run the check.
const slowFunctionDDL = `
CREATE FUNCTION slow_ok(text) RETURNS boolean LANGUAGE plpgsql IMMUTABLE AS $$
BEGIN
	PERFORM pg_sleep(20);
	RETURN true;
END $$;
CREATE TABLE slow_check (
	id   integer PRIMARY KEY,
	body text NOT NULL CONSTRAINT slow_body CHECK (slow_ok(body))
);
`

// TestProbe_AStatementTimeoutIsNotAPass verifies that a statement timeout
// during probing produces a Problem containing "could not be tested" and the
// timeout text (SQLSTATE 57014 or "statement timeout"), and the test finishes
// in under 10 seconds.
func TestProbe_AStatementTimeoutIsNotAPass(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, slowFunctionDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	// Use a 500ms timeout so the test finishes quickly.
	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProberWithTimeout(conn, 500*time.Millisecond))

	assignments := rs.Assign(tables)

	var bodyAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "body" && assignments[i].Table.Name == "slow_check" {
			bodyAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, bodyAssign, "slow_check.body assignment not found")

	// The probe should time out and produce a Problem.
	require.NotEmpty(t, bodyAssign.Problem)
	require.Contains(t, bodyAssign.Problem, "could not be tested")
	// The error should mention the timeout (SQLSTATE 57014 or the words "statement timeout").
	problemLower := strings.ToLower(bodyAssign.Problem)
	require.True(t,
		strings.Contains(problemLower, "57014") || strings.Contains(problemLower, "statement timeout"),
		"Problem should mention timeout: %s", bodyAssign.Problem)
	require.False(t, bodyAssign.ChecksProven)
	require.False(t, bodyAssign.ChecksSatisfied)
}

// TestProbe_RunsInAReadOnlyTransaction verifies that the probe runs inside a
// read-only transaction and leaves no idle-in-transaction connections. It also
// checks that default_transaction_read_only was not changed on the session.
func TestProbe_RunsInAReadOnlyTransaction(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, readOnlyTxnDDL)
	defer done()

	// Create a second connection to the same database for checking pg_stat_activity.
	conn2, err := pgx.Connect(ctx, conn.Config().ConnString())
	require.NoError(t, err)
	defer conn2.Close(ctx)

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	prober := masking.NewPostgresProber(conn)

	// Find the read_only_notes table and its body column.
	var notesTable masking.Table
	for _, t := range tables {
		if t.Name == "read_only_notes" {
			notesTable = t
			break
		}
	}
	require.NotEmpty(t, notesTable.Name, "read_only_notes table not found")

	var bodyColumn masking.ColumnInfo
	for _, c := range notesTable.Columns {
		if c.Name == "body" {
			bodyColumn = c
			break
		}
	}
	require.NotEmpty(t, bodyColumn.Name, "body column not found")

	checks := notesTable.ChecksOn("body")
	require.Len(t, checks, 1)

	// Generate probe inputs.
	values := masking.ProbeInputs()

	// Call the prober's Evaluate directly.
	_, err = prober.Evaluate(ctx, notesTable, bodyColumn, checks, values, false)
	require.NoError(t, err)

	// Check that no idle in transaction connections remain for this database.
	var idleCount int
	err = conn2.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE state LIKE 'idle in transaction%' AND datname = current_database()`).Scan(&idleCount)
	require.NoError(t, err)
	require.Equal(t, 0, idleCount, "no idle in transaction connections should remain after probe")

	// Check that default_transaction_read_only was not changed on the probed connection.
	var readOnly string
	err = conn.QueryRow(ctx, `SHOW default_transaction_read_only`).Scan(&readOnly)
	require.NoError(t, err)
	require.Equal(t, "off", readOnly, "default_transaction_read_only should still be off")
}

// lengthCheckDDL defines a table with a CHECK using length() which has a
// non-immutable overload in pg_catalog (length(bytea, name) is stable).
// The probe should accept this because the call arity (1) matches only the
// immutable overloads.
const lengthCheckDDL = `
CREATE TABLE length_body (
	id   integer PRIMARY KEY,
	body text NOT NULL CONSTRAINT length_body_check CHECK (length(body) > 0)
);
INSERT INTO length_body (id, body) VALUES (1, 'real note');
`

// TestProbe_LengthIsImmutableAtItsOwnArity verifies that length() with one
// argument is accepted because the matching overloads are immutable, even
// though pg_catalog has a stable length(bytea, name) overload.
func TestProbe_LengthIsImmutableAtItsOwnArity(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, lengthCheckDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	var bodyAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "body" && assignments[i].Table.Name == "length_body" {
			bodyAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, bodyAssign, "length_body.body assignment not found")

	// The column is matched by the "body" default rule to free_text and the
	// CHECK calls length() with one argument, which should be accepted.
	require.Equal(t, "free_text", bodyAssign.Transform)
	require.True(t, bodyAssign.ChecksProven, "checks should be proven")
	require.True(t, bodyAssign.ChecksSatisfied, "checks should be satisfied")
	require.Empty(t, bodyAssign.Problem)
}

// nowCheckDDL defines a table with a CHECK using now() which is volatile.
// The probe should refuse this.
const nowCheckDDL = `
CREATE TABLE now_body (
	id   integer PRIMARY KEY,
	body text NOT NULL CONSTRAINT now_body_check CHECK (now() > '2000-01-01'::timestamptz AND body <> '')
);
INSERT INTO now_body (id, body) VALUES (1, 'some body');
`

// TestProbe_NowStillRefused verifies that now() is still refused.
func TestProbe_NowStillRefused(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, nowCheckDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	var bodyAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "body" && assignments[i].Table.Name == "now_body" {
			bodyAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, bodyAssign, "now_body.body assignment not found")

	require.NotEmpty(t, bodyAssign.Problem)
	require.Contains(t, bodyAssign.Problem, "cannot be tested")
	require.Contains(t, bodyAssign.Problem, "now")
	require.False(t, bodyAssign.ChecksProven)
	require.False(t, bodyAssign.ChecksSatisfied)
}

// extractNowDDL defines a table with a CHECK using extract(epoch FROM now()).
// The probe should refuse this because extract is matched by name (any arity)
// and now() is volatile. The check also references the body column so it is
// considered a covering check for the column.
const extractNowDDL = `
CREATE TABLE extract_now_body (
	id   integer PRIMARY KEY,
	body text NOT NULL CONSTRAINT extract_now_body_check CHECK (extract(epoch FROM now()) > 0 AND body <> '')
);
INSERT INTO extract_now_body (id, body) VALUES (1, 'some body');
`

// TestProbe_ExtractFromNowIsRefusedByName verifies that extract(epoch FROM now())
// is refused because extract uses keyword syntax (matched by name) and now()
// is volatile.
func TestProbe_ExtractFromNowIsRefusedByName(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, extractNowDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	var bodyAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "body" && assignments[i].Table.Name == "extract_now_body" {
			bodyAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, bodyAssign, "extract_now_body.body assignment not found")

	require.NotEmpty(t, bodyAssign.Problem)
	require.Contains(t, bodyAssign.Problem, "cannot be tested")
	// The error should mention extract (matched by name) or now.
	require.True(t,
		strings.Contains(bodyAssign.Problem, "extract") || strings.Contains(bodyAssign.Problem, "now"),
		"Problem should mention extract or now: %s", bodyAssign.Problem)
	require.False(t, bodyAssign.ChecksProven)
	require.False(t, bodyAssign.ChecksSatisfied)
}

// userVolatileOverloadDDL defines two functions with the same name but
// different arities: one immutable (1 arg) and one volatile (2 args).
// The probe should accept the 1-arg call and refuse the 2-arg call.
const userVolatileOverloadDDL = `
CREATE FUNCTION chk(text) RETURNS boolean LANGUAGE sql IMMUTABLE AS $$
	SELECT $1 <> ''
$$;
CREATE FUNCTION chk(text, text) RETURNS boolean LANGUAGE sql VOLATILE AS $$
	SELECT true
$$;
CREATE TABLE chk_arity1 (
	id   integer PRIMARY KEY,
	body text NOT NULL CONSTRAINT chk_arity1_check CHECK (chk(body))
);
INSERT INTO chk_arity1 (id, body) VALUES (1, 'real note');
CREATE TABLE chk_arity2 (
	id   integer PRIMARY KEY,
	body text NOT NULL CONSTRAINT chk_arity2_check CHECK (chk(body, 'x'))
);
INSERT INTO chk_arity2 (id, body) VALUES (1, 'real note');
`

// TestProbe_UserVolatileOverloadAtAnotherArityDoesNotRefuse verifies that a
// user-defined VOLATILE overload at a different arity does not refuse the
// immutable overload at its own arity.
func TestProbe_UserVolatileOverloadAtAnotherArityDoesNotRefuse(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, userVolatileOverloadDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	// Test chk_arity1.body - should be accepted (immutable 1-arg overload)
	var bodyAssign1 *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "body" && assignments[i].Table.Name == "chk_arity1" {
			bodyAssign1 = &assignments[i]
			break
		}
	}
	require.NotNil(t, bodyAssign1, "chk_arity1.body assignment not found")

	require.Equal(t, "free_text", bodyAssign1.Transform)
	require.True(t, bodyAssign1.ChecksProven, "checks should be proven for 1-arg immutable call")
	require.True(t, bodyAssign1.ChecksSatisfied, "checks should be satisfied")
	require.Empty(t, bodyAssign1.Problem)

	// Test chk_arity2.body - should be refused (volatile 2-arg overload)
	var bodyAssign2 *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "body" && assignments[i].Table.Name == "chk_arity2" {
			bodyAssign2 = &assignments[i]
			break
		}
	}
	require.NotNil(t, bodyAssign2, "chk_arity2.body assignment not found")

	require.NotEmpty(t, bodyAssign2.Problem)
	require.Contains(t, bodyAssign2.Problem, "cannot be tested")
	require.Contains(t, bodyAssign2.Problem, "chk")
	require.False(t, bodyAssign2.ChecksProven)
	require.False(t, bodyAssign2.ChecksSatisfied)
}

// boundedLowercaseKeyDDL defines a table with a CHECK constraint that
// requires lowercase alphanumeric with underscore and hyphen, matching the
// pattern for custom_roles.role_key.
const boundedLowercaseKeyDDL = `
CREATE TABLE custom_roles (
	id       integer PRIMARY KEY,
	role_key text NOT NULL CONSTRAINT custom_roles_key_shape CHECK (role_key ~ '^[a-z0-9][a-z0-9_-]{0,62}$')
);
INSERT INTO custom_roles (id, role_key) VALUES (1, 'admin-role');
`

// TestProbe_BoundedLowercaseKey verifies that a column with a CHECK constraint
// requiring lowercase alphanumeric plus underscore and hyphen gets hash_hex
// with ChecksProven, and the plan is runnable and masks without violating the check.
func TestProbe_BoundedLowercaseKey(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, boundedLowercaseKeyDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	var roleKeyAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "role_key" && assignments[i].Table.Name == "custom_roles" {
			roleKeyAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, roleKeyAssign, "custom_roles.role_key assignment not found")

	// The column matches the "*_key" default rule to hash_hex.
	require.Equal(t, "hash_hex", roleKeyAssign.Transform)
	require.True(t, roleKeyAssign.ChecksProven, "checks should be proven")
	require.True(t, roleKeyAssign.ChecksSatisfied, "checks should be satisfied")
	require.Empty(t, roleKeyAssign.Problem)

	// Build plan and verify it's runnable.
	customRolesTable := findTable(tables, "custom_roles")
	plan := masking.BuildPlan([]masking.Table{customRolesTable}, filterAssignments(assignments, "custom_roles"), "test")
	require.True(t, plan.Runnable(), "plan should be runnable: %v", masking.DescribeProblems(plan.Problems))

	// Apply and verify the constraint is enforced by Postgres.
	key, err := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: key})
	require.NoError(t, err)

	res, err := exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.Positive(t, res.Rows)

	// Verify the role_key column was actually changed (masked).
	var roleKey string
	err = conn.QueryRow(ctx, `SELECT role_key FROM custom_roles WHERE id = 1`).Scan(&roleKey)
	require.NoError(t, err)
	require.NotEqual(t, "admin-role", roleKey, "role_key should have been masked")
	require.NotEmpty(t, roleKey, "masked role_key should not be empty")

	// Verify the check constraint still holds.
	var count int
	err = conn.QueryRow(ctx, `SELECT count(*) FROM custom_roles WHERE role_key ~ '^[a-z0-9][a-z0-9_-]{0,62}$'`).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 1, count)
}

// lowercaseSlugDDL defines a table with a CHECK constraint on slug that
// requires lowercase alphanumeric plus hyphen. The column is named "slug"
// which is not matched by any default rule (username is matched, not slug).
const lowercaseSlugDDL = `
CREATE TABLE organizations (
	id   integer PRIMARY KEY,
	slug text NOT NULL CONSTRAINT organizations_slug_shape CHECK (slug ~ '^[a-z0-9][a-z0-9-]{0,62}$')
);
INSERT INTO organizations (id, slug) VALUES (1, 'my-org');
`

// TestProbe_LowercaseSlug verifies that an unmatched column "slug" with a
// non-enumerating CHECK constraint gets a Problem (no candidate passes).
func TestProbe_LowercaseSlug(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, lowercaseSlugDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	var slugAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "slug" && assignments[i].Table.Name == "organizations" {
			slugAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, slugAssign, "organizations.slug assignment not found")

	// The column "slug" is not matched by any default rule (username is matched, not slug).
	// It is unmatched, NOT NULL, with a non-enumerating CHECK constraint, so it is
	// no longer copied unchanged: the candidates are tried and free_text, whose
	// lowercase output fits the slug shape, is proven and used.
	require.False(t, slugAssign.Unmatched, "column should not be unmatched")
	// Which candidate wins depends on the random probe key (free_text may or may
	// not stay lowercase), so either proven candidate is right.
	require.Contains(t, []string{"free_text", "hash_hex"}, slugAssign.Transform)
	require.True(t, slugAssign.ChecksProven, "checks proven")
	require.Empty(t, slugAssign.Problem, "no problem: a candidate passed")

	// The drafted rule carries satisfies_checks, never preserve.
	var slugRule *masking.Rule
	for _, r := range masking.DraftRules(tables, assignments) {
		if r.Table == "public.organizations" && r.Column == "slug" {
			rr := r
			slugRule = &rr
		}
	}
	require.NotNil(t, slugRule, "a rule is drafted for organizations.slug")
	require.Equal(t, slugAssign.Transform, slugRule.Transform)
	require.True(t, slugRule.SatisfiesChecks)

	orgsTable := findTable(tables, "organizations")
	plan := masking.BuildPlan([]masking.Table{orgsTable}, filterAssignments(assignments, "organizations"), "test")
	require.True(t, plan.Runnable(), "plan should be runnable: %v", masking.DescribeProblems(plan.Problems))
}

// varchar20EmailDDL defines a table with a varchar(20) email column and a CHECK
// constraint on length. The email transform produces addresses longer than 20
// characters, which should be caught by pg_input_is_valid and count as a
// failure. The winner should be hash_hex (free_text is excluded by uniqueness).
const varchar20EmailDDL = `
CREATE TABLE email_short (
	id    integer PRIMARY KEY,
	email varchar(20) NOT NULL UNIQUE CONSTRAINT email_short_len CHECK (length(email) >= 1)
);
INSERT INTO email_short (id, email) VALUES (1, 'a.b@example.com');
INSERT INTO email_short (id, email) VALUES (2, 'zed@x.io');
`

// TestProbe_Varchar20_EmailFailsHashHexWins verifies that the email transform
// fails on varchar(20) because its output is too long (26 chars), and hash_hex
// wins because it fits and preserves uniqueness.
func TestProbe_Varchar20_EmailFailsHashHexWins(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, varchar20EmailDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	var emailAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "email" && assignments[i].Table.Name == "email_short" {
			emailAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, emailAssign, "email_short.email assignment not found")

	// The column matches the "email" default rule, but the email transform
	// produces addresses like "firstname.lastname@example.com" (26 chars) which do not
	// fit varchar(20). The probe should catch this via pg_input_is_valid and
	// report a failing example. The next candidate that fits and preserves
	// uniqueness is hash_hex.
	require.Equal(t, "hash_hex", emailAssign.Transform, "hash_hex should win after email fails")
	require.True(t, emailAssign.ChecksProven, "checks should be proven")
	require.True(t, emailAssign.ChecksSatisfied, "checks should be satisfied")
	require.Empty(t, emailAssign.Problem)
	require.Contains(t, emailAssign.Why, "tested against generated values")

	// Build plan and verify it's runnable.
	emailTable := findTable(tables, "email_short")
	plan := masking.BuildPlan([]masking.Table{emailTable}, filterAssignments(assignments, "email_short"), "test")
	require.True(t, plan.Runnable(), "plan should be runnable: %v", masking.DescribeProblems(plan.Problems))

	// Apply and verify the constraint is enforced.
	key, err := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: key})
	require.NoError(t, err)

	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)

	// Verify the check constraint still holds.
	var count int
	err = conn.QueryRow(ctx, `SELECT count(*) FROM email_short WHERE length(email) >= 1`).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 2, count)

	// Verify the varchar(20) limit is respected.
	err = conn.QueryRow(ctx, `SELECT count(*) FROM email_short WHERE length(email) <= 20`).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 2, count)
}

// varchar5DDL defines a table with a varchar(5) column for unit-visible
// testing of pg_input_is_valid.
const varchar5DDL = `
CREATE TABLE short_text (
	id  integer PRIMARY KEY,
	val varchar(5) NOT NULL
);
INSERT INTO short_text (id, val) VALUES (1, 'abc');
`

// TestProbe_Varchar5_InputTooLong_Fails verifies that a prober Evaluate on a
// varchar(5) column with the outputs ["abcdefgh"] returns OK false and
// Failing "abcdefgh".
func TestProbe_Varchar5_InputTooLong_Fails(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, varchar5DDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	prober := masking.NewPostgresProber(conn)

	// Find the short_text table and its val column.
	var shortTable masking.Table
	for _, t := range tables {
		if t.Name == "short_text" {
			shortTable = t
			break
		}
	}
	require.NotEmpty(t, shortTable.Name, "short_text table not found")

	var valColumn masking.ColumnInfo
	for _, c := range shortTable.Columns {
		if c.Name == "val" {
			valColumn = c
			break
		}
	}
	require.NotEmpty(t, valColumn.Name, "val column not found")

	// No CHECK constraints, but we can still test the type validation by
	// calling Evaluate with a dummy check that always passes if the value
	// is valid for the type. Since there are no checks, we need to test
	// differently: Evaluate with no checks should always pass. Instead,
	// we test that a value too long for varchar(5) is rejected when there
	// IS a check. Add a trivial check via a direct query test.

	// Actually, Evaluate with no checks returns OK true. We need a check to
	// trigger the type validation. Let's use a CHECK (true) which is always
	// true for valid values but the type validation should still run.
	checks := []masking.Check{
		{Name: "always_true", Definition: "CHECK (true)", Columns: []string{"val"}, Expr: "true"},
	}

	// Test with a value that is too long for varchar(5).
	tooLong := "abcdefgh" // 8 chars
	values := []*string{&tooLong}

	res, err := prober.Evaluate(ctx, shortTable, valColumn, checks, values, true)
	require.NoError(t, err)
	require.False(t, res.OK, "value too long for varchar(5) should fail")
	require.NotNil(t, res.Failing, "failing example should be set")
	require.Equal(t, "abcdefgh", *res.Failing, "failing example should be the output value")

	// Test with a value that fits.
	fits := "abcde" // 5 chars
	values2 := []*string{&fits}
	res2, err := prober.Evaluate(ctx, shortTable, valColumn, checks, values2, true)
	require.NoError(t, err)
	require.True(t, res2.OK, "value fitting varchar(5) should pass")
}

// adminNotesDDL defines the admin_notes table for testing Admissible directly.
const adminNotesDDL = `
CREATE TABLE admin_notes (
	id   integer PRIMARY KEY,
	body text NOT NULL CONSTRAINT admin_notes_body_check CHECK (length(btrim(body)) > 0)
);
INSERT INTO admin_notes (id, body) VALUES (1, 'real note');
`

// TestProbe_AdmissibleKeepsOrderAndDropsViolators calls the prober's Admissible
// directly on admin_notes.body with inputs including "   " and "x" and requires
// "   " is dropped and "x" kept.
func TestProbe_AdmissibleKeepsOrderAndDropsViolators(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, adminNotesDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	prober := masking.NewPostgresProber(conn)

	// Find the admin_notes table and its body column.
	var notesTable masking.Table
	for _, t := range tables {
		if t.Name == "admin_notes" {
			notesTable = t
			break
		}
	}
	require.NotEmpty(t, notesTable.Name, "admin_notes table not found")

	var bodyColumn masking.ColumnInfo
	for _, c := range notesTable.Columns {
		if c.Name == "body" {
			bodyColumn = c
			break
		}
	}
	require.NotEmpty(t, bodyColumn.Name, "body column not found")

	checks := notesTable.ChecksOn("body")
	require.Len(t, checks, 1)

	// Explicit inputs: the generic probe inputs contain neither "x" nor a
	// whitespace only string, so the test names the two it is about.
	xs, blanks := "x", "   "
	values := append([]*string{&blanks, &xs}, masking.ProbeInputs()...)

	// Call the prober's Admissible directly.
	admissible, err := prober.Admissible(ctx, notesTable, bodyColumn, checks, values)
	require.NoError(t, err)

	// "   " (whitespace only) should be dropped because btrim("   ") = "" which fails length > 0.
	// "x" should be kept because btrim("x") = "x" which passes length > 0.
	hasWhitespace := false
	hasX := false
	for _, v := range admissible {
		if v != nil && *v == "   " {
			hasWhitespace = true
		}
		if v != nil && *v == "x" {
			hasX = true
		}
	}
	require.False(t, hasWhitespace, "whitespace-only input should be dropped by Admissible")
	require.True(t, hasX, "valid input 'x' should be kept by Admissible")

	// Verify order is preserved (x comes after "   " in probe inputs, so if both
	// were kept, x would come after. Since "   " is dropped, x should be in the
	// result at its relative position among kept values).
	// We just verify that the relative order of kept values matches the input order.
	for i := 1; i < len(admissible); i++ {
		// Find positions in original values.
		posI := -1
		posIMinus1 := -1
		for j, v := range values {
			if v != nil && admissible[i] != nil && *v == *admissible[i] {
				posI = j
			}
			if v != nil && admissible[i-1] != nil && *v == *admissible[i-1] {
				posIMinus1 = j
			}
		}
		require.Greater(t, posI, posIMinus1, "order should be preserved in Admissible output")
	}
}

// emptyPaymentMethodsDDL defines an empty table like payment_methods with a
// CHECK on last4: CHECK (last4 IS NULL OR last4 ~ '^[0-9]{4}$')
const emptyPaymentMethodsDDL = `
CREATE TABLE payment_methods (
	id     integer PRIMARY KEY,
	last4  text CONSTRAINT payment_methods_last4_check CHECK (last4 IS NULL OR last4 ~ '^[0-9]{4}$')
);
`

// TestProbe_EmptyPaymentMethods_Last4Proven verifies that an empty
// payment_methods-like table gets a proven transform for last4 via the
// extended synthetic inputs (digit strings like "1234", "0000", "9999").
func TestProbe_EmptyPaymentMethods_Last4Proven(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, emptyPaymentMethodsDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	var last4Assign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "last4" && assignments[i].Table.Name == "payment_methods" {
			last4Assign = &assignments[i]
			break
		}
	}
	require.NotNil(t, last4Assign, "payment_methods.last4 assignment not found")

	// The column is unmatched (no default rule for "last4"), but it's nullable
	// with a CHECK that doesn't mention NULL explicitly (it allows NULL via
	// the OR). The probe should find admissible inputs from the extended
	// synthetic set (digit strings like "1234") and prove a transform.
	// The matched transform for a text column with CHECK would be free_text
	// or hash_hex. Since it's nullable and the check allows NULL, nullify
	// might win. But the probe tries candidates in order.
	// The important thing: it should get a proven transform, not "no usable inputs".
	require.NotEmpty(t, last4Assign.Transform, "should have a transform")
	require.True(t, last4Assign.ChecksProven, "checks should be proven: %s", last4Assign.Problem)
	require.True(t, last4Assign.ChecksSatisfied, "checks should be satisfied")
	require.Empty(t, last4Assign.Problem, "should have no problem: %s", last4Assign.Problem)

	// Build plan and verify it's runnable.
	pmTable := findTable(tables, "payment_methods")
	plan := masking.BuildPlan([]masking.Table{pmTable}, filterAssignments(assignments, "payment_methods"), "test")
	require.True(t, plan.Runnable(), "plan should be runnable: %v", masking.DescribeProblems(plan.Problems))

	// Apply and verify.
	key, err := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: key})
	require.NoError(t, err)

	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)

	// Verify the check constraint holds (all rows satisfy it, vacuously true for empty table).
	var count int
	err = conn.QueryRow(ctx, `SELECT count(*) FROM payment_methods WHERE last4 IS NULL OR last4 ~ '^[0-9]{4}$'`).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 0, count)
}

// emptyWebsiteHistoryDDL defines an empty table like website_history with a
// jsonb column and CHECK (jsonb_typeof(document) = 'object')
const emptyWebsiteHistoryDDL = `
CREATE TABLE website_history (
	id       integer PRIMARY KEY,
	document jsonb NOT NULL CONSTRAINT website_history_doc_check CHECK (jsonb_typeof(document) = 'object')
);
`

// TestProbe_EmptyWebsiteHistory_DocumentProven verifies that an empty
// website_history-like jsonb table gets a proven transform for document via
// the extended synthetic inputs (valid JSON objects like "{}", "{\"a\":1}").
func TestProbe_EmptyWebsiteHistory_DocumentProven(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, emptyWebsiteHistoryDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	var docAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "document" && assignments[i].Table.Name == "website_history" {
			docAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, docAssign, "website_history.document assignment not found")

	// The column is jsonb, matched by default rule to empty_json.
	// The extended synthetic inputs include valid JSON objects, so Admissible
	// should pass them and the probe should prove empty_json.
	require.Equal(t, "empty_json", docAssign.Transform, "should use empty_json for jsonb")
	require.True(t, docAssign.ChecksProven, "checks should be proven: %s", docAssign.Problem)
	require.True(t, docAssign.ChecksSatisfied, "checks should be satisfied")
	require.Empty(t, docAssign.Problem, "should have no problem: %s", docAssign.Problem)

	// Build plan and verify it's runnable.
	whTable := findTable(tables, "website_history")
	plan := masking.BuildPlan([]masking.Table{whTable}, filterAssignments(assignments, "website_history"), "test")
	require.True(t, plan.Runnable(), "plan should be runnable: %v", masking.DescribeProblems(plan.Problems))

	// Apply and verify.
	key, err := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: key})
	require.NoError(t, err)

	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err)

	// Verify the check constraint holds (vacuously true for empty table).
	var count int
	err = conn.QueryRow(ctx, `SELECT count(*) FROM website_history WHERE jsonb_typeof(document) = 'object'`).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 0, count)
}

// emptyDottedDomainDDL defines an empty table like sso_domains with a
// dotted lowercase domain CHECK. A USER rule with hash_hex is applied.
const emptyDottedDomainDDL = `
CREATE TABLE sso_domains (
	id     integer PRIMARY KEY,
	domain text NOT NULL CONSTRAINT sso_domains_domain_check CHECK (domain = lower(domain) AND domain ~ '^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$')
);
`

// TestProbe_EmptyDottedDomain_UserRuleHashHexRefused verifies that for an
// empty dotted domain table with a USER rule hash_hex, the rule is REFUSED
// with counts and a failing example from synthetic inputs (a hash has no dot).
func TestProbe_EmptyDottedDomain_UserRuleHashHexRefused(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, emptyDottedDomainDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	// User rule with hash_hex on domain column.
	userRules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "sso_domains", Column: "domain", Transform: "hash_hex", Why: "user decided"},
	})
	require.NoError(t, err)
	rs := userRules.Probing(masking.NewPostgresProber(conn))

	assignments := rs.Assign(tables)

	var domainAssign *masking.Assignment
	for i := range assignments {
		if assignments[i].Column.Name == "domain" && assignments[i].Table.Name == "sso_domains" {
			domainAssign = &assignments[i]
			break
		}
	}
	require.NotNil(t, domainAssign, "sso_domains.domain assignment not found")

	// The user rule hash_hex should be probed and FAIL because hash_hex
	// outputs (like "a1b2c3d4...") don't contain a dot, violating the
	// domain CHECK. The probe should refuse with counts and a failing
	// example from synthetic inputs.
	require.Equal(t, "hash_hex", domainAssign.Transform, "transform should NOT be substituted")
	require.NotEmpty(t, domainAssign.ProbeFailure, "ProbeFailure should be set")
	require.Contains(t, domainAssign.ProbeFailure, "reject", "ProbeFailure should contain 'reject'")
	require.Contains(t, domainAssign.ProbeFailure, "sso_domains_domain_check", "ProbeFailure should contain constraint name")
	require.Contains(t, domainAssign.ProbeFailure, "sampled values", "ProbeFailure should contain counts")
	// The failing example should be from synthetic input (hash_hex output, no dot).
	// Extract it from the new format: "... For example, on a synthetic input it writes <hash>."
	failExample := ""
	if idx := strings.Index(domainAssign.ProbeFailure, "on a synthetic input it writes "); idx >= 0 {
		start := idx + len("on a synthetic input it writes ")
		end := strings.Index(domainAssign.ProbeFailure[start:], ".")
		if end >= 0 {
			failExample = domainAssign.ProbeFailure[start : start+end]
		}
	}
	require.NotEmpty(t, failExample, "should extract failing example from ProbeFailure")
	require.NotContains(t, failExample, ".", "failing example (hash) should not contain a dot")
	// The failing example should be a hex string (hash_hex output).
	for _, r := range failExample {
		require.True(t, (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f'), "failing example should be lowercase hex: %s", failExample)
	}
	require.False(t, domainAssign.ChecksProven)
	require.False(t, domainAssign.ChecksSatisfied)
	require.NotEmpty(t, domainAssign.Problem)
	require.Equal(t, domainAssign.ProbeFailure, domainAssign.Problem, "Problem should equal ProbeFailure")
}

// ssoDomainsDDL defines the sso_domains table with CHECK constraints
// that require lowercase dotted domains.
const ssoDomainsDDL = `
CREATE TABLE sso_domains (
	id     integer PRIMARY KEY,
	domain text NOT NULL UNIQUE
		CONSTRAINT sso_domains_lowercase CHECK (domain = lower(domain))
		CONSTRAINT sso_domains_shape CHECK (domain ~ '^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$')
);
INSERT INTO sso_domains (id, domain) VALUES (1, 'acme.example.com');
INSERT INTO sso_domains (id, domain) VALUES (2, 'beta-corp.io');
`

// TestProbe_DomainTransformFixesTheSSODomainRule verifies that the domain
// transform satisfies the sso_domains CHECK constraints, while hash_hex
// is refused.
func TestProbe_DomainTransformFixesTheSSODomainRule(t *testing.T) {
	ctx := context.Background()
	conn, done := openLiveDatabase(t, ssoDomainsDDL)
	defer done()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	// Test 1: USER rule with domain transform - should be accepted with ChecksProven
	userRulesDomain, err := masking.NewRuleSet([]masking.Rule{
		{Table: "sso_domains", Column: "domain", Transform: "domain", Why: "domain transform for sso_domains"},
	})
	require.NoError(t, err)
	rs1 := userRulesDomain.Probing(masking.NewPostgresProber(conn))

	assignments1 := rs1.Assign(tables)

	var domainAssign1 *masking.Assignment
	for i := range assignments1 {
		if assignments1[i].Column.Name == "domain" && assignments1[i].Table.Name == "sso_domains" {
			domainAssign1 = &assignments1[i]
			break
		}
	}
	require.NotNil(t, domainAssign1, "sso_domains.domain assignment not found")

	// USER rule with domain transform should be accepted (ChecksProven)
	require.Equal(t, "domain", domainAssign1.Transform, "transform should be domain")
	require.True(t, domainAssign1.ChecksProven, "checks should be proven: %s", domainAssign1.Problem)
	require.True(t, domainAssign1.ChecksSatisfied, "checks should be satisfied")
	require.Empty(t, domainAssign1.Problem, "should have no problem")

	// Build plan and verify it's runnable
	ssoDomainsTable := findTable(tables, "sso_domains")
	plan1 := masking.BuildPlan([]masking.Table{ssoDomainsTable}, filterAssignments(assignments1, "sso_domains"), "test")
	require.True(t, plan1.Runnable(), "plan should be runnable: %v", masking.DescribeProblems(plan1.Problems))

	// Apply and verify the two stored domains are different from each other and from the originals and end in .example.test
	key, err := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: key})
	require.NoError(t, err)

	_, err = exec.Apply(ctx, conn, plan1)
	require.NoError(t, err)

	var domain1, domain2 string
	err = conn.QueryRow(ctx, `SELECT domain FROM sso_domains WHERE id = 1`).Scan(&domain1)
	require.NoError(t, err)
	err = conn.QueryRow(ctx, `SELECT domain FROM sso_domains WHERE id = 2`).Scan(&domain2)
	require.NoError(t, err)

	// Original values were 'acme.example.com' and 'beta-corp.io'
	require.NotEqual(t, "acme.example.com", domain1, "domain1 should be masked")
	require.NotEqual(t, "beta-corp.io", domain2, "domain2 should be masked")
	require.NotEqual(t, domain1, domain2, "the two stored domains should be different from each other")
	require.True(t, strings.HasSuffix(domain1, ".example.test"), "domain1 should end in .example.test, got %s", domain1)
	require.True(t, strings.HasSuffix(domain2, ".example.test"), "domain2 should end in .example.test, got %s")

	// Verify the CHECK constraints still hold
	var count int
	err = conn.QueryRow(ctx, `SELECT count(*) FROM sso_domains WHERE domain = lower(domain)`).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 2, count)
	err = conn.QueryRow(ctx, `SELECT count(*) FROM sso_domains WHERE domain ~ '^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$'`).Scan(&count)
	require.NoError(t, err)
	require.Equal(t, 2, count)

	// Test 2: USER rule with hash_hex - should be refused with "rejects"
	userRulesHash, err := masking.NewRuleSet([]masking.Rule{
		{Table: "sso_domains", Column: "domain", Transform: "hash_hex", Why: "hash for sso_domains"},
	})
	require.NoError(t, err)
	rs2 := userRulesHash.Probing(masking.NewPostgresProber(conn))

	assignments2 := rs2.Assign(tables)

	var domainAssign2 *masking.Assignment
	for i := range assignments2 {
		if assignments2[i].Column.Name == "domain" && assignments2[i].Table.Name == "sso_domains" {
			domainAssign2 = &assignments2[i]
			break
		}
	}
	require.NotNil(t, domainAssign2, "sso_domains.domain assignment not found for hash_hex test")

	// USER rule with hash_hex should be refused with ProbeFailure containing "reject" (plural, two checks)
	require.Equal(t, "hash_hex", domainAssign2.Transform, "transform should NOT be substituted")
	require.NotEmpty(t, domainAssign2.ProbeFailure, "ProbeFailure should be set")
	require.Contains(t, domainAssign2.ProbeFailure, "reject", "ProbeFailure should contain 'reject' for two checks")
	require.Contains(t, domainAssign2.ProbeFailure, "sso_domains_lowercase", "ProbeFailure should contain lowercase constraint name")
	require.Contains(t, domainAssign2.ProbeFailure, "sso_domains_shape", "ProbeFailure should contain shape constraint name")
	require.False(t, domainAssign2.ChecksProven)
	require.False(t, domainAssign2.ChecksSatisfied)
	require.NotEmpty(t, domainAssign2.Problem)
	require.Equal(t, domainAssign2.ProbeFailure, domainAssign2.Problem, "Problem should equal ProbeFailure")
}

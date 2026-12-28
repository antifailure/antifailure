package verify_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/verify"
)

// A materialized view stores rows of its own, and information_schema does not
// list one, so the scan never opened it: a golden whose members table was
// masked and whose member_directory view was refreshed before that passed as
// clean while the view held every address production had.
//
// The fixture is that golden. The table is emptied after the view is built, so
// the only place an address is left is the view. The second view was never
// populated, which makes Postgres refuse to read it, and a view nobody can read
// because it holds nothing must not count as a column the scan failed on. The
// plain view shows the stored view's addresses without storing any, so reading
// it would report the same rows twice under a name that holds nothing.
const memberDirectorySchema = `
CREATE TABLE members (id serial PRIMARY KEY, email text);
INSERT INTO members (email) VALUES ('ada@lovelace-analytics.co.uk'), ('alan@turing-labs.net');
CREATE MATERIALIZED VIEW member_directory AS
  SELECT id, email, ARRAY[email] AS aliases FROM members;
CREATE MATERIALIZED VIEW never_filled AS SELECT email FROM members WITH NO DATA;
CREATE VIEW directory_page AS SELECT email FROM member_directory;
UPDATE members SET email = NULL;
`

func TestScan_AMaterializedViewIsReadLikeATable(t *testing.T) {
	conn := vaultDatabase(t)
	ctx := context.Background()
	_, err := conn.Exec(ctx, memberDirectorySchema)
	require.NoError(t, err)

	report, err := verify.Scan(ctx, conn, verify.Options{SampleSize: 100, Unruled: unruledVault})
	require.NoError(t, err)
	require.Empty(t, report.Skipped,
		"a view that was never populated holds nothing and is not a column the scan failed to read")

	found := map[string]verify.Finding{}
	for _, f := range report.Findings {
		if f.Table == "member_directory" {
			found[f.Column+"/"+f.Detector] = f
		}
		require.NotEqual(t, "members", f.Table, "the table was emptied, so nothing in it is a finding")
		require.NotEqual(t, "never_filled", f.Table)
		require.NotEqual(t, "directory_page", f.Table, "a plain view stores nothing of its own")
	}
	require.Contains(t, found, "email/email", "the addresses the view still holds were not found")
	require.Equal(t, 2, found["email/email"].Rows)
	require.Equal(t, "public", found["email/email"].Schema)
	// An array is ARRAY to information_schema and text[] to format_type. Only
	// the first is a name the scanner reads, so this is the column that shows
	// the view's types are named the way a table's are.
	require.Contains(t, found, "aliases/email", "the view's array column was not read through its text form")
	for _, u := range report.Unread {
		require.NotEqual(t, "member_directory", u.Table, "every column of the view is one the scanner can read: %v", u)
	}
	require.False(t, report.Clean())
}

// The view's half of the statement repeats information_schema's expression for
// a type name rather than calling format_type, because the name is what decides
// how a column is read. text[] is a name the scanner says it cannot read and
// ARRAY is one it reads through the text form; a domain over bytea is read as
// bytes only when it is named bytea, and cast to text it is hex no detector
// matches; a domain over an integer is named integer and is not read at all.
// So a view that is SELECT * over a table with a column of each of those shapes
// must list every column under exactly the name the table's column has, in the
// same order.
const everyShapeSchema = `
CREATE DOMAIN sealed AS bytea;
CREATE DOMAIN counts AS int[];
CREATE DOMAIN amount AS integer;
CREATE DOMAIN nested_box AS mailbox;
CREATE DOMAIN spot AS point;
CREATE TYPE pair AS (a text, b int);
CREATE SCHEMA "Ledger Archive";
CREATE TABLE "Ledger Archive".shapes (
  t text, v varchar(20), c char(3), qc "char", n name, j json, jb jsonb, x xml,
  b bytea, i inet, ci cidr, m macaddr, ts tsvector, p point, r int4range,
  ta text[], ia int[], e mood, ea mood[], dm mailbox, ds sealed, dc counts,
  da amount, dn nested_box, sp spot, pr pair, nu numeric(10,2), tz timestamptz,
  iv interval, mo money, u uuid, bt bit(3), vb varbit, big bigint, f float8
);
CREATE MATERIALIZED VIEW "Ledger Archive".shapes_view AS SELECT * FROM "Ledger Archive".shapes;
`

func TestScan_AViewsColumnsAreNamedAsTheSameColumnsOfATable(t *testing.T) {
	conn := vaultDatabase(t)
	ctx := context.Background()
	_, err := conn.Exec(ctx, everyShapeSchema)
	require.NoError(t, err)

	columns, err := verify.PostgresSource(conn).Columns(ctx)
	require.NoError(t, err)
	listed := map[string][]string{}
	for _, c := range columns {
		if c.Schema == "Ledger Archive" {
			listed[c.Table] = append(listed[c.Table], c.Name+" "+c.Type)
		}
	}
	require.NotEmpty(t, listed["shapes"])
	require.Equal(t, listed["shapes"], listed["shapes_view"],
		"a column of the view is listed under a different type name than the same column of its table")
	// The ones a domain decides, spelled out so that a failure names the shape
	// that broke rather than a list of thirty columns.
	require.Contains(t, listed["shapes_view"], "ds bytea")
	require.Contains(t, listed["shapes_view"], "dc ARRAY")
	require.Contains(t, listed["shapes_view"], "dm text")
	for _, entry := range listed["shapes_view"] {
		require.False(t, strings.HasPrefix(entry, "da "),
			"a domain over an integer is structural and not listed: %s", entry)
	}
}

// The view's half of the statement keeps information_schema's rule for which
// columns a role may see, so a verifier is shown the same view a table in its
// place would be shown. Without the rule a view the role was never granted is
// listed, its read is refused, and the scan fails a golden over a view while
// the table beside it, hidden the same way, is left out.
//
// One table and one view are granted a single column, and one of each is not
// granted at all. The scan runs as that role.
const grantedPeopleSchema = `
CREATE TABLE people (id int, email text, alias text);
INSERT INTO people VALUES (1, 'ada@lovelace-analytics.co.uk', 'ada@lovelace-analytics.co.uk');
CREATE TABLE people_copy AS SELECT * FROM people;
CREATE MATERIALIZED VIEW people_view AS SELECT * FROM people;
CREATE MATERIALIZED VIEW hidden_view AS SELECT * FROM people;
`

func TestScan_AViewIsHiddenFromARoleExactlyWhenATableWouldBe(t *testing.T) {
	conn := vaultDatabase(t)
	ctx := context.Background()
	_, err := conn.Exec(ctx, grantedPeopleSchema)
	require.NoError(t, err)

	// Roles belong to the whole server, so the name is this database's own
	// identifier, which no other database on the server has while this one
	// exists.
	var role string
	require.NoError(t, conn.QueryRow(ctx,
		`SELECT 'af_verify_reader_' || oid FROM pg_database WHERE datname = current_database()`).Scan(&role))
	ident := pgx.Identifier{role}.Sanitize()
	_, err = conn.Exec(ctx, "CREATE ROLE "+ident+" NOLOGIN")
	require.NoError(t, err)
	t.Cleanup(func() {
		bg := context.Background()
		_, _ = conn.Exec(bg, "RESET ROLE")
		_, _ = conn.Exec(bg, "DROP OWNED BY "+ident)
		_, _ = conn.Exec(bg, "DROP ROLE IF EXISTS "+ident)
	})
	_, err = conn.Exec(ctx, "GRANT SELECT (email) ON people_copy, people_view TO "+ident)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "SET ROLE "+ident)
	require.NoError(t, err)

	report, err := verify.Scan(ctx, conn, verify.Options{SampleSize: 100})
	require.NoError(t, err)
	require.NotEmpty(t, report.Skipped, "what the role cannot read did not pass, and nothing said so")
	for _, s := range report.Skipped {
		require.Contains(t, s, "this role may not read", "the scan listed a column the role cannot read")
	}
	var found []string
	for _, f := range report.Findings {
		found = append(found, f.Table+"."+f.Column+"/"+f.Detector)
	}
	require.ElementsMatch(t, []string{"people_copy.email/email", "people_view.email/email"}, found)
}

// A temporary view lives in the session that made it. It is not part of the
// golden, and another session cannot read it at all, so a scan that listed one
// would refuse a branch because an application connected to it happened to
// hold a temporary view, with "cannot access temporary tables of other
// sessions" as the reason it could not read the column. The scan never listed
// a temporary table, and a temporary view is left out the same way, whichever
// session holds it.
func TestScan_ATemporaryViewIsLeftOutAsATemporaryTableIs(t *testing.T) {
	conn := vaultDatabase(t)
	ctx := context.Background()
	other, err := pgx.ConnectConfig(ctx, conn.Config().Copy())
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.Close(context.Background()) })

	const held = `SELECT 'ada@lovelace-analytics.co.uk'::text AS email`
	_, err = other.Exec(ctx, "CREATE MATERIALIZED VIEW pg_temp.held_directory AS "+held)
	require.NoError(t, err)
	_, err = other.Exec(ctx, "CREATE TEMPORARY TABLE held_list AS "+held)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "CREATE MATERIALIZED VIEW pg_temp.own_directory AS "+held)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "CREATE TEMPORARY TABLE own_list AS "+held)
	require.NoError(t, err)

	report, err := verify.Scan(ctx, conn, verify.Options{SampleSize: 100, Unruled: unruledVault})
	require.NoError(t, err)
	require.Empty(t, report.Skipped, "a temporary view was listed and could not be read")
	for _, f := range report.Findings {
		require.Equal(t, "vault", f.Table, "only the vault table holds anything here: %v", f)
	}
}

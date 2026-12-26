package verify_test

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/verify"
)

// A table whose policy is keyed on a setting only the application makes, and
// which holds its owner to that policy. Nothing has masked it. The account
// numbers are the IBAN standard's own examples, which the scan finds when it is
// shown them; the addresses are on a reserved domain.
const tenantMembersSchema = `
CREATE TABLE tenant_members (id serial PRIMARY KEY, tenant text NOT NULL, email text NOT NULL, iban text NOT NULL);
INSERT INTO tenant_members (tenant, email, iban) VALUES
  ('acme', 'ada@example.test', 'GB82WEST12345698765432'), ('acme', 'alan@example.test', 'DE89370400440532013000');
ALTER TABLE tenant_members ENABLE ROW LEVEL SECURITY;
ALTER TABLE tenant_members FORCE ROW LEVEL SECURITY;
CREATE POLICY by_tenant ON tenant_members USING (tenant = current_setting('app.tenant', true));
`

// tenantMembersSkipped is the lines of a report's skipped list that name the
// table above.
func tenantMembersSkipped(report verify.Report) []string {
	var out []string
	for _, line := range report.Skipped {
		if strings.HasPrefix(line, "public.tenant_members.") {
			out = append(out, line)
		}
	}
	return out
}

// The scan as the table's owner is shown no rows, because nothing sets
// app.tenant for it. Each of the table's columns is listed as unread, and the
// report is not clean.
func TestScan_ATableAPolicyFiltersIsNotReadAsAnEmptyOne(t *testing.T) {
	conn := vaultDatabase(t)
	ctx := context.Background()
	_, err := conn.Exec(ctx, tenantMembersSchema)
	require.NoError(t, err)

	// A superuser is exempt from every policy, so this is the control: the
	// account numbers are there, and a scan that is shown them finds them.
	report, err := verify.Scan(ctx, conn, verify.Options{SampleSize: 100, Unruled: unruledVault})
	require.NoError(t, err)
	require.Empty(t, tenantMembersSkipped(report))
	var found bool
	for _, f := range report.Findings {
		found = found || (f.Table == "tenant_members" && f.Column == "iban" && f.Detector == "iban")
	}
	require.True(t, found, "the fixture is meant to hold account numbers the scan finds when it is shown them")

	// A role belongs to the server and not to the database, so it is named
	// after the database, which is already unique to this test and this run.
	// It is dropped before the database is: cleanups run last registered first.
	var database string
	require.NoError(t, conn.QueryRow(ctx, `SELECT current_database()`).Scan(&database))
	role := pgx.Identifier{"role_" + database}.Sanitize()
	t.Cleanup(func() {
		_, _ = conn.Exec(ctx, `RESET ROLE`)
		_, _ = conn.Exec(ctx, `DROP OWNED BY `+role)
		_, _ = conn.Exec(ctx, `DROP ROLE IF EXISTS `+role)
	})
	_, err = conn.Exec(ctx, `CREATE ROLE `+role+`; GRANT USAGE ON SCHEMA public TO `+role+
		`; ALTER TABLE tenant_members OWNER TO `+role+`; SET ROLE `+role)
	require.NoError(t, err)

	report, err = verify.Scan(ctx, conn, verify.Options{SampleSize: 100})
	require.NoError(t, err)

	skipped := tenantMembersSkipped(report)
	require.Len(t, skipped, 3, "tenant, email and iban are the three columns the scan would have sampled: %v", report.Skipped)
	require.Contains(t, strings.Join(skipped, " "), "public.tenant_members.iban: row security applies")
	require.Contains(t, skipped[0], "BYPASSRLS")
	require.False(t, report.Clean(), "a table the scan was shown none of is reported as not clean")
	all := strings.Join(report.Skipped, " ")
	for _, value := range []string{"GB82WEST", "DE89370400", "example.test", "acme"} {
		require.NotContains(t, all, value, "the note on an unread column names no value")
	}
}

package masking_test

// ROW SECURITY DECIDES WHAT A ROLE READS, AND SAYS NOTHING WHEN IT DOES.
//
// A role a policy applies to is shown the rows the policy allows and no others,
// with no error. A masking run as such a role is refused before it writes, and
// a role no policy applies to masks every row.

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/masking"
)

// tenantSchema is the shape a multi tenant application has: the policy is keyed
// on a setting the application makes on every connection, and the table is
// FORCEd so that the role that owns it is held to the policy too.
const tenantSchema = `
CREATE TABLE members (id integer PRIMARY KEY, tenant text NOT NULL, full_name text NOT NULL);
INSERT INTO members SELECT g, 'acme', 'Real Name ' || g FROM generate_series(1, 20) g;
ALTER TABLE members ENABLE ROW LEVEL SECURITY;
ALTER TABLE members FORCE ROW LEVEL SECURITY;
CREATE POLICY by_tenant ON members USING (tenant = current_setting('app.tenant', true));
`

// planDefaults plans the database with the default rules, as the role that
// opened the connection.
func planDefaults(t *testing.T, conn *pgx.Conn) masking.Plan {
	t.Helper()
	tables, err := masking.ReadCatalog(context.Background(), conn)
	require.NoError(t, err)
	rules, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rules.Assign(tables), "test")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
	require.NotEmpty(t, plan.Tables, "the fixture is meant to hold a column a rule rewrites")
	return plan
}

func TestApply_ATableThisRoleSeesThroughAPolicyIsRefusedBeforeAnythingIsWritten(t *testing.T) {
	for _, tc := range []struct {
		name   string
		schema string
		also   []string
	}{
		{
			// The owner sees no row at all: nothing sets app.tenant for it.
			"the owner of a table that forces its policies on its owner",
			tenantSchema,
			[]string{`ALTER TABLE members OWNER TO %s`},
		},
		{
			// Every row can be read and half of them can be updated.
			"a role that may read rows it may not update",
			`
CREATE TABLE members (id integer PRIMARY KEY, full_name text NOT NULL);
INSERT INTO members SELECT g, 'Real Name ' || g FROM generate_series(1, 20) g;
ALTER TABLE members ENABLE ROW LEVEL SECURITY;
CREATE POLICY members_read ON members FOR SELECT USING (true);
CREATE POLICY members_write ON members FOR UPDATE USING (id <= 10);
`,
			nil,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, _ := openLiveDatabase(t, tc.schema)
			ctx := context.Background()
			plan := planDefaults(t, conn)

			back := asRoleWithoutOwnership(t, conn, "members", tc.also...)
			exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
			require.NoError(t, err)
			res, err := exec.Apply(ctx, conn, plan)
			back()

			require.Error(t, err, "a run as a role a policy applies to is refused")
			require.True(t, res.Refused)
			require.Contains(t, err.Error(), "public.members")
			require.Contains(t, err.Error(), "BYPASSRLS")
			require.EqualValues(t, 20, queryOne(t, conn,
				`SELECT count(*) FROM members WHERE full_name LIKE 'Real Name%'`),
				"a refusal is meant to leave the copy as it was")
		})
	}
}

// A superuser is exempt from every policy, so the same table is masked whole
// and nothing about it is refused. This is the engine's own database, and it
// is what a role with BYPASSRLS gets too.
func TestApply_ARoleNoPolicyAppliesToMasksEveryRow(t *testing.T) {
	conn, done := openLiveDatabase(t, tenantSchema)
	defer done()

	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	res, err := exec.Apply(context.Background(), conn, planDefaults(t, conn))
	require.NoError(t, err)
	require.EqualValues(t, 20, res.Rows)
	require.Zero(t, queryOne(t, conn, `SELECT count(*) FROM members WHERE full_name LIKE 'Real Name%'`))
}

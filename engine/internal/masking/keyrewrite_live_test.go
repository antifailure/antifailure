package masking_test

// A TABLE WHOSE PRIMARY KEY IS REWRITTEN IS MASKED ONCE, NOT ONCE PER CHUNK IT
// LANDS IN.
//
// The chunks of a table are read in the order of its primary key and each one
// resumes after the last key the chunk before it read. When the key is itself
// rewritten, the row moves: its masked key lands anywhere in that order, and
// when it lands after the resume point a later chunk reads the row again and
// masks the masked value. Nothing ships unmasked, and nothing joins either: a
// column elsewhere that shares the link holds the value masked once.
//
// The fixtures need a key the plan rewrites, masked keys that land after a
// resume point, and a twin holding the same values under a key the plan leaves
// alone. The twin is the oracle: a shared link masks an equal input to an equal
// output, so a key masked exactly once is a key its twin also holds.

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/masking"
)

// rewrittenKeySchema holds sixty accounts keyed on a uuid that looks random, and
// their twins.
const rewrittenKeySchema = `
CREATE TABLE accounts (id uuid PRIMARY KEY, note text);
CREATE TABLE account_twins (n integer PRIMARY KEY, id uuid NOT NULL);
INSERT INTO accounts SELECT md5('account-' || g)::uuid, 'n' FROM generate_series(1, 60) g;
INSERT INTO account_twins SELECT g, md5('account-' || g)::uuid FROM generate_series(1, 60) g;
`

// orderedKeySchema holds sixty accounts whose keys count up from zero, the way
// a key that begins with a timestamp counts up, so every real key sorts before
// every masked one.
const orderedKeySchema = `
CREATE TABLE accounts (id uuid PRIMARY KEY, note text);
CREATE TABLE account_twins (n integer PRIMARY KEY, id uuid NOT NULL);
INSERT INTO accounts
  SELECT ('00000000-0000-7000-8000-' || lpad(g::text, 12, '0'))::uuid, 'n' FROM generate_series(1, 60) g;
INSERT INTO account_twins
  SELECT g, ('00000000-0000-7000-8000-' || lpad(g::text, 12, '0'))::uuid FROM generate_series(1, 60) g;
`

// compositeKeySchema holds sixty accounts in three tenants, keyed on the tenant
// and then the uuid, so the rewritten column is not the first of the key and a
// row moves inside its tenant.
const compositeKeySchema = `
CREATE TABLE accounts (tenant integer NOT NULL, id uuid NOT NULL, note text, PRIMARY KEY (tenant, id));
CREATE TABLE account_twins (n integer PRIMARY KEY, id uuid NOT NULL);
INSERT INTO accounts SELECT g % 3, md5('account-' || g)::uuid, 'n' FROM generate_series(1, 60) g;
INSERT INTO account_twins SELECT g, md5('account-' || g)::uuid FROM generate_series(1, 60) g;
`

// rewrittenKeyRules decide every column of the three fixtures. The tenant rule
// matches only the fixture that has the column.
var rewrittenKeyRules = []masking.Rule{
	{Table: "accounts", Column: "tenant", Transform: "preserve", Why: "decided"},
	{Table: "accounts", Column: "id", Transform: "uuid_remap", Link: "account", Why: "decided"},
	{Table: "accounts", Column: "note", Transform: "preserve", Why: "decided"},
	{Table: "account_twins", Column: "n", Transform: "preserve", Why: "decided"},
	{Table: "account_twins", Column: "id", Transform: "uuid_remap", Link: "account", Why: "decided"},
}

// realAccountKeys counts the accounts whose key is one the fixture inserted.
const realAccountKeys = `
SELECT count(*) FROM accounts a WHERE a.id IN (
  SELECT md5('account-' || g)::uuid FROM generate_series(1, 60) g
  UNION ALL
  SELECT ('00000000-0000-7000-8000-' || lpad(g::text, 12, '0'))::uuid FROM generate_series(1, 60) g)`

// accountsNoTwinHolds counts the accounts whose key is not in the twin, which
// are the keys that were not masked exactly once.
const accountsNoTwinHolds = `
SELECT count(*) FROM accounts a WHERE NOT EXISTS (SELECT 1 FROM account_twins w WHERE w.id = a.id)`

// rewrittenKeyPlan plans the accounts fixture and checks that the plan rewrites
// the key column and nothing else of accounts. A chunk of zero leaves the size
// the plan chose.
func rewrittenKeyPlan(t *testing.T, conn *pgx.Conn, key []string, chunk int) masking.Plan {
	t.Helper()
	tables, err := masking.ReadCatalog(context.Background(), conn)
	require.NoError(t, err)
	rules, err := masking.NewRuleSet(rewrittenKeyRules)
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rules.Assign(tables), "test")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))

	found := false
	for i := range plan.Tables {
		require.Equal(t, masking.DefaultChunkSize, plan.Tables[i].ChunkSize,
			"the plan asks for chunks, so reading the table whole is the executor's doing")
		if chunk > 0 {
			plan.Tables[i].ChunkSize = chunk
		}
		if plan.Tables[i].Table.Name == "accounts" {
			require.Equal(t, key, plan.Tables[i].OrderBy)
			require.Len(t, plan.Tables[i].Columns, 1, "the plan rewrites the key and nothing else")
			require.Equal(t, "id", plan.Tables[i].Columns[0].Column.Name)
			found = true
		}
	}
	require.True(t, found, "the plan does not rewrite accounts, so nothing below is measured")
	return plan
}

func TestApply_ARewrittenPrimaryKeyIsMaskedExactlyOnce(t *testing.T) {
	for _, tc := range []struct {
		name   string
		schema string
		key    []string
		chunk  int
	}{
		// Sixty rows in chunks of seven, so the table is nine chunks and a key
		// masked in an early one has most of the order left to land in.
		{name: "a table of many chunks", schema: rewrittenKeySchema, key: []string{"id"}, chunk: 7},
		// The plan's own chunk holds the whole table. The read after it starts
		// at the last real key, and every masked key is past that one.
		{name: "a table of one chunk whose keys sort before the masked ones", schema: orderedKeySchema, key: []string{"id"}},
		// The tenant is left alone, so only a check of every key column sees
		// that the order is being rewritten.
		{name: "the second column of the key", schema: compositeKeySchema, key: []string{"tenant", "id"}, chunk: 7},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, done := openLiveDatabase(t, tc.schema)
			defer done()
			ctx := context.Background()
			plan := rewrittenKeyPlan(t, conn, tc.key, tc.chunk)

			exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
			require.NoError(t, err)
			res, err := exec.Apply(ctx, conn, plan)
			require.NoError(t, err)

			require.EqualValues(t, 120, res.Rows,
				"sixty accounts and sixty twins, each written once; more means a row was read again after its key moved")
			require.EqualValues(t, 60, queryOne(t, conn, `SELECT count(*) FROM accounts`))
			require.Zero(t, queryOne(t, conn, realAccountKeys), "a key still holds the value production had")
			require.Zero(t, queryOne(t, conn, accountsNoTwinHolds),
				"a key was masked more than once, so the column that shares its link no longer joins it")
		})
	}
}

// The same table inside a deferred group, which pages through its tables on one
// transaction of its own and so has its own loop to get wrong. Here the foreign
// key is what notices: a parent masked twice leaves its children with no parent,
// and the group is refused before its commit.
func TestDeferredKeys_ARewrittenPrimaryKeyStillJoinsItsChildren(t *testing.T) {
	for _, tc := range []struct {
		name  string
		id    string
		chunk int
	}{
		{name: "a table of many chunks", id: `md5('owner-' || g)::uuid`, chunk: 7},
		{
			name: "a table of one chunk whose keys sort before the masked ones",
			id:   `('00000000-0000-7000-8000-' || lpad(g::text, 12, '0'))::uuid`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, done := openLiveDatabase(t, `
CREATE TABLE owners (id uuid PRIMARY KEY);
CREATE TABLE pets (n integer PRIMARY KEY, owner_id uuid NOT NULL REFERENCES owners(id));
INSERT INTO owners SELECT `+tc.id+` FROM generate_series(1, 60) g;
INSERT INTO pets SELECT g, `+tc.id+` FROM generate_series(1, 60) g;`)
			defer done()
			ctx := context.Background()

			tables, err := masking.ReadCatalog(ctx, conn)
			require.NoError(t, err)
			rules, err := masking.NewRuleSet([]masking.Rule{
				{Table: "owners", Column: "id", Transform: "uuid_remap", Link: "owner", Why: "decided"},
				{Table: "pets", Column: "n", Transform: "preserve", Why: "decided"},
				{Table: "pets", Column: "owner_id", Transform: "uuid_remap", Link: "owner", Why: "decided"},
			})
			require.NoError(t, err)
			plan := masking.BuildPlan(tables, rules.WithDeferredKeys().Assign(tables), "test")
			require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
			require.Len(t, plan.Tables, 2)
			for i := range plan.Tables {
				require.Equal(t, masking.DefaultChunkSize, plan.Tables[i].ChunkSize)
				if tc.chunk > 0 {
					plan.Tables[i].ChunkSize = tc.chunk
				}
			}

			exec, err := masking.NewExecutor(masking.ExecutorOptions{
				Key: testKey(t), Clock: clock.New(), AllowDeferredKeys: true,
			})
			require.NoError(t, err)
			res, err := exec.Apply(ctx, conn, plan)
			require.NoError(t, err)

			require.EqualValues(t, 120, res.Rows, "sixty owners and sixty pets, each written once")
			require.Zero(t, queryOne(t, conn,
				`SELECT count(*) FROM owners WHERE id IN (SELECT `+tc.id+` FROM generate_series(1, 60) g)`),
				"a key still holds the value production had")
			require.EqualValues(t, 60, queryOne(t, conn,
				`SELECT count(*) FROM pets p JOIN owners o ON o.id = p.owner_id`),
				"every pet still joins its owner")
		})
	}
}

// cancelOnLoad is a Checkpointer that ends the run the moment the executor asks
// where one table got to, which is before that table's first read.
type cancelOnLoad struct {
	memoryCheckpoints
	table  string
	cancel context.CancelFunc
}

func (c *cancelOnLoad) Load(ctx context.Context, table string) (string, bool, error) {
	if table == c.table {
		c.cancel()
	}
	return c.memoryCheckpoints.Load(ctx, table)
}

// A table read whole takes no checkpoint, so a run interrupted inside it must
// not say the next run resumes there. The twin, whose key is left alone, is the
// control: interrupted the same way, it does say so.
func TestApply_ARewrittenPrimaryKeyIsNeverCheckpointed(t *testing.T) {
	for _, tc := range []struct {
		table     string
		resumable bool
		says      string
	}{
		{table: "public.accounts", resumable: false, says: "cannot carry on from here"},
		{table: "public.account_twins", resumable: true, says: "resumes after"},
	} {
		t.Run(tc.table, func(t *testing.T) {
			conn, done := openLiveDatabase(t, rewrittenKeySchema)
			defer done()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			plan := rewrittenKeyPlan(t, conn, []string{"id"}, 7)

			checkpoints := &cancelOnLoad{
				memoryCheckpoints: memoryCheckpoints{saved: map[string]string{}},
				table:             tc.table, cancel: cancel,
			}
			exec, err := masking.NewExecutor(masking.ExecutorOptions{
				Key: testKey(t), Clock: clock.New(), Checkpoints: checkpoints,
			})
			require.NoError(t, err)
			_, err = exec.Apply(ctx, conn, plan)

			var interrupted *masking.InterruptedError
			require.ErrorAs(t, err, &interrupted)
			require.Equal(t, tc.table, interrupted.Table)
			require.Equal(t, tc.resumable, interrupted.Resumable)
			require.Contains(t, err.Error(), tc.says)
		})
	}

	t.Run("a finished run saved a position for the twin alone", func(t *testing.T) {
		conn, done := openLiveDatabase(t, rewrittenKeySchema)
		defer done()
		ctx := context.Background()
		plan := rewrittenKeyPlan(t, conn, []string{"id"}, 7)

		checkpoints := &memoryCheckpoints{saved: map[string]string{}}
		exec, err := masking.NewExecutor(masking.ExecutorOptions{
			Key: testKey(t), Clock: clock.New(), Checkpoints: checkpoints,
		})
		require.NoError(t, err)
		_, err = exec.Apply(ctx, conn, plan)
		require.NoError(t, err)
		require.Contains(t, checkpoints.saved, "public.account_twins")
		require.NotContains(t, checkpoints.saved, "public.accounts")
		require.Zero(t, queryOne(t, conn, accountsNoTwinHolds))
	})
}

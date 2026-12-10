package masking_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/masking"
)

const castSessionsSchema = `
CREATE DOMAIN "odd (name)" AS text;
CREATE TABLE cast_sessions (
  id      integer PRIMARY KEY,
  odd     "odd (name)"[],
  names   varchar(20)[],
  amounts numeric(10,2)[],
  plain   text[]
);
INSERT INTO cast_sessions (id, odd, names, amounts, plain) VALUES
  (1, ARRAY['a', 'b'], ARRAY['x', 'y'], ARRAY[1.23, 4.56], ARRAY['p', 'q']),
  (2, ARRAY['c'], ARRAY['z'], ARRAY[7.89], ARRAY['r']);
`

func TestUpdate_ArrayCastComesFromTheCatalog(t *testing.T) {
	conn, done := openLiveDatabase(t, castSessionsSchema)
	defer done()
	ctx := context.Background()

	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	var targetTable masking.Table
	for _, tbl := range tables {
		if tbl.Name == "cast_sessions" {
			targetTable = tbl
			break
		}
	}
	require.NotEmpty(t, targetTable.Name, "cast_sessions table not found")

	// Assert BareType for each array column
	cols := map[string]masking.ColumnInfo{}
	for _, c := range targetTable.Columns {
		cols[c.Name] = c
	}

	require.Equal(t, `"odd (name)"[]`, cols["odd"].BareType, "BareType for odd column")
	require.Equal(t, `character varying[]`, cols["names"].BareType, "BareType for names column")
	require.Equal(t, `numeric[]`, cols["amounts"].BareType, "BareType for amounts column")
	require.Equal(t, `text[]`, cols["plain"].BareType, "BareType for plain column")

	// Build rules
	rules, err := masking.NewRuleSet([]masking.Rule{
		{Table: "cast_sessions", Column: "odd", Transform: "nullify", Why: "domain array"},
		{Table: "cast_sessions", Column: "names", Transform: "each:hash_hex", Why: "varchar array"},
		{Table: "cast_sessions", Column: "amounts", Transform: "nullify", Why: "numeric array"},
		{Table: "cast_sessions", Column: "plain", Transform: "each:hash_hex", Why: "text array"},
	})
	require.NoError(t, err)

	assignments := rules.Assign([]masking.Table{targetTable})
	plan := masking.BuildPlan([]masking.Table{targetTable}, assignments, "test")
	require.True(t, plan.Runnable(), "plan should be runnable: %v", masking.DescribeProblems(plan.Problems))

	key, err := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: key, Clock: clock.New()})
	require.NoError(t, err)

	res, err := exec.Apply(ctx, conn, plan)
	require.NoError(t, err)
	require.Equal(t, int64(2), res.Rows)

	// Verify results
	// odd IS NULL
	n := queryOne(t, conn, `SELECT count(*) FROM cast_sessions WHERE odd IS NULL`)
	require.Equal(t, int64(2), n, "odd must be NULL")

	// amounts IS NULL
	n = queryOne(t, conn, `SELECT count(*) FROM cast_sessions WHERE amounts IS NULL`)
	require.Equal(t, int64(2), n, "amounts must be NULL")

	// names changed and cardinality kept
	n = queryOne(t, conn, `SELECT count(*) FROM cast_sessions WHERE cardinality(names) = 2 AND id = 1`)
	require.Equal(t, int64(1), n, "row 1 names cardinality must be 2")
	n = queryOne(t, conn, `SELECT count(*) FROM cast_sessions WHERE cardinality(names) = 1 AND id = 2`)
	require.Equal(t, int64(1), n, "row 2 names cardinality must be 1")
	n = queryOne(t, conn, `SELECT count(*) FROM cast_sessions WHERE names::text LIKE '%x%' OR names::text LIKE '%y%' OR names::text LIKE '%z%'`)
	require.Zero(t, n, "names must not contain original values")

	// plain changed
	n = queryOne(t, conn, `SELECT count(*) FROM cast_sessions WHERE plain::text LIKE '%p%' OR plain::text LIKE '%q%' OR plain::text LIKE '%r%'`)
	require.Zero(t, n, "plain must not contain original values")
	n = queryOne(t, conn, `SELECT count(*) FROM cast_sessions WHERE cardinality(plain) = 2 AND id = 1`)
	require.Equal(t, int64(1), n, "row 1 plain cardinality must be 2")
	n = queryOne(t, conn, `SELECT count(*) FROM cast_sessions WHERE cardinality(plain) = 1 AND id = 2`)
	require.Equal(t, int64(1), n, "row 2 plain cardinality must be 1")
}

func TestUpdate_ArrayCastHandBuiltTable(t *testing.T) {
	// Hand built table with BareType set
	table := masking.Table{
		Schema: "public", Name: "hand_built", PrimaryKey: []string{"id"},
		Engine: "postgres",
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "arr", Type: "ARRAY", SQLType: "text[]", BareType: `"odd (name)"[]`, Nullable: true},
		},
	}

	tp := masking.TablePlan{
		Table: table,
		Columns: []masking.Assignment{
			{Table: table, Column: table.Columns[1], Transform: "each:hash_hex"},
		},
		OrderBy: []string{"id"},
	}

	stmt := tp.Compile()
	// The compiled statement should contain ::text::"odd (name)"[]
	require.Contains(t, stmt.SQL, `::text::"odd (name)"[]`, "compiled statement for hand built table with BareType")

	// Hand built table with empty BareType
	table2 := masking.Table{
		Schema: "public", Name: "hand_built2", PrimaryKey: []string{"id"},
		Engine: "postgres",
		Columns: []masking.ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: "arr", Type: "ARRAY", SQLType: "text[]", BareType: "", Nullable: true},
		},
	}

	tp2 := masking.TablePlan{
		Table: table2,
		Columns: []masking.Assignment{
			{Table: table2, Column: table2.Columns[1], Transform: "each:hash_hex"},
		},
		OrderBy: []string{"id"},
	}

	stmt2 := tp2.Compile()
	// The compiled statement should NOT contain ::text::
	require.NotContains(t, stmt2.SQL, `::text::`, "compiled statement for hand built table without BareType")
}

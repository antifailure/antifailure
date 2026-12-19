package masking

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// Which tables are read whole. The live tests show what goes wrong when one
// that should be is not; this one holds the line the other way as well, because
// a table read whole is held in memory and takes no checkpoint, so only a table
// that needs it may lose its chunks.
func TestReadWhole_OnlyATableWhoseKeyIsRewrittenLosesItsChunks(t *testing.T) {
	t.Parallel()
	rewrite := func(names ...string) []Assignment {
		out := make([]Assignment, 0, len(names))
		for _, n := range names {
			out = append(out, Assignment{Column: ColumnInfo{Name: n}, Transform: "uuid_remap"})
		}
		return out
	}
	for _, tc := range []struct {
		name  string
		plan  TablePlan
		whole bool
	}{
		{
			name: "the key is left alone",
			plan: TablePlan{OrderBy: []string{"id"}, Columns: rewrite("email", "name")},
		},
		{
			name:  "the key is rewritten",
			plan:  TablePlan{OrderBy: []string{"id"}, Columns: rewrite("email", "id")},
			whole: true,
		},
		{
			name:  "the first column of a key of two is rewritten",
			plan:  TablePlan{OrderBy: []string{"tenant", "id"}, Columns: rewrite("tenant")},
			whole: true,
		},
		{
			name:  "the last column of a key of two is rewritten",
			plan:  TablePlan{OrderBy: []string{"tenant", "id"}, Columns: rewrite("id")},
			whole: true,
		},
		{
			name: "a key of two is left alone",
			plan: TablePlan{OrderBy: []string{"tenant", "id"}, Columns: rewrite("email")},
		},
		{
			// Reviewed columns are never written, so a preserved key does not move.
			name: "the key is preserved and another column is rewritten",
			plan: TablePlan{
				OrderBy: []string{"id"}, Columns: rewrite("email"),
				Reviewed: []Assignment{{Column: ColumnInfo{Name: "id"}, Transform: PreserveTransform}},
			},
		},
		{
			// A column is matched by its whole name, not by a part of it.
			name: "a rewritten column's name contains the key's",
			plan: TablePlan{OrderBy: []string{"id"}, Columns: rewrite("user_id", "ID")},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.plan.ChunkSize = DefaultChunkSize
			got := readWhole(tc.plan)
			require.Equal(t, tc.whole, rewritesKey(tc.plan))
			if tc.whole {
				require.Zero(t, got.ChunkSize)
			} else {
				require.Equal(t, DefaultChunkSize, got.ChunkSize)
			}
			require.Equal(t, DefaultChunkSize, tc.plan.ChunkSize, "the caller's plan is not changed")
			require.Equal(t, tc.plan.OrderBy, got.OrderBy)
			require.Equal(t, tc.plan.Columns, got.Columns)
		})
	}

	t.Run("a table with no key was whole already", func(t *testing.T) {
		t.Parallel()
		plan := TablePlan{Columns: rewrite("id")}
		require.False(t, rewritesKey(plan))
		require.Equal(t, plan, readWhole(plan))
	})
}

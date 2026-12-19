package insights

import (
	"testing"

	"github.com/stretchr/testify/require"
	"pgregory.net/rapid"
)

func statements(n int) []Query {
	out := make([]Query, n)
	for i := range out {
		out[i] = Query{ID: int64(i + 1), TotalMs: float64(n - i)}
	}
	return out
}

// Collect asks the database for one statement more than it keeps, and this is
// what turns that list into the part a report shows, the part it remembers,
// and whether there was more.
func TestCutStatements(t *testing.T) {
	t.Parallel()

	shown, below, reach := cutStatements(statements(12), 20, 1000)
	require.Len(t, shown, 12)
	require.Empty(t, below)
	require.Equal(t, ReachAll, reach, "fewer than the report shows is everything there was")

	shown, below, reach = cutStatements(statements(20), 20, 1000)
	require.Len(t, shown, 20)
	require.Empty(t, below)
	require.Equal(t, ReachAll, reach)

	shown, below, reach = cutStatements(statements(53), 20, 1000)
	require.Len(t, shown, 20)
	require.Len(t, below, 33)
	require.Equal(t, ReachAll, reach)
	require.Equal(t, int64(1), shown[0].ID, "the costliest first, in the order the database gave them")
	require.Equal(t, int64(21), below[0].ID, "and the remembered ones carry on from where the shown ones stop")

	_, below, reach = cutStatements(statements(1000), 20, 1000)
	require.Len(t, below, 980)
	require.Equal(t, ReachAll, reach, "exactly as many as are kept is still everything")

	shown, below, reach = cutStatements(statements(1001), 20, 1000)
	require.Len(t, shown, 20)
	require.Len(t, below, 980)
	require.Equal(t, ReachCut, reach, "the one extra row is the proof that the list went on")

	// The two lists are one array. Something appended to the shown one must
	// not land on the first statement that is only remembered.
	shown, below, _ = cutStatements(statements(53), 20, 1000)
	_ = append(shown, Query{ID: 999})
	require.Equal(t, int64(21), below[0].ID)
}

// However many statements there are and wherever the cuts fall: nothing is
// lost above the depth, nothing is shown twice, the order is the database's,
// and the reach is "cut" exactly when something was left behind.
func TestCutStatements_KeepsEveryStatementOnceInOrder(t *testing.T) {
	t.Parallel()
	rapid.Check(t, func(t *rapid.T) {
		n := rapid.IntRange(0, 60).Draw(t, "recorded")
		limit := rapid.IntRange(1, 25).Draw(t, "limit")
		depth := rapid.IntRange(limit, 40).Draw(t, "depth")

		shown, below, reach := cutStatements(statements(n), limit, depth)

		kept := n
		if kept > depth {
			kept = depth
		}
		if len(shown)+len(below) != kept {
			t.Fatalf("kept %d of %d statements at depth %d", len(shown)+len(below), n, depth)
		}
		if len(shown) > limit {
			t.Fatalf("showed %d statements with a limit of %d", len(shown), limit)
		}
		if len(below) > 0 && len(shown) != limit {
			t.Fatalf("remembered %d statements while showing only %d of %d", len(below), len(shown), limit)
		}
		for i, q := range append(append([]Query{}, shown...), below...) {
			if q.ID != int64(i+1) {
				t.Fatalf("position %d holds statement %d", i, q.ID)
			}
		}
		if want := n > depth; (reach == ReachCut) != want {
			t.Fatalf("reach %q for %d statements at depth %d", reach, n, depth)
		}
	})
}

// A statement is in at most one of the four places a comparison can put it,
// and a baseline that holds everything leaves none unjudged.
func TestCompareTo_PutsEachStatementInAtMostOnePlace(t *testing.T) {
	t.Parallel()
	rapid.Check(t, func(t *rapid.T) {
		query := rapid.Custom(func(t *rapid.T) Query {
			calls := rapid.Int64Range(1, 500).Draw(t, "calls")
			total := rapid.Float64Range(0.01, 200).Draw(t, "total")
			return Query{ID: rapid.Int64Range(1, 30).Draw(t, "id"), Calls: calls, TotalMs: total, MeanMs: total / float64(calls)}
		})
		distinct := func(label string) []Query {
			seen := map[int64]bool{}
			var out []Query
			for _, q := range rapid.SliceOfN(query, 0, 20).Draw(t, label) {
				if !seen[q.ID] {
					seen[q.ID] = true
					out = append(out, q)
				}
			}
			return out
		}
		base := distinct("baseline")
		split := rapid.IntRange(0, len(base)).Draw(t, "shown")
		reach := rapid.SampledFrom([]Reach{ReachAll, ReachCut, ""}).Draw(t, "reach")
		baseline := Report{Queries: base[:split], Below: base[split:], Reach: reach}
		if reach == "" {
			baseline.Below = nil
		}
		now := Report{Queries: distinct("now")}

		diff := now.CompareTo(baseline, Thresholds{})

		known := map[int64]bool{}
		for _, q := range append(append([]Query{}, baseline.Queries...), baseline.Below...) {
			known[q.ID] = true
		}
		unknown := 0
		for _, q := range now.Queries {
			if !known[q.ID] {
				unknown++
			}
		}
		if len(diff.NewQueries)+diff.Unjudged != unknown {
			t.Fatalf("%d statements the baseline never recorded became %d new and %d unjudged",
				unknown, len(diff.NewQueries), diff.Unjudged)
		}
		for _, q := range diff.NewQueries {
			if known[q.ID] {
				t.Fatalf("statement %d is in the baseline and was called new", q.ID)
			}
		}
		if reach == ReachAll && diff.Unjudged != 0 {
			t.Fatalf("a baseline that holds everything left %d statements unjudged", diff.Unjudged)
		}
	})
}

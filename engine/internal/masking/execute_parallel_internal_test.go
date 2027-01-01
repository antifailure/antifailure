package masking

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// Pure tests of the parallel planner: no database. Every table is in public and
// every rewrite uses uuid_remap, which is any non-preserve transform.

func ptable(name string) Table {
	return Table{Schema: "public", Name: name, PrimaryKey: []string{"id"}}
}

// rewritten makes a plan table that rewrites each named column.
func rewritten(name string, cols ...string) TablePlan {
	tp := TablePlan{Table: ptable(name), ChunkSize: DefaultChunkSize, OrderBy: []string{"id"}}
	for _, c := range cols {
		tp.Columns = append(tp.Columns, Assignment{
			Table: tp.Table, Column: ColumnInfo{Name: c}, Transform: "uuid_remap",
		})
	}
	return tp
}

// fkey is a single column foreign key from child.childCol to parent.parentCol.
func fkey(name, child, childCol, parent, parentCol, onUpdate, onDelete string) foreignKey {
	return foreignKey{
		name:        name,
		childSchema: "public", childTable: child, childCols: []string{childCol},
		parentSchema: "public", parentTable: parent, parentCols: []string{parentCol},
		onUpdate: onUpdate, onDelete: onDelete,
	}
}

// unitNames lists each unit's tables by name, in the order the planner gives.
func unitNames(units [][]TablePlan) [][]string {
	out := make([][]string, 0, len(units))
	for _, u := range units {
		names := make([]string, 0, len(u))
		for _, tp := range u {
			names = append(names, tp.Table.Name)
		}
		out = append(out, names)
	}
	return out
}

func TestParallelMaskingNeverSplitsLinkedTables(t *testing.T) {
	t.Run("a cascade pair with a rewritten referenced key shares a unit", func(t *testing.T) {
		plan := Plan{Tables: []TablePlan{
			rewritten("profiles", "ref"),
			rewritten("profile_notes", "body"),
			rewritten("independent", "memo"),
		}}
		fks := []foreignKey{fkey("notes_profile_fk", "profile_notes", "profile_ref", "profiles", "ref", "c", "a")}
		units := maskUnits(plan, fks, nil, nil, nil)
		require.Equal(t, [][]string{{"profiles", "profile_notes"}, {"independent"}}, unitNames(units))
	})

	t.Run("a cascade with no rewritten key still shares a unit, because the database writes the child", func(t *testing.T) {
		plan := Plan{Tables: []TablePlan{
			rewritten("tickets", "title"),
			rewritten("comments", "body"),
			rewritten("other", "memo"),
		}}
		fks := []foreignKey{fkey("comments_ticket_fk", "comments", "ticket_id", "tickets", "id", "a", "n")}
		units := maskUnits(plan, fks, nil, nil, nil)
		require.Equal(t, [][]string{{"tickets", "comments"}, {"other"}}, unitNames(units),
			"ON DELETE SET NULL from a planned parent is a cascade, whatever the key rewrite")
	})

	t.Run("a deferred group is one unit, in its own order, and never split", func(t *testing.T) {
		plan := Plan{Tables: []TablePlan{
			rewritten("parents", "ref"),
			rewritten("kids", "parent_ref"),
			rewritten("hub", "label"),
			rewritten("zeta", "memo"),
		}}
		key := fkey("kids_parent_fk", "kids", "parent_ref", "parents", "ref", "a", "a")
		units := maskUnits(plan, []foreignKey{key}, []foreignKey{key}, nil, nil)
		require.Equal(t, [][]string{{"parents", "kids"}, {"hub"}, {"zeta"}}, unitNames(units))
	})

	t.Run("a deferred group keeps its order inside the unit when another table joins it", func(t *testing.T) {
		// kids comes first in plan order, but the group is written first inside its
		// unit, and the table that joins through a cascade follows the group.
		plan := Plan{Tables: []TablePlan{
			rewritten("tags", "memo"),
			rewritten("kids", "parent_ref"),
			rewritten("parents", "ref"),
		}}
		key := fkey("kids_parent_fk", "kids", "parent_ref", "parents", "ref", "a", "a")
		cascade := fkey("tags_kid_fk", "tags", "kid_id", "kids", "id", "c", "a")
		units := maskUnits(plan, []foreignKey{key, cascade}, []foreignKey{key}, nil, nil)
		require.Equal(t, [][]string{{"kids", "parents", "tags"}}, unitNames(units))
	})

	t.Run("tables that inherit share a unit with every table above them, planned or not", func(t *testing.T) {
		plan := Plan{Tables: []TablePlan{
			rewritten("child", "extra"),
			rewritten("apart", "memo"),
			rewritten("grandchild", "deep"),
			rewritten("sibling", "extra"),
		}}
		qualified := func(name string) string { return rewritten(name, "x").Table.String() }
		units := maskUnits(plan, nil, nil, []inheritance{
			{child: qualified("child"), parent: qualified("parent")},
			{child: qualified("sibling"), parent: qualified("parent")},
			{child: qualified("grandchild"), parent: qualified("child")},
		}, nil)
		require.Equal(t, [][]string{{"child", "grandchild", "sibling"}, {"apart"}}, unitNames(units))
	})

	t.Run("a chain of foreign keys that each reach a rewritten column is one unit", func(t *testing.T) {
		plan := Plan{Tables: []TablePlan{
			rewritten("a", "id"),
			rewritten("b", "a_id"),
			rewritten("c", "b_id"),
			rewritten("d", "memo"),
		}}
		fks := []foreignKey{
			fkey("b_a_fk", "b", "a_id", "a", "id", "a", "a"),
			fkey("c_b_fk", "c", "b_id", "b", "id", "a", "a"),
		}
		units := maskUnits(plan, fks, nil, nil, nil)
		require.Equal(t, [][]string{{"a", "b", "c"}, {"d"}}, unitNames(units))
	})

	t.Run("a child with an unrewritten foreign key to a hub stays apart from the hub", func(t *testing.T) {
		plan := Plan{Tables: []TablePlan{
			rewritten("hub_sites", "label"),
			rewritten("site_visits", "note"),
			rewritten("audit", "note"),
		}}
		fks := []foreignKey{fkey("visits_site_fk", "site_visits", "site_id", "hub_sites", "id", "a", "a")}
		units := maskUnits(plan, fks, nil, nil, nil)
		require.Equal(t, [][]string{{"hub_sites"}, {"site_visits"}, {"audit"}}, unitNames(units))
	})

	t.Run("two planned tables that both reach one unplanned child share a unit", func(t *testing.T) {
		plan := Plan{Tables: []TablePlan{
			rewritten("left", "ref"),
			rewritten("right", "ref"),
			rewritten("apart", "memo"),
		}}
		// The shared child is not in the plan. Writing left and right at once would
		// have both change its rows, so they must be one unit.
		fks := []foreignKey{
			fkey("shared_left_fk", "shared", "left_ref", "left", "ref", "a", "a"),
			fkey("shared_right_fk", "shared", "right_ref", "right", "ref", "a", "a"),
		}
		units := maskUnits(plan, fks, nil, nil, nil)
		require.Equal(t, [][]string{{"left", "right"}, {"apart"}}, unitNames(units))
	})
}

func TestChooseWorkers(t *testing.T) {
	cases := []struct {
		name                  string
		parallel, units, cpus int
		maxConns, backends    int64
		want                  int
	}{
		{"the requested four", 4, 11, 16, 100, 20, 4},
		{"no more workers than units", 4, 3, 16, 100, 20, 3},
		{"no more workers than CPUs", 4, 11, 2, 100, 20, 2},
		{"exactly enough free connections", 4, 11, 16, 30, 20, 4},
		{"two free connections leave two workers", 4, 11, 16, 27, 20, 2},
		{"one free connection is serial", 4, 11, 16, 26, 20, 1},
		{"no free connections is serial", 4, 11, 16, 10, 20, 0},
		{"a parallel of one is serial", 1, 11, 16, 100, 20, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, c.want, chooseWorkers(c.parallel, c.units, c.cpus, c.maxConns, c.backends))
		})
	}
}

// A worker still connecting when the run is interrupted says nothing about the
// database, and one the database turned away does.
func TestAWorkerCutShortWhileConnectingIsNotARefusal(t *testing.T) {
	t.Parallel()
	refused := errors.New("the database turned the connection away")
	for name, interrupted := range map[string]bool{"interrupted": true, "refused": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			run := &parallelRun{cancel: cancel}
			queue := &unitQueue{order: []int{0}}
			e := &Executor{connect: func(context.Context) (*pgx.Conn, error) {
				if interrupted {
					cancel()
				}
				return nil, refused
			}}
			e.parallelWorker(ctx, run, queue, nil, nil)

			_, _, err := run.totals()
			_, waiting := queue.pending()
			require.True(t, waiting, "the unit it never reached has to be reported as not done")
			if interrupted {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, "opening a connection for a parallel worker")
		})
	}
}

// A key can point at one partition by itself. Its table and the rows behind the key
// are written on one connection, under the name the plan has for that table.
func TestMaskUnits_AKeyThatPointsAtAPartitionKeepsBothTablesTogether(t *testing.T) {
	plan := Plan{Tables: []TablePlan{
		{Table: Table{Schema: "public", Name: "kids"}, Columns: []Assignment{{Column: ColumnInfo{Name: "note"}, Transform: "free_text"}}},
		{Table: Table{Schema: "public", Name: "people"}, Columns: []Assignment{{Column: ColumnInfo{Name: "ref"}, Transform: "uuid_remap"}}},
	}}
	key := fkey("kids_at_one", "kids", "ref", "people_1", "ref", "c", "a")
	key.parentRoot = "public.people"
	require.Len(t, maskUnits(plan, []foreignKey{key}, nil, nil, nil), 1)
}

// A table that no plan names can stand between two that are written: a key fills it, and
// another key goes on from there. They share rows, so one connection writes both.
func TestMaskUnits_AValueThatPassesThroughATableOutsideThePlanKeepsBothEndsTogether(t *testing.T) {
	plan := Plan{Tables: []TablePlan{
		{Table: Table{Schema: "public", Name: "kids"}, Columns: []Assignment{{Column: ColumnInfo{Name: "note"}, Transform: "free_text"}}},
		{Table: Table{Schema: "public", Name: "people"}, Columns: []Assignment{{Column: ColumnInfo{Name: "email"}, Transform: "email"}}},
	}}
	keys := []foreignKey{fkey("mid_people", "mid", "email", "people", "email", "c", "a"), fkey("kids_mid", "kids", "low", "mid", "low", "c", "a")}
	require.Len(t, maskUnits(plan, keys, nil, nil, computedColumns{"public.mid": {"email": {"low"}}}), 1)
	require.Len(t, maskUnits(plan, keys, nil, nil, nil), 2, "without the computed column nothing joins them")
}

package insights

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestShapeOf_OneStatementIsOneShape(t *testing.T) {
	for name, c := range map[string][2]string{
		"a batch of another size": {"SELECT * FROM a WHERE id IN ($1, $2, $3)", "SELECT * FROM a WHERE id IN ($1)"},
		"rows of an insert":       {"INSERT INTO a VALUES ($1, $2), ($3, $4)", "INSERT INTO a VALUES ($1, $2)"},
		"a value kept as written": {"SELECT * FROM a LIMIT 1", "SELECT * FROM a LIMIT $2"},
		"a text kept as written":  {"SELECT * FROM a WHERE b = 'it''s'", "SELECT * FROM a WHERE b = $1"},
		"a comment with a trace":  {"SELECT 1 /* trace=ab12 */ FROM a", "SELECT $1\n  FROM a -- here"},
	} {
		require.Equal(t, shapeOf(c[0]), shapeOf(c[1]), name)
	}
	require.NotEqual(t, shapeOf("SELECT * FROM t1"), shapeOf("SELECT * FROM t2"), "a name is not a value")
}

func at(second int) time.Time { return time.Unix(int64(second), 0) }

func counts(t *testing.T, second int, qs ...Query) Counts {
	t.Helper()
	c, err := countsOf(qs, at(second))
	require.NoError(t, err)
	return c
}

func TestCounts_OnlyWhatTheApplicationAskedInBetween(t *testing.T) {
	before := counts(t, 0, Query{Text: "SELECT * FROM a WHERE id = $1", Calls: 100}, Query{Text: "SELECT * FROM old", Calls: 7})
	after := counts(t, 60,
		// Two database users ran it, and one of them with a longer list.
		Query{Text: "SELECT * FROM a WHERE id = $1", Calls: 104}, Query{Text: "SELECT * FROM a WHERE id = 5", Calls: 2, TotalMs: 3},
		Query{Text: "SELECT * FROM old", Calls: 7},
		Query{Text: "ALTER TABLE a ADD b int", Calls: 1}, Query{Text: "BEGIN", Calls: 90},
		Query{Text: "SELECT oid FROM pg_catalog.pg_type", Calls: 90},
		Query{Text: "SELECT x FROM information_schema.tables", Calls: 90},
		Query{Text: "SELECT * FROM (SELECT id FROM a\n) AS af_invariant LIMIT $1", Calls: 90})
	w, err := after.Since(before)
	require.NoError(t, err)
	require.Equal(t, time.Minute, w.Took)
	require.Len(t, w.Statements, 1)
	require.Equal(t, int64(6), w.Statements["SELECT * FROM a WHERE id = ?"].Calls)
}

func TestCounts_WhatCannotBeCountedIsAnError(t *testing.T) {
	before := counts(t, 0, Query{Text: "SELECT * FROM a", Calls: 9})
	for name, after := range map[string]Counts{
		"reset":   counts(t, 60, Query{Text: "SELECT * FROM a", Calls: 3}),
		"dropped": counts(t, 60, Query{Text: "SELECT * FROM b", Calls: 3}),
	} {
		_, err := after.Since(before)
		require.ErrorContains(t, err, "dropped some of its query counts", name)
	}
	// Nothing was asked before, so no count can go down.
	fresh, forgot := counts(t, 0), counts(t, 60)
	fresh.reset, forgot.reset = at(-100), at(30)
	_, err := forgot.Since(fresh)
	require.ErrorContains(t, err, "dropped some of its query counts")
	forgot.reset = fresh.reset
	_, err = forgot.Since(fresh)
	require.NoError(t, err, "no query at all is an answer too")
	hidden := func(calls int64) Query { return Query{Text: "<insufficient privilege>", Calls: calls} }
	_, err = counts(t, 60, hidden(3), hidden(4)).Since(counts(t, 0, hidden(3), hidden(3)))
	require.ErrorContains(t, err, "may not read")
	w, err := counts(t, 60, hidden(3), Query{Text: "SELECT * FROM a", Calls: 1}).Since(counts(t, 0, hidden(3)))
	require.NoError(t, err, "whoever made the copy asked that before")
	require.Len(t, w.Statements, 1)
	_, err = countsOf(make([]Query, countDepth+1), at(0))
	require.ErrorContains(t, err, "more than 10000")
}

func work(seconds int, calls int64) Work {
	w := Work{Took: time.Duration(seconds) * time.Second, Statements: map[string]Query{}}
	if calls > 0 {
		w.Statements["q"] = Query{Text: "q", Calls: calls}
	}
	return w
}

// byItself is a query that also ran while nobody used the application.
func byItself(w Work, calls int64) Work {
	w.Idle = map[string]Query{"q": {Text: "q", Calls: calls}}
	return w
}

// Somebody adds a column or a filter, and the statement has another text.
func TestMoreThan_AQueryWithAnotherTextIsNotNew(t *testing.T) {
	asked := func(calls map[string]int64) Work {
		w := Work{Took: time.Minute, Statements: map[string]Query{}}
		for text, n := range calls {
			w.Statements[shapeOf(text)] = Query{Text: text, Calls: n}
		}
		return w
	}
	const old, joined = "SELECT id FROM orders WHERE cart = $1", "SELECT id FROM orders o JOIN items i ON i.o = o.id"
	base := asked(map[string]int64{old: 40, joined: 5})
	for name, c := range map[string]struct {
		now           map[string]int64
		busier, added int
	}{
		"a column added":             {map[string]int64{`SELECT id, note FROM "orders" WHERE cart = $1`: 40, joined: 5}, 0, 0},
		"a filter added":             {map[string]int64{old + " AND deleted_at IS NULL": 40, joined: 5}, 0, 0},
		"a column and a loop":        {map[string]int64{"SELECT id, note FROM orders WHERE cart = $1": 400, joined: 5}, 1, 0},
		"the old one is still there": {map[string]int64{old: 40, "SELECT note FROM orders WHERE id = $1": 40, joined: 5}, 0, 1},
		"another table":              {map[string]int64{"SELECT id FROM users WHERE cart = $1": 40, joined: 5}, 0, 1},
		"something else is done":     {map[string]int64{"UPDATE orders SET note = $1": 40, joined: 5}, 0, 1},
		"a new one beside it":        {map[string]int64{old + " AND deleted_at IS NULL": 40, "SELECT note FROM orders": 90, joined: 5}, 0, 1},
	} {
		d := asked(c.now).MoreThan(base, 1.5)
		require.Len(t, d.Busier, c.busier, name)
		require.Len(t, d.NewQueries, c.added, name)
	}
}

func TestMoreThan(t *testing.T) {
	for name, c := range map[string]struct {
		now, base Work
		busier    int
		added     int
	}{
		"the same":                             {work(60, 400), work(60, 400), 0, 0},
		"a loop":                               {work(60, 400), work(60, 4), 1, 0},
		"a few more":                           {work(60, 9), work(60, 2), 0, 0},
		"many, and not by the factor":          {work(60, 140), work(60, 100), 0, 0},
		"new, and asked once":                  {work(60, 1), work(60, 0), 0, 0},
		"new, and asked in a loop":             {work(60, 50), work(60, 0), 0, 1},
		"a loop in a slower run":               {work(150, 100), work(60, 40), 1, 0},
		"a worker in a copy up for longer":     {byItself(work(180, 180), 10), work(60, 60), 0, 0},
		"a worker that now has a loop":         {byItself(work(60, 600), 100), work(60, 60), 1, 0},
		"a timer that went off once more":      {byItself(work(60, 80), 40), work(60, 40), 0, 0},
		"the same calls, and not by itself":    {work(60, 80), work(60, 40), 1, 0},
		"a timer that goes off far more often": {byItself(work(60, 120), 40), work(60, 40), 1, 0},
		"a worker only the change has":         {byItself(work(60, 60), 10), work(60, 0), 0, 1},
		"no longer asked":                      {work(60, 0), work(60, 60), 0, 0},
	} {
		d := c.now.MoreThan(c.base, 1.5)
		require.Len(t, d.Busier, c.busier, name)
		require.Len(t, d.NewQueries, c.added, name)
		require.Empty(t, d.Slower, name)
	}
	many := Work{Took: time.Minute, Statements: map[string]Query{}}
	for i := range 50 {
		many.Statements[string(rune('A'+i))] = Query{Text: string(rune('A' + i)), Calls: int64(100 + i)}
	}
	d := many.MoreThan(work(60, 0), 1.5)
	require.Len(t, d.NewQueries, besideShown)
	require.Equal(t, int64(149), d.NewQueries[0].Calls, "the most calls first")
}

// reading is a statement that ran in a copy whose tables are in this state.
func reading(text string, calls, blocks int64, tables map[string]table) Work {
	return Work{Took: time.Minute, tables: tables, Statements: map[string]Query{
		shapeOf(text): {Text: text, Calls: calls, Blocks: blocks}}}
}

func TestMoreThan_AQueryThatReadsMuchMore(t *testing.T) {
	orders := func(pages, served int64) map[string]table {
		return map[string]table{"orders": {pages, served}, "items": {5000, 1}}
	}
	const find, lower = "SELECT id FROM orders WHERE mail = $1", "SELECT id FROM orders WHERE lower(mail) = $1"
	const list = "SELECT id FROM orders, items WHERE mail = $1"
	base := reading(find, 5, 20, orders(1000, 1))
	for name, c := range map[string]struct {
		now, base Work
		found     int
	}{
		"the same text without its index":         {reading(find, 5, 5000, orders(1000, 1)), base, 1},
		"another condition":                       {reading(lower, 5, 5000, orders(1000, 1)), base, 1},
		"another condition with an index":         {reading(lower, 5, 25, orders(1000, 1)), base, 0},
		"many times a little":                     {reading(find, 5, 400, orders(1000, 1)), base, 0},
		"much, and a few times as much":           {reading(find, 5, 9000, orders(1000, 1)), reading(find, 5, 1500, orders(1000, 1)), 0},
		"more often, and twice as much each time": {reading(find, 50, 20000, orders(1000, 1)), reading(find, 5, 1000, orders(1000, 1)), 0},
		"one query in the place of a loop":        {reading(find, 1, 400, orders(1000, 1)), reading(find, 100, 400, orders(1000, 1)), 0},
		"analyzed on one side only":               {reading(find, 5, 5000, orders(1000, 1)), reading(find, 5, 20, orders(1000, 2)), 0},
		"a larger table":                          {reading(find, 5, 5000, orders(1000, 1)), reading(find, 5, 20, orders(700, 1)), 0},
		"a few rows more":                         {reading(find, 5, 5000, orders(1000, 1)), reading(find, 5, 20, orders(990, 1)), 1},
		"a table that nobody can size":            {reading(find, 5, 5000, orders(-1, 1)), reading(find, 5, 20, orders(-1, 1)), 0},
		"a table only the change has":             {reading(find, 5, 5000, orders(1000, 1)), reading(find, 5, 20, map[string]table{}), 0},
		"no table that anybody knows":             {reading(find, 5, 5000, nil), reading(find, 5, 20, nil), 0},
		"the second table of a list was changed":  {reading(list, 5, 5000, orders(1000, 1)), reading(list, 5, 20, map[string]table{"orders": {1000, 1}, "items": {1, 1}}), 0},
		"new, with nothing before it":             {reading(find, 5, 5000, orders(1000, 1)), reading("SELECT id FROM items", 5, 20, orders(1000, 1)), 0},
	} {
		require.Len(t, c.now.MoreThan(c.base, 1.5).Heavier, c.found, name)
	}
	d := reading(lower, 5, 5000, orders(1000, 1)).MoreThan(base, 1.5)
	require.Equal(t, []Change{{Text: lower, Before: 4, After: 1000, Factor: 250}}, d.Heavier)
	require.False(t, d.Empty())

	// Two statements could be the old one, or two the new one, and nobody guesses.
	two := reading(find, 5, 20, orders(1000, 1))
	two.Statements["SELECT mail FROM orders"] = Query{Text: "SELECT mail FROM orders", Calls: 5, Blocks: 20}
	require.Empty(t, reading(lower, 5, 5000, orders(1000, 1)).MoreThan(two, 1.5).Heavier)
	two = reading(lower, 5, 5000, orders(1000, 1))
	two.Statements["SELECT mail FROM orders"] = Query{Text: "SELECT mail FROM orders", Calls: 5, Blocks: 20}
	require.Empty(t, two.MoreThan(base, 1.5).Heavier)
}

// A table that was analyzed or that grew while the workflows ran is in no one state.
func TestCounts_ATableThatChangedMeanwhile(t *testing.T) {
	read := func(second int, blocks int64, now table) Counts {
		c := counts(t, second, Query{Text: "SELECT * FROM a", Calls: blocks, Blocks: blocks})
		c.tables = map[string]table{"a": now}
		return c
	}
	for name, c := range map[string]struct {
		after table
		pages int64
	}{
		"nothing":  {table{1000, 1}, 1000},
		"analyzed": {table{1000, 2}, -1},
		"grown":    {table{2000, 1}, -1},
	} {
		w, err := read(60, 50, c.after).Since(read(0, 20, table{1000, 1}))
		require.NoError(t, err)
		require.Equal(t, c.pages, w.tables["a"].pages, name)
		require.Equal(t, int64(30), w.Statements["SELECT * FROM a"].Blocks)
	}
}

func TestDiff_Clear(t *testing.T) {
	more := func(before, after float64) Change { return Change{Text: "q", Before: before, After: after} }
	d := Diff{Busier: []Change{more(4, 104), more(4, 103)}, NewQueries: []Query{{Calls: 100}, {Calls: 99}}}
	clear, rest := d.Clear()
	require.Equal(t, Diff{Busier: []Change{more(4, 104)}, NewQueries: []Query{{Calls: 100}}}, clear)
	require.Equal(t, Diff{Busier: []Change{more(4, 103)}, NewQueries: []Query{{Calls: 99}}}, rest)
	d.Heavier = []Change{more(4, 400), more(3, 300), more(2, 200), more(1, 150)}
	clear, rest = d.Clear()
	require.Equal(t, Diff{Heavier: d.Heavier[:3]}, clear, "a long list is no question")
	require.Equal(t, Diff{Heavier: d.Heavier[3:], Busier: d.Busier, NewQueries: d.NewQueries}, rest)
}

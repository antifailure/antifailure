package insights

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// held is a database with one table of orders, whose column note is filled so often.
func held(rows, notes int64) *Records {
	return &Records{snap: &recordSnapshot{tables: []*recordTable{{
		oid: 7, schema: "public", name: "orders", label: "public.orders", count: rows,
		columns: []*recordColumn{{number: 1, name: "id", filled: rows}, {number: 2, name: "note", filled: notes}},
	}}}}
}

func dropping(r *Records, rows int64) *Records {
	r.drops = map[recordPlace]int64{{"public.orders", 0}: rows}
	return r
}

func changed(r *Records, by func(*recordTable)) *Records { by(r.snap.tables[0]); return r }

func withUsers(r *Records) *Records {
	r.snap.tables = append(r.snap.tables, &recordTable{oid: 70, schema: "public", name: "users", label: "public.users", count: 5})
	return r
}

func TestRemovalLineInSQLRehearsal(t *testing.T) {
	var r Rehearsal
	r.compareRecords(held(9, 9).snap, held(6, 6).snap)
	require.Contains(t, r.Explain(), "If this is intended, add this line to the migration.\n-- antifailure: removes records from public.orders because <reason>\n")
}

func TestCompareStarts(t *testing.T) {
	steady := []*Records{held(9, 9), held(9, 9), held(9, 9)}
	const line = "antifailure: removes records from orders because they are old"
	for name, c := range map[string]struct {
		base  []*Records
		after *Records
		added []string
		kind  string
		says  string
	}{
		"nothing changed":                   {steady, held(9, 9), nil, "", ""},
		"more records":                      {steady, held(12, 9), nil, "", "Not checked: lost records in public.orders, because new records could hide a lost one."},
		"fewer records":                     {steady, held(6, 6), nil, RecordLoss, "lost 3 records (9 before, 6 after)"},
		"an emptied column":                 {steady, held(9, 4), nil, RecordLoss, "column note"},
		"intended in SQL":                   {steady, held(6, 6), []string{"-- " + line}, RecordRemoval, "says this is intended"},
		"intended in Python":                {steady, held(6, 6), []string{"    # -- " + line}, RecordRemoval, "says this is intended"},
		"intended for another table":        {steady, held(6, 6), []string{"-- antifailure: removes records from users because old"}, RecordLoss, "lost 3"},
		"only quoted in a line":             {steady, held(6, 6), []string{`print("-- ` + line + `")`}, RecordLoss, "lost 3"},
		"both versions lose at every start": {[]*Records{held(15, 15), held(12, 12), held(9, 9)}, held(6, 6), nil, "", "loses as many there by itself"},
		"the old one lost only once":        {[]*Records{held(12, 12), held(9, 9), held(9, 9)}, held(6, 6), nil, RecordLoss, "lost 3"},
		"more than the old one loses":       {[]*Records{held(15, 15), held(12, 12), held(9, 9)}, held(5, 5), nil, RecordMoving, "loses records there at every start too"},
		"the old one empties a column too":  {[]*Records{held(9, 9), held(9, 7), held(9, 5)}, held(9, 3), nil, "", "loses as many there by itself"},
		"a queue that both work off":        {[]*Records{held(9, 9), dropping(held(9, 9), 4), dropping(held(9, 9), 3)}, held(5, 9), nil, "", "loses as many there by itself"},
		"a queue seen moving once":          {[]*Records{held(9, 9), held(9, 9), dropping(held(9, 9), 4)}, held(5, 5), nil, RecordLoss, "lost 4"},
		"a column is gone": {steady, changed(held(9, 9), func(t *recordTable) { t.columns = t.columns[:1] }), nil,
			RecordLoss, "column note of public.orders is gone, and it had 9 filled values."},
		"meant to be gone": {steady, changed(held(9, 9), func(t *recordTable) { t.columns = t.columns[:1] }), []string{"-- " + line},
			RecordRemoval, "says this is intended"},
		"an empty column is gone": {[]*Records{held(9, 0), held(9, 0), held(9, 0)},
			changed(held(9, 0), func(t *recordTable) { t.columns = t.columns[:1] }), nil, "", ""},
		"more records and an emptied column": {steady, held(12, 4), nil, RecordLoss, "column note"},
		"more records with every value":      {steady, held(12, 12), nil, "", "new records could hide a lost one"},
		"built again and emptied":            {steady, changed(held(9, 4), func(t *recordTable) { t.oid = 8; t.columns[1].number = 5 }), nil, RecordLoss, "column note"},
		"built again, a column less": {steady, changed(held(9, 9), func(t *recordTable) { t.oid = 8; t.columns = t.columns[:1] }), nil,
			"", "Not checked: column note of public.orders, because the table was built again"},
		"a type changed the safe way": {steady, changed(held(9, 9), func(t *recordTable) { t.columns[1].number = 5 }), nil, "", ""},
		"taken out and added again empty": {steady, changed(held(9, 0), func(t *recordTable) { t.columns[1].number = 5 }), nil,
			RecordLoss, "column note of public.orders has 9 fewer filled values"},
		"built again, without a column that was empty": {[]*Records{held(9, 0), held(9, 0), held(9, 0)},
			changed(held(9, 0), func(t *recordTable) { t.oid = 8; t.columns = t.columns[:1] }), nil, "", ""},
		"a column that empties faster": {[]*Records{held(9, 9), held(9, 7), held(9, 5)}, held(9, 1), nil, RecordMoving, "loses records there at every start too"},
		"still moving": {steady, func() *Records { r := held(6, 6); r.moving = map[string]bool{"public.orders": true}; return r }(), nil,
			RecordMoving, "still changing when it was counted"},
		"moving before the change": {[]*Records{held(9, 9), held(9, 9), func() *Records { r := held(9, 9); r.moving = map[string]bool{"public.orders": true}; return r }()},
			held(6, 6), nil, RecordMoving, "still changing when it was counted"},
		"one table excused, one compared": {[]*Records{withUsers(held(15, 15)), withUsers(held(12, 12)), withUsers(held(9, 9))}, withUsers(held(6, 6)), nil,
			"", "loses as many there by itself"},
		"nothing in the old database": {[]*Records{held(0, 0), held(0, 0), held(0, 0)}, held(0, 0), nil, "", "left none in its database"},
	} {
		t.Run(name, func(t *testing.T) {
			r := CompareStarts(c.base, c.after, nil, c.added)
			if c.kind == "" {
				require.Empty(t, r.Records)
				require.Contains(t, r.RecordSummary(), c.says)
			} else {
				require.Len(t, r.Records, 1)
				require.Equal(t, c.kind, r.Records[0].Kind)
				require.Contains(t, r.Records[0].Detail, c.says)
			}
			compared := 0
			if grew := c.after.snap.tables[0].count > c.base[len(c.base)-1].snap.tables[0].count; !grew && (c.kind != "" || c.says == "") {
				compared = 1
			}
			require.Equal(t, compared, r.RecordsCompared)
		})
	}
	require.Contains(t, CompareStarts(steady, held(6, 6), nil, nil).RecordSummary(), "behind its comment sign")
	more := withUsers(held(12, 12))
	more.snap.tables[1].count = 6
	r := CompareStarts([]*Records{withUsers(held(9, 9)), withUsers(held(9, 9)), withUsers(held(9, 9))}, more, nil, nil)
	require.Equal(t, []string{"Not checked: lost records in public.orders, public.users, because new records could hide a lost one."}, r.RecordNotes)
	require.Zero(t, r.RecordsCompared)
}

func TestRecordsSame(t *testing.T) {
	require.True(t, held(9, 4).Same(held(9, 4)))
	require.False(t, held(9, 4).Same(held(8, 4)))
	require.False(t, held(9, 4).Same(held(9, 3)))
	extra := held(9, 4)
	extra.snap.tables[0].columns = append(extra.snap.tables[0].columns, &recordColumn{number: 3, name: "paid"})
	require.False(t, held(9, 4).Same(extra), "a new empty column")
	beats := func(n int64, moves bool) *Records {
		r := withUsers(held(9, 4))
		r.snap.tables[1].count, r.moving = n, map[string]bool{"public.users": moves}
		return r
	}
	require.True(t, beats(5, false).Same(beats(8, true)), "an app that writes by itself")
	require.True(t, beats(5, true).Same(beats(8, true)))
	require.False(t, beats(5, true).Same(beats(8, false)), "only the new version writes")
	more := beats(8, true)
	more.snap.tables[1].columns = append(more.snap.tables[1].columns, &recordColumn{number: 9, name: "paid"})
	require.False(t, beats(5, true).Same(more), "a column of a table that moves")
	more.snap.tables = more.snap.tables[:1]
	require.False(t, more.Same(beats(8, true)), "a table that moves is gone")
	require.Equal(t, []string{"public.users"}, beats(8, true).Moving())
	require.Empty(t, beats(8, false).Moving())
	require.False(t, beats(5, false).Same(beats(8, false)))
	var none *Records
	require.False(t, none.Same(none), "nobody counted")
}

// Each loss stands for itself: what the old version does to one column says nothing
// about the next.
func TestCompareStarts_AColumnThatDriftsDoesNotExcuseTheNext(t *testing.T) {
	with := func(note int64, paid bool) *Records {
		r := held(9, note)
		if paid {
			r.snap.tables[0].columns = append(r.snap.tables[0].columns, &recordColumn{number: 3, name: "paid", filled: 9})
		}
		return r
	}
	r := CompareStarts([]*Records{with(9, true), with(7, true), with(5, true)}, with(1, false), nil, nil)
	require.Len(t, r.Records, 2)
	require.Equal(t, RecordMoving, r.Records[0].Kind)
	require.Equal(t, RecordLoss, r.Records[1].Kind)
	require.Contains(t, r.Records[1].Detail, "column paid of public.orders is gone")
}

// An app that is busy after a start was not compared, and says so where the report looks
// for open questions.
func TestCompareStarts_ABusyDatabaseIsAnOpenQuestion(t *testing.T) {
	busy := held(5, 5)
	busy.snap.busy = true
	was := []*Records{held(5, 5), held(5, 5), held(5, 5)}
	r := CompareStarts(was, busy, nil, nil)
	require.Equal(t, []string{"Not checked: lost records, because another session had an open transaction on this copy."}, r.RecordsUnread)
	require.Zero(t, r.RecordsCompared)
	require.Equal(t, 1, CompareStarts(was, held(5, 5), nil, nil).RecordsCompared)
}

// Each start removes real people's sessions. What Antifailure took away itself is no loss
// of the change, and one row more than that is.
func TestCompareStarts_WhatAntifailureRemovedItselfIsNoLossOfTheChange(t *testing.T) {
	was := []*Records{withUsers(held(9, 9)), withUsers(held(9, 9)), withUsers(held(9, 9))}
	const rows, column = "Not checked: lost records in public.orders, because it is ours.", "Not checked: column note of public.orders, because it is ours."
	orders, note, logins := TakenFrom{Table: "public.orders"}, TakenFrom{"public.orders", "note"}, TakenFrom{Table: "public.logins"}
	id := TakenFrom{"public.orders", "id"}
	type ours map[TakenFrom]int64
	renamed := func(r *Records) *Records {
		return changed(r, func(t *recordTable) { t.name, t.label = "logins", "public.logins" })
	}
	column2 := func(r *Records) *Records { return changed(r, func(t *recordTable) { t.columns[1].name = "remark" }) }
	dropped := changed(held(6, 6), func(t *recordTable) { t.columns = t.columns[:1] })
	for name, c := range map[string]struct {
		after    *Records
		old, new ours
		notes    []string
		loss     string
	}{
		"the rows it removed":                {held(6, 6), ours{orders: 3, id: 3, note: 3}, nil, []string{rows}, ""},
		"some before and some after":         {held(6, 6), ours{orders: 1, id: 1, note: 1}, ours{orders: 2, id: 2, note: 2}, []string{rows}, ""},
		"more than it removed":               {held(6, 6), ours{orders: 2, id: 3, note: 3}, nil, nil, "lost 3 records"},
		"it removed only values":             {held(6, 6), ours{note: 9}, nil, nil, "lost 3 records"},
		"in another table":                   {held(6, 6), ours{{Table: "public.users"}: 9}, nil, nil, "lost 3 records"},
		"and the rest lost values":           {held(6, 5), ours{orders: 3, id: 3, note: 3}, nil, []string{rows}, "column note of public.orders has 4 fewer filled values"},
		"and the rest lost a column":         {dropped, ours{orders: 3, id: 3, note: 3}, nil, []string{rows}, "column note of public.orders is gone"},
		"before, under the old name":         {renamed(held(6, 6)), ours{orders: 3, id: 3, note: 3}, nil, []string{rows}, ""},
		"after, under the new name":          {renamed(held(6, 6)), nil, ours{logins: 3, {"public.logins", "id"}: 3, {"public.logins", "note"}: 3}, []string{rows}, ""},
		"before, from another of that name":  {renamed(held(6, 6)), ours{logins: 3}, nil, nil, "lost 3 records"},
		"after, from another of that name":   {renamed(held(6, 6)), nil, ours{orders: 3}, nil, "lost 3 records"},
		"the values it removed":              {held(9, 5), ours{note: 4}, nil, []string{column}, ""},
		"more values than it removed":        {held(9, 4), ours{note: 4}, nil, nil, "column note of public.orders has 5 fewer filled values"},
		"values of another column":           {held(9, 5), ours{id: 4}, nil, nil, "column note of public.orders has 4 fewer filled values"},
		"rows, but no value of that column":  {held(9, 5), ours{orders: 4}, nil, nil, "column note of public.orders has 4 fewer filled values"},
		"after, from a column with new name": {column2(held(9, 5)), nil, ours{{"public.orders", "remark"}: 4}, []string{column}, ""},
		"before, from one with its new name": {column2(held(9, 5)), ours{{"public.orders", "remark"}: 4}, nil, nil, "column note (now renamed) of public.orders has 4 fewer"},
		"a column that is gone is lost":      {changed(held(9, 9), func(t *recordTable) { t.columns = t.columns[:1] }), ours{note: 9}, nil, nil, "column note of public.orders is gone"},
	} {
		t.Run(name, func(t *testing.T) {
			of := func(all ours) map[TakenFrom]Taken {
				out := map[TakenFrom]Taken{}
				for at, n := range all {
					out[at] = Taken{n, "it is ours"}
				}
				return out
			}
			c.after.Emptied = Emptied{Old: of(c.old), New: of(c.new)}
			r := CompareStarts(was, withUsers(c.after), nil, nil)
			if c.loss == "" {
				require.Empty(t, r.Records)
			} else {
				require.Len(t, r.Records, 1)
				require.Equal(t, RecordLoss, r.Records[0].Kind)
				require.Contains(t, r.Records[0].Detail, c.loss)
			}
			require.Equal(t, c.notes, r.RecordNotes)
			if c.notes != nil {
				require.Zero(t, r.RecordsCompared, "it was not compared as a whole")
			}
		})
	}
}

// The values are compared by key as well. A token that Antifailure cleared, or the row of a
// removed session that the app wrote again under its old key, is no change of the values.
func TestCompareStarts_ValuesThatAntifailureRemovedItself(t *testing.T) {
	was := []*Records{held(9, 9), held(9, 9), held(9, 9)}
	note := TakenFrom{"public.orders", "note"}
	for name, c := range map[string]struct {
		filled int64
		found  valueChange
		at     TakenFrom
		ours   int64
		kind   string
	}{
		"cleared, and as many filled elsewhere": {9, valueChange{nulled: 4}, note, 4, ""},
		"one more than was cleared":             {9, valueChange{nulled: 5}, note, 4, RecordLoss},
		"written again after it was removed":    {9, valueChange{other: 4}, note, 4, ""},
		"one more than was removed":             {9, valueChange{other: 5}, note, 4, RecordRewrite},
		"another column was cleared":            {9, valueChange{other: 1}, TakenFrom{"public.orders", "id"}, 4, RecordRewrite},
		"only its rows were removed":            {9, valueChange{other: 1}, TakenFrom{Table: "public.orders"}, 4, RecordRewrite},
		"cleared, and others changed":           {5, valueChange{nulled: 4, other: 1}, note, 4, RecordRewrite},
		"nothing was removed":                   {9, valueChange{other: 1}, note, 0, RecordRewrite},
	} {
		t.Run(name, func(t *testing.T) {
			after := held(9, c.filled)
			after.Emptied = Emptied{Old: map[TakenFrom]Taken{c.at: {c.ours, "it is ours"}}}
			values := NewValues(nil)
			values.was, values.gaps = was[2].snap, map[string]string{}
			values.found = valueChanges{{"public.orders", 2}: c.found}
			r := CompareStarts(was, after, values, nil)
			const says = "Not checked: column note of public.orders, because it is ours."
			if c.kind != "" {
				require.Len(t, r.Records, 1)
				require.Equal(t, c.kind, r.Records[0].Kind)
			} else {
				require.Empty(t, r.Records)
			}
			if c.kind == "" || c.filled < 9 {
				require.Contains(t, r.RecordNotes, says)
			} else {
				require.NotContains(t, r.RecordNotes, says)
			}
		})
	}
}

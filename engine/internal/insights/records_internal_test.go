package insights

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A limit that every run of a project has stays a note, or a project with one large or
// partitioned table could never merge. A count that failed this time does not.
func TestRecordGap_OnlyOneThatIsNotAlwaysThereHoldsBack(t *testing.T) {
	const why = "it was not counted"
	counted := recordTable{counted: true, count: 3}
	slow := recordTable{gap: why, slow: true}
	refused := recordTable{gap: why}
	always := recordTable{gap: why, always: true}
	partition := recordTable{partition: true}
	for name, c := range map[string]struct {
		before       recordTable
		after        *recordTable
		failed, says bool
		unread       bool
	}{
		"counted twice":                     {before: counted, after: &counted},
		"too large both times":              {before: slow, after: &slow, says: true},
		"too slow only before":              {before: slow, after: &counted, says: true, unread: true},
		"too slow only after":               {before: counted, after: &slow, says: true, unread: true},
		"refused before":                    {before: refused, after: &counted, says: true, unread: true},
		"refused after":                     {before: counted, after: &refused, says: true, unread: true},
		"no right to read it":               {before: always, after: &always, says: true},
		"no right to read it any more":      {before: counted, after: &always, says: true, unread: true},
		"a partition":                       {before: partition, after: &partition, says: true},
		"a partition that is gone":          {before: partition, says: true, unread: true},
		"a large table that is gone":        {before: slow, says: true, unread: true},
		"a partition in a run that stopped": {before: partition, failed: true, says: true},
	} {
		t.Run(name, func(t *testing.T) {
			place := func(t recordTable) *recordTable {
				t.oid, t.schema, t.name, t.label = 7, "public", "orders", "public.orders"
				return &t
			}
			old, now := &recordSnapshot{tables: []*recordTable{place(c.before)}}, &recordSnapshot{}
			if c.after != nil {
				now.tables = []*recordTable{place(*c.after)}
			}
			r := Rehearsal{Failed: c.failed}
			r.compareRecords(old, now)
			require.Empty(t, r.Records)
			require.Equal(t, c.says, len(r.RecordNotes) == 1, "%q", r.RecordNotes)
			require.Equal(t, c.unread, len(r.RecordsUnread) == 1, "%q", r.RecordsUnread)
		})
	}

	// Written down in the migration, the removal is meant.
	r := Rehearsal{Pending: []Migration{{Name: "001.sql"}}, completed: 1, Statements: []StatementTiming{
		{Migration: "001.sql", removals: []removal{{schema: "public", table: "orders"}}}}}
	r.compareRecords(&recordSnapshot{tables: []*recordTable{{oid: 7, schema: "public", name: "orders", label: "public.orders", partition: true}}}, &recordSnapshot{})
	require.Len(t, r.RecordNotes, 1)
	require.Empty(t, r.RecordsUnread)
}

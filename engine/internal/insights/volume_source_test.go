package insights

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/volume"
)

func TestSourceRows(t *testing.T) {
	table := recordTable{schema: "public", name: "customers", counted: true, count: 5000}
	other := recordTable{schema: "audit", name: "customers", counted: true, count: 1}
	profile := func(rows int64) *volume.Profile {
		return &volume.Profile{Tables: []volume.Table{{Name: "public.customers", Rows: rows, Analyzed: true}}}
	}
	for _, tc := range []struct {
		name    string
		change  func(*recordSnapshot)
		profile *volume.Profile
		want    int64
	}{
		{"full", nil, nil, 5000},
		{"matches", nil, profile(5000), 5000},
		{"smaller profile", nil, profile(4999), 5000},
		{"larger profile", nil, profile(5001), 0},
		{"profile empty", nil, profile(0), 0},
		{"unknown table", nil, &volume.Profile{}, 0},
		{"truncated", func(s *recordSnapshot) { s.tables[0].count = 0 }, nil, 0},
		{"partial", func(s *recordSnapshot) { s.tables[0].counted = false }, nil, 0},
		{"busy", func(s *recordSnapshot) { s.busy = true }, nil, 0},
		{"ambiguous", func(s *recordSnapshot) { s.tables = append(s.tables, &other) }, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			one := table
			s := &recordSnapshot{tables: []*recordTable{&one}}
			if tc.change != nil {
				tc.change(s)
			}
			target := Target{FullSource: true}
			r := &Rehearsal{Locks: []LockHold{{Table: "customers"}}, values: &Values{was: s}}
			count, ok := target.sourceRows(r, tc.profile)["customers"]
			require.Equal(t, tc.want > 0, ok)
			require.Equal(t, tc.want, count)
		})
	}
}

func TestSourceProof(t *testing.T) {
	snapshot := &recordSnapshot{tables: []*recordTable{{schema: "public", name: "customers", count: 5000, counted: true}}}
	r := &Rehearsal{Locks: []LockHold{{Table: "customers"}}, values: &Values{was: snapshot}}
	target := Target{}
	require.Empty(t, target.sourceRows(r, nil))
	target.FullSource = true
	target.Set.shipped = map[string]bool{"base.sql": true}
	require.Empty(t, target.sourceRows(r, nil))
	target.Set.shipped = nil
	require.EqualValues(t, 5000, target.sourceRows(r, nil)["customers"])
	r.Locks = nil
	require.Empty(t, target.sourceRows(r, nil))
	r.Locks = []LockHold{{Table: "customers"}}
	r.Statements = []StatementTiming{{raw: "TRUNCATE customers", FileTables: []string{"customers"}}}
	require.Empty(t, target.sourceRows(r, nil))
}

func TestLocksByFile(t *testing.T) {
	s := sampler{waits: &waitLog{before: map[string]tableBefore{"customers": {}, "invoices": {}}}}
	s.nextFile()
	s.noteTable("customers")
	s.noteTable("customers_pkey")
	one := s.tablesInFile()
	s.nextFile()
	s.noteTable("invoices")
	require.Equal(t, []string{"customers"}, one)
	require.Equal(t, []string{"invoices"}, s.tablesInFile())
}

func TestRewriteAttribution(t *testing.T) {
	const sql = "ALTER TABLE customers ALTER COLUMN phone TYPE varchar(20)"
	for _, tc := range []struct {
		name, statement           string
		twice, uncertain, guessed bool
	}{
		{"exact", sql, false, false, false},
		{"fallback", "ALTER TABLE customers ALTER COLUMN phone TYPE varchar(30)", false, true, true},
		{"duplicate", sql, true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := StatementTiming{SQL: sql, raw: sql}
			r := Rehearsal{Statements: []StatementTiming{st}}
			if tc.twice {
				r.Statements = append(r.Statements, st)
			}
			attachRewrites(&r, []recordedRewrite{{Table: "customers", Statement: tc.statement}})
			require.Equal(t, []string{"customers"}, r.Rewrote())
			require.Equal(t, tc.uncertain, r.Statements[0].RewriteUncertain)
			require.Equal(t, tc.guessed, r.Statements[0].RewriteGuessed)
		})
	}
}

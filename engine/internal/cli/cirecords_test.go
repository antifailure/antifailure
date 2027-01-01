package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/lastrun"
	"github.com/antifailure/antifailure/engine/internal/report"
)

const migrationPath = "app/migrations/0002_tidy.sql"

func losing(path string) *fakeCopy {
	f := newFakeCopy(path)
	f.records = true
	f.lost.Rehearsal = insights.Rehearsal{RecordsCompared: 1, Records: []insights.RecordChange{
		{Table: "public.orders", Kind: insights.RecordLoss, Detail: "public.orders lost 2 records."}}}
	return f
}

func TestAfCI_ALostRecordIsFoundOnce(t *testing.T) {
	eachMachine(t, func(t *testing.T, beside bool) {
		f := losing(migrationPath)
		f.lost.Leftover = []env.Leftover{{Line: "af-records-db"}}
		out := onMachine(t, f, beside, nil)
		require.Equal(t, []string{"base gv_newest"}, f.recordsAskFor)
		require.Contains(t, []string{"records after up", "records after masking"}, f.reads[indexOf(f.reads, "records after")], "counted before anything used the app")
		if at := indexOf(f.reads, "pages"); at >= 0 {
			require.Less(t, indexOf(f.reads, "records after"), at, "signing in to read the pages uses the app")
		}
		var found []report.Finding
		for _, one := range out.Run.Findings {
			if one.Rule == gate.RuleRecordLoss {
				found = append(found, one)
			}
		}
		require.Len(t, found, 1)
		require.Equal(t, report.LevelFail, found[0].Level)
		require.NotNil(t, out.Run.Cleanup)
		require.Contains(t, out.Run.Cleanup.Pending, "af-records-db")
		require.Contains(t, out.Run.Cleanup.Kinds, "records environment")
	})
}

func TestAfCI_RecordsAreNotCompared(t *testing.T) {
	const check = "The records before and after this change were not compared"
	for name, c := range map[string]struct {
		path       string
		set        func(*fakeCopy)
		asked      int
		unfinished string
		note       string
	}{
		"both copies run the same build":  {migrationPath, func(f *fakeCopy) { f.baseSameCode = "both versions ran the same code" }, 0, "both versions ran the same code", ""},
		"the base did not start":          {migrationPath, func(f *fakeCopy) { f.baseErr = errors.New("zed is taken") }, 0, "the version before this change could not be measured", ""},
		"the change did not start there":  {migrationPath, func(f *fakeCopy) { f.lostErr = errors.New("zed is taken") }, 1, "the log of this run has the details", ""},
		"other settings, nothing to move": {"app/main.go", func(f *fakeCopy) { f.baseSettings = "web runs an image that was built elsewhere" }, 0, "", "web runs an image"},
		"nobody could count":              {"app/main.go", func(*fakeCopy) {}, 0, "", "could not be counted"},
		"the databases differ": {"app/main.go", func(f *fakeCopy) {
			f.counted, f.baseCounted = &insights.Records{}, &insights.Records{}
		}, 1, "", ""},
		"the rehearsal compared them, and a start fails": {migrationPath, func(f *fakeCopy) {
			f.rehearsedRecords, f.lostErr = true, errors.New("zed is taken")
		}, 1, "", "the log of this run has the details"},
		"the rehearsal found something else": {migrationPath, func(f *fakeCopy) {
			f.migration = []report.Finding{{Rule: gate.RuleMigrationLint, Level: report.LevelWarn, Title: "lint"}}
		}, 1, "", ""},
		"there is no change":              {migrationPath, func(f *fakeCopy) { f.baseErr = env.ErrBaselineSameCommit }, 0, "", ""},
		"nobody wants to know":            {migrationPath, func(f *fakeCopy) { f.records = false }, 0, "", ""},
		"one of them runs the same build": {migrationPath, func(f *fakeCopy) { f.basePublished = []string{"shop"} }, 1, "", "what shop does to the records"},
		"nothing the app reads":           {"docs/guide.md", func(*fakeCopy) {}, 0, "", ""},
	} {
		t.Run(name, func(t *testing.T) {
			eachMachine(t, func(t *testing.T, beside bool) {
				f := losing(c.path)
				c.set(f)
				out := onMachine(t, f, beside, nil)
				require.Len(t, f.recordsAskFor, c.asked)
				why := ""
				for _, u := range out.Run.Unfinished {
					if u.Check == check {
						why = u.Reason
					}
				}
				if c.unfinished == "" {
					require.Empty(t, why)
				}
				require.Contains(t, why, c.unfinished)
				var notes []string
				if out.Run.Migration != nil {
					notes = out.Run.Migration.RecordNotes
				}
				require.NotContains(t, why+strings.Join(notes, " "), "zed is taken", "the log has it, the report does not")
				if c.note == "" {
					require.Empty(t, notes)
				} else {
					require.Len(t, notes, 1)
					require.Contains(t, notes[0], "Not c")
					require.Contains(t, notes[0], c.note)
				}
			})
		})
	}
}

// An app that is busy right after its start is no fault of the change, and the report may
// not read as if somebody had looked.
func TestAfCI_RecordsNobodyCouldCountAfterAStartStayOpen(t *testing.T) {
	const line = "Not checked: lost records, because another session had an open transaction on this copy."
	for _, busy := range []bool{false, true} {
		eachMachine(t, func(t *testing.T, beside bool) {
			f := losing(migrationPath)
			f.lost.Rehearsal = insights.Rehearsal{RecordsCompared: 1, RecordNotes: []string{"Not checked: public.old, because it was too large."}}
			if busy {
				f.lost.Rehearsal.RecordsCompared = 0
				f.lost.Rehearsal.RecordNotes = append(f.lost.Rehearsal.RecordNotes, line)
				f.lost.Rehearsal.RecordsUnread = []string{line}
			}
			run := onMachine(t, f, beside, nil).Run
			for _, one := range run.Findings {
				require.NotContains(t, one.Rule, "migration_record", "the change is not to blame")
			}
			notes := strings.Join(run.Migration.RecordNotes, " ")
			require.Contains(t, notes, "public.old")
			require.NotContains(t, notes, "open transaction", "it is no normal limit")
			first, _, _ := strings.Cut(run.Markdown(), "<details>")
			_, open, _ := strings.Cut(first, "**Could not be checked")
			require.Equal(t, busy, strings.Contains(open, "another session had an open transaction"), first)
			require.Equal(t, !busy, strings.Contains(notes, "No lost record was found in"))
			if busy {
				require.Contains(t, first, "Could not tell if this is ready to merge")
			}
		})
	}
}

func lostTables(run report.Run) map[string]int {
	out := map[string]int{}
	for _, f := range run.Findings {
		if f.Rule == gate.RuleRecordLoss {
			out[f.Where]++
		}
	}
	return out
}

func TestAfCI_ATableTheRehearsalReportedIsNotReportedTwice(t *testing.T) {
	f := losing(migrationPath)
	f.lost.Rehearsal.Records = append(f.lost.Rehearsal.Records,
		insights.RecordChange{Table: "public.users", Kind: insights.RecordLoss, Detail: "public.users lost 1 record."})
	f.migration = []report.Finding{
		{Rule: gate.RuleRecordLoss, Level: report.LevelFail, Where: "public.orders", Title: "lost"},
		{Rule: gate.RuleMigrationLint, Level: report.LevelWarn, Where: "public.users", Title: "lint"}}
	out := onMachine(t, f, true, nil)
	require.Equal(t, map[string]int{"public.orders": 1, "public.users": 1}, lostTables(out.Run))
}

func TestAfCI_AVersionBeforeThatCannotRunOnTheMigratedDatabase(t *testing.T) {
	for path, asked := range map[string]int{migrationPath: 1, "app/main.go": 0} {
		f := losing(path)
		f.baseErr, f.baseTried = errors.New("no such column"), &env.BaselineTwin{Rev: "base"}
		out := onMachine(t, f, true, nil)
		require.Len(t, f.recordsAskFor, asked, path)
		require.Len(t, lostTables(out.Run), asked, path)
		if asked == 0 {
			require.Contains(t, strings.Join(out.Run.Migration.RecordNotes, " "), "could not be measured (")
		}
	}
}

func TestRecordCheck_WhatTheRehearsalComparedIsNotStartedAgain(t *testing.T) {
	same := &insights.Records{}
	for name, c := range map[string]struct {
		check recordCheck
		did   bool
		asked int
	}{
		"compared, the two alike":       {recordCheck{wanted: true, schema: true, started: same}, true, 0},
		"not compared":                  {recordCheck{wanted: true, schema: true, started: same}, false, 1},
		"a seed may have migrated them": {recordCheck{wanted: true, schema: true, seeded: true, started: same}, true, 1},
		"the two differ":                {recordCheck{wanted: true, schema: true}, true, 1},
	} {
		t.Run(name, func(t *testing.T) {
			f := losing(migrationPath)
			twin := &env.BaselineTwin{Rev: "base", Records: same}
			run := &report.Run{Migration: &report.Migration{RecordsCompared: c.did}}
			c.check.findings(t.Context(), f, run, report.Configure(nil), &heldBaseline{twin: twin, tried: twin}, 0, nil, func(s string) string { return s })
			require.Len(t, f.recordsAskFor, c.asked)
		})
	}
}

// An app without a port is waited for longer when the change touches the schema, and the
// version before it is counted in the same way.
func TestAfCI_TheStartIsWaitedForWhenTheSchemaChanges(t *testing.T) {
	for path, waits := range map[string]bool{migrationPath: true, "app/main.go": false} {
		for _, beside := range []bool{true, false} {
			f := losing(path)
			onMachine(t, f, beside, nil)
			require.Equal(t, waits, f.waited, path)
			require.Len(t, f.baseAsked, 1)
			require.Equal(t, waits, f.baseSchema, path)
		}
	}
}

func indexOf(all []string, prefix string) int {
	for i, one := range all {
		if len(one) >= len(prefix) && one[:len(prefix)] == prefix {
			return i
		}
	}
	return -1
}

// Its four starts take longer than one of the base twin.
func TestAfCI_NoTimeForTheRecordsIsSaid(t *testing.T) {
	for left, asked := range map[time.Duration]int{time.Hour: 0, 3 * time.Hour: 1} {
		f := losing(migrationPath)
		e := checkEnv(t, &bytes.Buffer{})
		e.Clock = slowClock{e.Clock}
		ctx, cancel := context.WithTimeout(context.Background(), left)
		out := runChangeCheck(ctx, e, f, f.m, checkOptions{command: "af ci", plan: everything(f.m, false),
			throwaway: true, fresh: true, attempts: defaultAttempts, cpus: overlapCPUs})
		cancel()
		require.Len(t, f.recordsAskFor, asked)
		said := slices.ContainsFunc(out.Run.Unfinished, func(u report.Unfinished) bool { return strings.Contains(u.Reason, "less time was left") })
		require.Equal(t, asked == 0, said)
	}
}

func TestAlreadySaid(t *testing.T) {
	const loss, rewrite, removal = gate.RuleRecordLoss, gate.RuleRecordRewrite, gate.RuleRecordRemoval
	of := func(rule string) report.Finding { return report.Finding{Rule: rule, Where: "public.orders"} }
	for _, c := range []struct {
		before, now string
		said        bool
	}{
		{loss, loss, true}, {loss, rewrite, true}, {removal, loss, true}, {removal, rewrite, true}, {rewrite, rewrite, true},
		{rewrite, loss, false}, {gate.RuleMigrationLint, loss, false},
	} {
		require.Equal(t, c.said, alreadySaid([]report.Finding{of(c.before)}, of(c.now)), "%s, then %s", c.before, c.now)
	}
	other := of(loss)
	other.Where = "public.users"
	require.False(t, alreadySaid([]report.Finding{of(loss)}, other))
}

func TestRecordCopySurvivesTheSameLossAtStartup(t *testing.T) {
	const line = "-- antifailure: removes records from public.orders because <reason>"
	f := losing(migrationPath)
	c := &f.lost.Rehearsal.Records[0]
	c.Fix, c.FixLine = "If this is intended, add this line to the migration (in a code file, behind its comment sign).", line
	f.migration = []report.Finding{{Rule: gate.RuleRecordLoss, Level: report.LevelFail, Title: c.Detail, Where: c.Table}}
	var terminal bytes.Buffer
	e := checkEnv(t, &terminal)
	ci, files, _ := ciReport(t, e, f)
	saved, err := lastrun.Load(e.WorkDir, ci.Run.Environment)
	require.NoError(t, err)
	var decoded report.Run
	require.NoError(t, json.Unmarshal([]byte(files["report.json"]), &decoded))
	for where, body := range map[string]string{
		"terminal": terminal.String(), "comment": files["comment"], "summary": files["job summary"],
		"JSON": decoded.Markdown(), "last run": saved.Run.Markdown(),
	} {
		t.Run(where, func(t *testing.T) {
			require.Equal(t, 1, strings.Count(body, "`"+line+"`"))
		})
	}
}

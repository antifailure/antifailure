package gate_test

import (
	"fmt"
	"html"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/report"
)

const phone = "ALTER TABLE customers ALTER COLUMN phone TYPE varchar(20)"
const amount = "ALTER TABLE invoices ALTER COLUMN amount TYPE numeric(10,2)"
const unique = "ALTER TABLE customers ADD CONSTRAINT customers_email_key UNIQUE (email)"

func policyFor(t *testing.T, settings string) report.Policy {
	t.Helper()
	m, err := manifest.Parse([]byte("version: 1\nname: shop\nservices:\n  - name: web\n    port: 3000\n"+settings), "antifailure.yaml", "")
	require.NoError(t, err)
	before := report.Configure(m.Policy)
	body, err := yaml.Marshal(m)
	require.NoError(t, err)
	reloaded, err := manifest.Parse(body, "antifailure.yaml", "")
	require.NoError(t, err)
	require.Equal(t, before, report.Configure(reloaded.Policy))
	return before
}

func TestMeasuredExamples(t *testing.T) {
	for _, tc := range []struct {
		sql, table string
		ms         float64
		rewrote    []string
		want       string
	}{
		{phone, "customers", 15, []string{"customers"}, "15ms"},
		{amount, "invoices", 30, []string{"invoices"}, "30ms"},
		{unique, "customers", 11, nil, "11ms"},
	} {
		t.Run(tc.sql, func(t *testing.T) {
			r := measured(tc.sql, tc.table, tc.ms, tc.rewrote)
			run := evaluate(r, policyFor(t, ""))
			require.Empty(t, run.Findings)
			md := run.Comment()
			require.Contains(t, md, "Ready to merge")
			require.Contains(t, md, tc.want)
			require.Contains(t, md, tc.sql)
			require.Equal(t, 1, strings.Count(md, "lock_timeout"))
			require.Contains(t, md, "Locks lasted at most")
		})
	}
}

// Prisma and Drizzle write the same migrations with every name in quotes. A short lock was
// not recognized there, because the lint gave the table another name than the database.
func TestMeasuredExamplesInQuotes(t *testing.T) {
	for _, tc := range []struct {
		sql, table string
		rewrote    []string
	}{
		{`ALTER TABLE "customers" ALTER COLUMN "phone" TYPE varchar(20)`, "customers", []string{"customers"}},
		{`ALTER TABLE "public"."invoices" ALTER COLUMN "amount" TYPE numeric(10,2)`, "invoices", []string{"invoices"}},
		{`ALTER TABLE "customers" ADD CONSTRAINT "customers_email_key" UNIQUE ("email")`, "customers", nil},
		{`ALTER TABLE "Order" ALTER COLUMN "count" SET DATA TYPE BIGINT`, "Order", []string{"Order"}},
	} {
		t.Run(tc.sql, func(t *testing.T) {
			run := evaluate(measured(tc.sql, tc.table, 15, tc.rewrote), policyFor(t, ""))
			require.Empty(t, run.Findings)
			require.Contains(t, run.Comment(), "Ready to merge")
		})
	}
}

// The names stand in one line, and whoever takes it apart must not find a table that is not there.
func TestRewrittenTablesStayApart(t *testing.T) {
	r := measured(phone, "customers", 15, []string{"customers", "lines, old", `say "hi"`, " Orders"})
	r.SourceRows = nil
	run := evaluate(r, report.Configure(nil))
	f, ok := findRule(run.Findings, "migration_rewrite")
	require.True(t, ok)
	require.Equal(t, `customers, "lines, old", "say \"hi\"", " Orders"`, f.Where)
	for _, shown := range []string{run.Comment(), insights.Full{Rehearsal: r}.Explain()} {
		require.Contains(t, html.UnescapeString(shown), `customers, "lines, old"`)
		require.NotContains(t, shown, "customers, lines, old")
	}
}

func evaluate(r *insights.Rehearsal, p report.Policy) report.Run {
	found, m := gate.MigrationFindings(insights.Full{Rehearsal: r}, p)
	return report.Run{Findings: found, Migration: m, Workflows: []report.Workflow{{Name: "shop", Verdict: report.VerdictPass}}}
}

func measured(sql, table string, ms float64, rewrote []string) *insights.Rehearsal {
	rows := map[string]int64{"customers": 5000, "invoices": 20000, "Order": 900}
	return &insights.Rehearsal{
		Pending:    []insights.Migration{{Name: "1.sql", SQL: sql}},
		Statements: []insights.StatementTiming{{Migration: "1.sql", Index: 1, SQL: sql, MS: ms, FileMS: ms + 2, FileTables: []string{table}, Rewrote: rewrote}},
		TotalMS:    ms + 2, BranchRows: rows, SourceRows: rows,
		Locks: []insights.LockHold{{Table: table, Mode: "AccessExclusiveLock"}},
		Waits: []insights.Wait{{Table: table, Stops: insights.StopsAll, Migration: "1.sql"}},
		Lint:  insights.Lint(insights.Split("1.sql", sql), insights.Schema{Rows: rows}, insights.LargeTableRows),
	}
}

func TestUnprovenCopy(t *testing.T) {
	r := measured(phone, "customers", 15, []string{"customers"})
	r.SourceRows = nil
	run := evaluate(r, report.Configure(nil))
	require.Len(t, run.Findings, 3)
	require.NotContains(t, run.Markdown(), "production's row counts")
	require.NotContains(t, run.Markdown(), "On a table this size")
}

func TestMeasuredGuards(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*insights.Rehearsal)
	}{
		{"empty", func(r *insights.Rehearsal) { r.SourceRows["customers"] = 0 }},
		{"another locked table", func(r *insights.Rehearsal) {
			r.Statements[0].FileTables = append(r.Statements[0].FileTables, "unverified")
		}},
		{"second wait", func(r *insights.Rehearsal) { r.Waits[0].Also = []string{"unverified"} }},
		{"no lock seen", func(r *insights.Rehearsal) { r.Statements[0].FileTables = nil }},
		{"no wait log", func(r *insights.Rehearsal) { r.Waits = nil }},
		{"no observation", func(r *insights.Rehearsal) { r.LocksNotObserved = true }},
		{"sampler lost", func(r *insights.Rehearsal) { r.LocksCutOff = true }},
		{"not timed", func(r *insights.Rehearsal) { r.Statements[0].MS = 0 }},
		{"commit unknown", func(r *insights.Rehearsal) { r.Statements[0].FileMS = 0 }},
		{"long transaction", func(r *insights.Rehearsal) { r.Statements[0].FileMS = 250 }},
		{"failed", func(r *insights.Rehearsal) { r.Failed = true }},
		{"declined", func(r *insights.Rehearsal) { r.Declined = true }},
		{"blocked", func(r *insights.Rehearsal) { r.Locks[0].Blocking = true }},
		{"queued", func(r *insights.Rehearsal) { r.Waits[0].QueuedMS = 1 }},
		{"lock near limit", func(r *insights.Rehearsal) { r.Locks[0].HeldMS = 490 }},
		{"wait near limit", func(r *insights.Rehearsal) { r.Waits[0].HeldMS = 490 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := measured(phone, "customers", 15, []string{"customers"})
			tc.change(r)
			run := evaluate(r, report.Configure(nil))
			for _, rule := range []string{"migration_rewrite", "no_lock_timeout", "alter_column_type"} {
				f, ok := findRule(run.Findings, rule)
				require.True(t, ok, rule)
				require.Equal(t, report.LevelWarn, f.Level)
			}
			require.Empty(t, run.Migration.Slowest[0].Advice)
		})
	}
}

func TestMeasuredIdentity(t *testing.T) {
	for name, change := range map[string]func(*insights.Rehearsal){
		"did not run":    func(r *insights.Rehearsal) { r.Statements = nil },
		"another file":   func(r *insights.Rehearsal) { r.Statements[0].Migration = "2.sql" },
		"same SQL later": func(r *insights.Rehearsal) { r.Statements[0].Index = 2 },
		"different SQL":  func(r *insights.Rehearsal) { r.Statements[0].SQL = unique },
	} {
		t.Run(name, func(t *testing.T) {
			r := measured(phone, "customers", 15, nil)
			change(r)
			run := evaluate(r, report.Configure(nil))
			require.Len(t, run.Findings, 2)
			require.Equal(t, "no_lock_timeout", run.Findings[0].Rule)
			require.Equal(t, "alter_column_type", run.Findings[1].Rule)
		})
	}
}

func TestMeasuredPolicy(t *testing.T) {
	for _, tc := range []struct {
		key   string
		rules []string
	}{
		{"migration_lint", []string{"no_lock_timeout", "alter_column_type"}},
		{"migration_rewrite", []string{"migration_rewrite"}},
	} {
		for _, level := range []report.Level{report.LevelWarn, report.LevelFail, report.LevelIgnore} {
			t.Run(tc.key+"/"+string(level), func(t *testing.T) {
				r := measured(phone, "customers", 15, []string{"customers"})
				p := policyFor(t, "policy:\n  "+tc.key+": "+string(level)+"\n")
				run := evaluate(r, p)
				require.Len(t, run.Findings, len(tc.rules))
				for i, rule := range tc.rules {
					require.Equal(t, rule, run.Findings[i].Rule)
					require.Equal(t, level, run.Findings[i].Level)
				}
			})
		}
	}
	r := measured(phone, "customers", 15, []string{"customers"})
	p := policyFor(t, "policy:\n  migration_lock:\n    warn_ms: 30\n")
	require.Len(t, evaluate(r, p).Findings, 3)
}

func TestMeasuredLimits(t *testing.T) {
	for _, tc := range []struct {
		ms   float64
		want report.Level
	}{
		{499, ""}, {500, report.LevelWarn}, {1999, report.LevelWarn}, {2000, report.LevelFail}, {9000, report.LevelFail},
	} {
		t.Run(fmt.Sprintf("%.0fms", tc.ms), func(t *testing.T) {
			r := measured(phone, "customers", tc.ms, []string{"customers"})
			r.SourceRows["customers"] = 12_000_000
			r.Waits[0].HeldMS = tc.ms
			r.Waits[0].MS = tc.ms
			run := evaluate(r, report.Configure(nil))
			lock, _ := findRule(run.Findings, "migration_lock")
			require.Equal(t, tc.want, lock.Level)
			if tc.want == report.LevelFail {
				require.Contains(t, run.Markdown(), "Not ready to merge")
			}
		})
	}
}

func TestMeasuredTimeout(t *testing.T) {
	for _, tc := range []struct {
		name          string
		first, second int64
		where         string
	}{
		{"both small", 5000, 20000, ""},
		{"large first", 12_000_000, 20000, "customers"},
		{"large second", 5000, 12_000_000, "invoices"},
		{"configured boundary", 5000, 30000, "invoices"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := measured(phone, "customers", 15, []string{"customers"})
			r.LargeRows = 30000
			r.SourceRows["customers"], r.SourceRows["invoices"] = tc.first, tc.second
			second := measured(amount, "invoices", 30, []string{"invoices"})
			second.Statements[0].Migration = "2.sql"
			second.Waits[0].Migration = "2.sql"
			r.Pending = append(r.Pending, insights.Migration{Name: "2.sql", SQL: amount})
			r.TotalMS += second.TotalMS
			r.Statements = append(r.Statements, second.Statements...)
			r.Locks = append(r.Locks, second.Locks...)
			r.Waits = append(r.Waits, second.Waits...)
			all := append(insights.Split("1.sql", phone), insights.Split("2.sql", amount)...)
			r.Lint = insights.Lint(all, insights.Schema{Rows: r.SourceRows}, r.LargeRows)
			run := evaluate(r, report.Configure(nil))
			if tc.where == "" {
				require.Empty(t, run.Findings)
				require.Equal(t, 1, strings.Count(run.Comment(), "lock_timeout"))
			} else {
				require.Len(t, run.Findings, 1)
				require.Equal(t, "no_lock_timeout", run.Findings[0].Rule)
				require.Equal(t, tc.where, run.Findings[0].Where)
			}
		})
	}
}

func TestMeasuredOtherRules(t *testing.T) {
	for _, tc := range []struct {
		sql, rule string
	}{
		{"TRUNCATE customers", "truncate"},
		{"DROP TABLE customers", "drop_table"},
		{"ALTER TABLE customers RENAME COLUMN phone TO mobile", "rename_column_in_use"},
		{"ALTER TABLE customers ADD COLUMN status text NOT NULL", "not_null_without_default"},
		{"ALTER TABLE customers DISABLE ROW LEVEL SECURITY", "security.db_security.rls_disabled"},
	} {
		t.Run(tc.rule, func(t *testing.T) {
			r := measured(tc.sql, "customers", 15, nil)
			r.Records = []insights.RecordChange{{Table: "customers", Kind: insights.RecordLoss}, {Table: "customers", Kind: insights.RecordRewrite}}
			run := evaluate(r, report.Configure(nil))
			f, ok := findRule(run.Findings, tc.rule)
			require.True(t, ok, tc.rule)
			require.NotEqual(t, report.LevelIgnore, f.Level)
			loss, _ := findRule(run.Findings, gate.RuleRecordLoss)
			require.Equal(t, report.LevelFail, loss.Level)
			rewrite, _ := findRule(run.Findings, gate.RuleRecordRewrite)
			require.True(t, rewrite.Ask)
		})
	}
}

func TestMeasuredDetails(t *testing.T) {
	r := measured(unique, "customers", 0.2, nil)
	for i := 0; i < 5; i++ {
		r.Statements = append(r.Statements, insights.StatementTiming{SQL: "SELECT 1", MS: 2})
	}
	run := evaluate(r, report.Configure(nil))
	require.Empty(t, run.Findings)
	require.Contains(t, run.Comment(), unique)
	require.Contains(t, run.Comment(), "under 1ms")
	require.Contains(t, run.Comment(), "at most 3ms")
}

func TestMeasuredMixed(t *testing.T) {
	r := measured(phone, "customers", 15, []string{"customers"})
	r.Statements[0].RewriteUncertain = true
	run := evaluate(r, report.Configure(nil))
	require.Len(t, run.Findings, 1)
	require.Equal(t, "migration_rewrite", run.Findings[0].Rule)
	r.Statements[0].RewriteUncertain = false
	r.Statements = append(r.Statements, insights.StatementTiming{SQL: amount, Rewrote: []string{"invoices"}})
	run = evaluate(r, report.Configure(nil))
	require.Len(t, run.Findings, 1)
	require.Equal(t, "invoices", run.Findings[0].Where)
}

func TestMeasuredIndex(t *testing.T) {
	const sql = "CREATE INDEX active ON customers (email) WHERE status = 'test-quiet-value'"
	r := measured(sql, "customers", 11, nil)
	run := evaluate(r, report.Configure(nil))
	require.Empty(t, run.Findings)
	require.Contains(t, run.Comment(), "CREATE INDEX active")
	require.NotContains(t, run.Comment(), "test-quiet-value")
}

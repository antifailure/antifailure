package gate

import (
	"fmt"
	"math"
	"slices"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// waitFindings are the tables that other people had to wait for. The limit is for the time
// in which the migration held the lock. The time in which it waited for somebody else
// itself only warns, and so does an UPDATE: it stops who wants the same rows, and nobody
// here knows which those are.
//
// A finding of the linter about the same statement is part of the wait, and the stricter
// level of the two counts. The second result is the findings that no wait speaks for.
func waitFindings(waits []insights.Wait, lint []insights.LintFinding, p report.Policy) (out []report.Finding, left []insights.LintFinding) {
	left = slices.Clone(lint)
	for _, w := range waits {
		if p.LockLevel(w.MS) == report.LevelIgnore && p.LockLevel(w.HeldMS) == report.LevelIgnore {
			continue
		}
		level := p.LockLevel(w.HeldMS)
		if w.Stops == insights.StopsRows || level == report.LevelIgnore {
			level = report.LevelWarn
		}
		if p.MigrationLint == report.LevelFail && slices.ContainsFunc(left, w.Speaks) {
			level = report.LevelFail
		}
		left = slices.DeleteFunc(left, w.Speaks)
		out = append(out, report.Finding{
			Rule: RuleMigrationLock, Level: level, Where: w.Table, FromPage: true,
			Title: w.Title(), Detail: w.Detail(), Fix: w.Fix,
		})
	}
	return out, left
}

// A sample is a lower bound. The time through commit is an upper bound.
// Keep half the warning window in reserve for a slower production run.
func shortLock(r *insights.Rehearsal, st insights.StatementTiming, table string, p report.Policy) bool {
	limit := min(p.LockWarnMS, p.LockFailMS) / 2
	if r.Failed || r.Declined || r.External || r.Unseen || r.Unmoved ||
		r.LocksNotObserved || r.LocksCutOff || r.LocksUnreadWhy != "" || r.Waits == nil ||
		!(st.MS > 0 && st.MS <= st.FileMS && st.FileMS < limit) ||
		!slices.Contains(st.FileTables, table) {
		return false
	}
	for _, name := range st.FileTables {
		if r.SourceRows[name] <= 0 {
			return false
		}
	}
	for _, l := range r.Locks {
		if slices.Contains(st.FileTables, l.Table) && (l.Blocking || l.HeldMS >= limit) {
			return false
		}
	}
	for _, w := range r.Waits {
		if !slices.Contains(st.FileTables, w.Table) && !slices.Contains(w.Also, table) {
			continue
		}
		if w.QueuedMS > 0 || w.Behind != "" || max(w.MS, w.HeldMS) >= limit {
			return false
		}
		for _, name := range w.Also {
			if !slices.Contains(st.FileTables, name) {
				return false
			}
		}
	}
	return true
}

// An uncontended hold says nothing about a future queue. Keep the warning
// for large tables even when this particular file finished quickly.
func timeoutAdvice(r *insights.Rehearsal, st insights.StatementTiming) bool {
	large := r.LargeRows
	if large <= 0 {
		large = insights.LargeTableRows
	}
	for _, name := range st.FileTables {
		if r.SourceRows[name] >= int64(large) {
			return false
		}
	}
	return true
}

// measured separates advice from findings without changing the rehearsal.
// Each statement gets one row even when the server and the lint both saw it.
func measured(r *insights.Rehearsal, lint []insights.LintFinding, p report.Policy, m *report.Migration) ([]insights.LintFinding, []string) {
	ran := r.Slowest(0)
	advice := make([]bool, len(ran))
	timeout := -1
	keep := make(map[string]bool)
	for i, st := range ran {
		// Statements that were sent as one text are all replayed, or none is.
		if st.Replayed && !st.RewriteGuessed {
			continue
		}
		for _, table := range st.Rewrote {
			if !st.RewriteUncertain && !p.ExplicitMigrationRewrite && p.MigrationRewrite == report.LevelWarn && shortLock(r, st, table, p) {
				advice[i] = true
			} else {
				keep[table] = true
			}
		}
	}

	var left []insights.LintFinding
	for _, l := range lint {
		if p.ExplicitMigrationLint || p.MigrationLint != report.LevelWarn || !l.AboutWaiting() {
			left = append(left, l)
			continue
		}
		// The timeout is one finding for the run. Show the first statement
		// that still needs a warning, or give the advice once.
		first := -1
		for _, one := range append([]insights.LintFinding{l}, l.Later...) {
			i := slices.IndexFunc(ran, one.Matches)
			if i < 0 || !shortLock(r, ran[i], one.Table, p) ||
				one.Rule == insights.RuleNoLockTimeout && !timeoutAdvice(r, ran[i]) {
				left = append(left, one)
				first = -1
				break
			}
			if first < 0 {
				first = i
			}
		}
		if first >= 0 {
			advice[first] = true
			if l.Rule == insights.RuleNoLockTimeout {
				timeout = first
			}
		}
	}
	for i, st := range ran {
		if !advice[i] && (i >= 5 || st.MS < 1 && len(st.Rewrote) == 0) {
			continue
		}
		row := report.Statement{SQL: st.SQL, MS: st.MS, Rewrote: st.Rewrote}
		if advice[i] {
			row.SQL = st.AdviceSQL()
			row.Advice = fmt.Sprintf("Locks lasted at most %.0fms.", math.Ceil(st.FileMS))
			if i == timeout {
				row.Advice += " Set lock_timeout to limit the wait for other sessions."
			}
		}
		m.Slowest = append(m.Slowest, row)
	}
	return left, slices.DeleteFunc(r.Rewrote(), func(name string) bool { return !keep[name] })
}

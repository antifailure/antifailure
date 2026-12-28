package gate

import (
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

// Package gate turns what a rehearsal observed into findings ranked by the
// project's own policy.
//
// It is the deterministic evaluator. Nothing here reads a threshold from
// anywhere but the report.Policy it is handed, which is resolved from the
// manifest, so a caller cannot soften a verdict by asking differently. It
// lives in its own package because two front ends now need the same answer:
// af ci, which decides whether a merge is blocked, and the MCP server, which
// tells a model the same thing. Two implementations would drift, and the one
// that drifted would be the one a model believed.
package gate

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/dbsecurity"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// The manifest policy keys for the migration checks. Exported because a
// caller that renders a finding needs to recognise them, and because the
// command line aliases these rather than keeping a second spelling.
const (
	RuleMigrationFailed = "migration_failed"
	RuleRecordLoss      = "migration_record_loss"
	RuleRecordRemoval   = "migration_record_removal"
	// RuleRecordNotChecked is records that should have been counted and were not.
	RuleRecordNotChecked = "migration_record_not_checked"
	RuleRecordRewrite    = "migration_record_rewrite"
	// RuleMigrationNotChecked is a migration with a statement that Antifailure does
	// not run. It has a name of its own so that a refusal never reads as a failure.
	RuleMigrationNotChecked = "migration_not_checked"
	RuleMigrationLock       = "migration_lock"
	// RuleLockNotChecked is nobody having looked at the locks for so long that one
	// over the limit can have gone unseen. It is no lock that was seen.
	RuleLockNotChecked   = "migration_lock_not_checked"
	RuleMigrationRewrite = "migration_rewrite"
	RuleMigrationLint    = "migration_lint"
	RulePlanRegression   = "plan_regression"
	RuleQueryRegression  = "query_regression"
	// RuleRollingBreak is the previous release breaking on the migrated
	// database. RuleRollingUnverified is nobody knowing whether it does. It has
	// a name of its own so that a gap never reads as a break.
	RuleRollingBreak      = "rolling_compatibility"
	RuleRollingUnverified = "rolling_compatibility_unverified"

	// RuleMigrationTimeLimit is a statement that takes longer than production allows, or
	// nearly as long. policy.migration_failed decides, because production would stop it.
	RuleMigrationTimeLimit = "migration_time_limit"
)

// migrationFindings turns an insights run into findings and the section that
// shows the evidence behind them.
//
// Worst first within the migration checks, which is the order the checks are
// appended in: a migration that did not apply, then what it locked, then what
// it rewrote, then what the lint objected to, then the plans, then the query
// counts. Somebody who reads only the first finding has read the most
// important one.
func MigrationFindings(full insights.Full, p report.Policy) ([]report.Finding, *report.Migration) {
	full = full.Measured()
	var out []report.Finding
	m := &report.Migration{Pending: -1, Notes: append([]string(nil), full.Missing...)}
	for _, off := range full.Off {
		m.Notes = append(m.Notes, "turned off in the manifest: "+off)
	}

	blocked := slices.DeleteFunc(slices.Clone(full.Blocked), func(why string) bool { return why == insights.NoMigrations })
	if full.Rehearsal == nil && len(blocked) > 0 && p.Unevaluated != report.LevelIgnore {
		m.Notes = slices.DeleteFunc(m.Notes, func(note string) bool { return slices.Contains(blocked, note) })
		out = append(out, report.Finding{
			Rule: RuleMigrationNotChecked, Level: p.Unevaluated, NotChecked: true,
			Title: strings.Join(blocked, " "),
		})
	}

	if r := full.Rehearsal; r != nil {
		m.Tool = string(r.Tool)
		m.RecordNotes, m.RecordsCompared = r.RecordNotes, r.RecordsCompared > 0
		if !r.External {
			m.Pending = len(r.Pending)
		}
		m.TotalMS = r.TotalMS

		if r.Interrupted != "" {
			m.Interrupted = true
		} else if r.Declined {
			out = append(out, report.Finding{
				Rule: RuleMigrationNotChecked, Level: p.Unevaluated, NotChecked: true,
				Title:  "Nobody could check the migrations, because one of their statements was not run.",
				Detail: r.Error,
				Fix: "This says nothing against the migration. Move the statement out of your migrations, " +
					"or look at them yourself before you merge.",
			})
		} else if r.Broke() {
			out = append(out, report.Finding{
				Rule: RuleMigrationFailed, Level: p.MigrationFailed,
				Title:  "The migrations failed on the test copy.",
				Detail: r.Error,
				Fix:    "Check the failing statement and try the migration again.",
			})
			if r.OwnTimeout == "statement_timeout" || r.OwnTimeout == "lock_timeout" {
				out[len(out)-1].Title = "The migration hit the " + r.OwnTimeout + " it set."
				out[len(out)-1].Fix = "Reduce the work in this statement or revise the limit in the migration."
			}
		}

		for _, s := range r.Slow {
			level := p.MigrationFailed
			if !s.Certain() && level == report.LevelFail {
				level = report.LevelWarn
			}
			out = append(out, report.Finding{Rule: RuleMigrationTimeLimit, Level: level, FromPage: true,
				Title: s.Title(), Detail: s.Detail(), Fix: s.Fix()})
		}

		if r.Tool == insights.ToolCommand {
			if !slices.Contains(m.Notes, insights.NoMigrationFiles) {
				m.Notes = append(m.Notes, insights.NoMigrationFiles)
			}
		} else if r.External {
			m.Notes = append(m.Notes, "The number of pending files was unknown.")
		}
		for _, c := range r.Records {
			f := report.Finding{Where: c.Table, Title: c.Detail, FromPage: true, Level: report.LevelWarn}
			if c.Table != "" {
				f.Count = 1
			}
			switch c.Kind {
			case insights.RecordRemoval:
				f.Rule, f.Fix = RuleRecordRemoval, "Confirm the removal is intended."
			case insights.RecordRewrite:
				f.Rule, f.Ask, f.Fix = RuleRecordRewrite, true, "Look at the statement that writes this column, and at the records it picks."
			case insights.RecordMoving:
				f.Rule, f.Fix = RuleRecordLoss, "Check whether your change removes these records, or a cleanup that runs by itself."
			case insights.RecordLoss:
				f.Rule, f.Level, f.Fix = RuleRecordLoss, p.MigrationFailed, "Keep the original records until you have verified the replacement."
			}
			if c.Fix != "" {
				f.Fix, f.FixLine = c.Fix, c.FixLine
			}
			out = append(out, f)
		}
		if len(r.RecordsUnread) > 0 && p.Unevaluated != report.LevelIgnore {
			// The finding says it, and the notes are normal limits.
			m.RecordNotes = slices.DeleteFunc(slices.Clone(m.RecordNotes), func(n string) bool {
				return slices.Contains(r.RecordsUnread, n)
			})
			out = append(out, report.Finding{
				Rule: RuleRecordNotChecked, Level: p.Unevaluated, NotChecked: true, FromPage: true,
				Title:  "Nobody could check whether the migrations lost records.",
				Detail: strings.Join(r.RecordsUnread, " "),
				Fix: "Where a line above names a setting, that is the way out. Otherwise run the check again. If " +
					"this comes back, look for a migration that leaves another database session open. If a " +
					"table was removed on purpose, say so in the migration.",
			})
		}
		if why := locksUnread(r, p); why != "" && p.Unevaluated != report.LevelIgnore {
			// The finding says it, and the note calls it a normal limit.
			m.Notes = slices.DeleteFunc(m.Notes, func(n string) bool {
				return strings.HasPrefix(n, insights.LocksUnread)
			})
			out = append(out, report.Finding{
				Rule: RuleLockNotChecked, Level: p.Unevaluated, NotChecked: true, FromPage: true,
				Title:  "Nobody could check how long the migrations held their locks.",
				Detail: why,
				Fix: "Run the check again. If this comes back, look for a migration that ends other " +
					"database sessions, or give the database more CPU time.",
			})
		}
		waits, lint := waitFindings(r.Waits, r.Lint, p)
		out = append(out, waits...)
		for _, l := range r.Locks {
			level := p.LockLevel(l.HeldMS)
			if level == report.LevelIgnore && !l.Blocking {
				continue
			}
			m.Locks = append(m.Locks, report.Lock{
				Table: l.Table, Mode: l.Mode, HeldMS: l.HeldMS, Blocking: l.Blocking,
			})
			if level == report.LevelIgnore || r.Waits != nil {
				continue // the waits say more
			}
			detail := fmt.Sprintf(
				"The time covers every lock on the table together, so the strongest may have been held "+
					"for less. Sampled every %s, so the time can be too short.",
				insights.LockSampleInterval)
			if l.Blocking {
				detail = "Another session was seen waiting on it. " + detail
			}
			out = append(out, report.Finding{
				Rule: RuleMigrationLock, Level: level, Where: l.Table,
				// The time is of every lock on the table. A table that was written
				// for two seconds and altered for two milliseconds has the mode of
				// the second and the time of the first.
				Title: fmt.Sprintf("A migration held locks on %s for at least %s, the strongest was %s.",
					l.Table, msWord(l.HeldMS), l.Mode),
				Detail: detail,
				Fix: "Split the statement, or take the lock in a transaction that does nothing " +
					"else, so the window is the statement rather than the migration.",
			})
		}

		lint, rewrote := measured(r, lint, p, m)
		if len(rewrote) > 0 {
			out = append(out, report.Finding{
				Rule: RuleMigrationRewrite, Level: p.MigrationRewrite,
				Where:  coverage.Names(rewrote),
				Title:  fmt.Sprintf("Postgres rewrote %s.", plural(len(rewrote), "table", "tables")),
				Detail: "Postgres copied every row while holding a lock that blocks reads and writes.",
				Fix:    "For a type change, add a new column. Fill it in batches, then switch columns.",
			})
		}

		for _, l := range lint {
			// The finding carries the lint rule's own name, not migration_lint,
			// because "migration_lint" in a comment tells nobody what to change.
			// Availability rules route to the migration_lint policy key, which
			// governs the DDL-safety lint rules together. A database-security
			// rule is a different thing: it carries the security namespace in
			// its rule and routes to the security.db_security key, so a project
			// can gate a broadened grant apart from a non concurrent index and
			// the release gate gives it a security exit code.
			rule := string(l.Rule)
			level := p.MigrationLint
			if l.Rule.Class() == insights.ClassSecurity {
				// The level is the manifest's override for the key when there is
				// one, and otherwise the default the db_security family declares,
				// read back from the same KeySpec so the default lives in one
				// place rather than being copied here. The map distinguishes a
				// key the manifest left unset from one it set to ignore, so an
				// explicit ignore is honoured rather than replaced by the
				// default.
				key := dbsecurity.KeyFor(l.Rule)
				rule = string(key)
				if lvl, ok := p.Security[key]; ok {
					level = lvl
				} else if spec, ok := dbsecurity.KeySpecFor(key); ok {
					level = spec.Default
				}
			}
			out = append(out, report.Finding{
				Rule: rule, Level: level, Where: l.Table,
				Title:  sentence(l.Rule.Title()),
				Detail: lintDetail(l),
				Fix:    l.Fix,
			})
		}
	}

	rolling, notes := rollingFindings(full, p)
	out = append(out, rolling...)
	m.Notes = append(m.Notes, notes...)

	for _, pf := range full.PlanFindings {
		out = append(out, report.Finding{
			Rule: RulePlanRegression, Level: p.PlanRegression, Where: pf.Table,
			Title:  planTitle(pf.Kind),
			Detail: pf.Detail + " " + pf.Statement,
			Fix:    "Check the index the planner stopped using, and the statistics on that table.",
		})
	}

	if d := full.Regression; d != nil && !d.Empty() {
		out = append(out, report.Finding{
			Rule: RuleQueryRegression, Level: p.QueryRegression,
			Title:  regressionTitle(*d),
			Detail: regressionDetail(*d),
			Fix: "Compare against the baseline saved on the base branch. A query running 412 " +
				"times means nothing without knowing it ran 4 times before.",
		})
	}
	m.Skipped = len(full.Skipped)
	for _, gap := range full.Skipped {
		fix := "Check this file with the migration tool for its database before merging."
		if gap.Reason == insights.AlreadyApplied {
			m.Edited++
			fix = "Write a new migration instead of changing an old one."
		}
		out = append(out, report.Finding{Rule: RuleMigrationNotChecked, Level: report.LevelWarn, NotChecked: true, Count: 1,
			Title: "A migration was not checked.", Where: migrationPath(gap.Path), Detail: string(gap.Reason),
			Fix: fix})
	}
	// Last so a measured failure still decides the exit.
	if m.Interrupted {
		r := full.Rehearsal
		level := p.Unevaluated
		if (r.Interrupted == insights.UnconfirmedResource || r.RecordsSkipped) && p.MigrationFailed == report.LevelFail {
			level = report.LevelFail
		}
		gap := InterruptedFinding(r.Interrupted, level)
		gap.Title, gap.Fix = r.InterruptionAdvice()
		out = append(out, gap)
	}
	return out, m
}

// InterruptedFinding also translates an older saved failure with a known cause.
func InterruptedFinding(stop insights.Interruption, level report.Level) report.Finding {
	cause, fix := stop.Advice()
	if level != report.LevelFail {
		level = report.LevelWarn
	}
	return report.Finding{Rule: RuleMigrationNotChecked, NotChecked: true, Level: level, Title: cause, Fix: fix}
}

// locksUnread says why a lock over the project's limit can have gone unseen, and
// nothing when it cannot. The limit is inclusive for a lock, so it is here too.
func locksUnread(r *insights.Rehearsal, p report.Policy) string {
	why := ""
	if r.LocksUnreadWhy != "" {
		why = " The first look that failed said: " + sentence(strings.TrimSuffix(r.LocksUnreadWhy, "."))
	}
	// Every run has an interval between two looks, so a limit as short as that would
	// fail them all, and running the check again would not help.
	wide := r.LocksUnreadMS > float64(insights.WideGap.Milliseconds())
	switch {
	case wide && p.LockFailMS > 0 && r.LocksUnreadMS >= p.LockFailMS:
		return fmt.Sprintf("pg_locks was not read for %s, and the limit for a lock is %s, so a lock "+
			"over the limit can have gone unseen.", msWord(r.LocksUnreadMS), msWord(p.LockFailMS)) + why
	case r.LocksCutOff:
		return fmt.Sprintf("The connection that reads pg_locks was lost before the migrations ended, "+
			"and for up to %s nobody saw their locks.", msWord(r.LocksUnreadMS)) + why
	}
	return ""
}

// rollingFindings is what running the previous release on the migrated database
// said: a break, a gap, or a note about a normal limit.
//
// A break needs a proof. The same workflow has to pass without this change's
// migrations, which insights.GradeRolling decides. A workflow that fails both
// ways is no evidence against the migration.
func rollingFindings(full insights.Full, p report.Policy) ([]report.Finding, []string) {
	r := full.Rolling
	if r == nil || p.RollingCompatibility == report.LevelIgnore {
		return nil, nil
	}
	gap := func(why string) []report.Finding {
		if r.Trigger != "" {
			why = "The rehearsal recorded " + r.Trigger + ". " + sentence(strings.TrimSuffix(why, "."))
		}
		return []report.Finding{{
			Rule: RuleRollingUnverified, Level: report.LevelWarn, NotChecked: true, FromPage: true,
			Title:  "Nobody could check whether the previous release still works on the migrated database.",
			Detail: sentence(strings.TrimSuffix(strings.TrimSpace(why), ".")),
			Fix: "Fix what stopped the check and run it again. Until then, make sure that the " +
				"version you run today can use the new schema.",
		}}
	}

	switch r.Verdict {
	case insights.RollingFail:
		broken := r.Broken()
		detail := make([]string, 0, len(broken)+1)
		for i, b := range broken {
			if i == rollingShown {
				detail = append(detail, plural(len(broken)-i, "more task fails", "more tasks fail")+" too.")
				break
			}
			detail = append(detail, strings.TrimSuffix(b, ".")+".")
		}
		if len(r.Findings) == 0 {
			// Nothing names the cause, so the reader gets the short list.
			for i, c := range r.Changes {
				if i == rollingShown {
					break
				}
				detail = append(detail, sentence(c.Breaks()))
			}
		}
		if r.Trigger != "" {
			detail = append(detail, "The command ran "+r.Trigger+".")
		}
		return []report.Finding{{
			Rule: RuleRollingBreak, Level: p.RollingCompatibility, Count: len(broken), FromPage: true,
			Title:  "The previous release stops working on the migrated database.",
			Detail: strings.Join(detail, " "),
			Fix: "Both versions run at once during a deploy, so split the change. Add the new " +
				"form first and move the code over. Remove the old form once no running version uses it.",
		}}, nil

	case insights.RollingBlocked:
		if full.Rehearsal == nil || full.Rehearsal.Failed {
			// There is no migrated database to run it on, and the report already
			// says why.
			return nil, nil
		}
		return gap(r.Reason), nil

	case insights.RollingOff:
		if full.Rehearsal == nil || rollingTurnedOff(full) {
			return nil, nil
		}
		if full.Rehearsal.Tool != insights.ToolCommand && len(full.Rehearsal.Pending) == 0 {
			return nil, nil
		}
		return nil, []string{RollingNotNeeded + r.Reason}

	case insights.RollingPass, insights.RollingUnverified:
		alone, both, rest := r.Unanswered()
		switch {
		case len(alone) > 0:
			return gap("on the migrated database these tasks failed: " + strings.Join(alone, ", ") +
				". Nobody could see whether they pass without the migrations. " +
				strings.Join(r.Missing, " ")), nil
		case r.Verdict == insights.RollingUnverified:
			return gap("no task says anything about the migrations, because the previous " +
				"release does not pass these without them either: " + strings.Join(both, ", ")), nil
		case r.VisitorOnly || r.Trigger != "":
			note := RollingChecked
			if r.VisitorOnly {
				note = insights.RollingVisitors
			}
			if r.Trigger != "" {
				note += " The command ran " + r.Trigger + "."
			}
			if len(both)+len(rest) > 0 {
				note += " These tasks gave no answer: " + strings.Join(append(both, rest...), ", ")
			}
			return nil, []string{note}
		case len(both)+len(rest) > 0:
			return nil, []string{RollingPartly + strings.Join(append(both, rest...), ", ")}
		}
		return nil, nil
	}
	return gap("the check answered " + string(r.Verdict) + ", which this version does not know"), nil
}

// rollingShown is how many workflows and schema changes the finding names.
const rollingShown = 3

// How the notes about a normal limit open. report.expectedNotes knows them,
// and the MCP server keeps this part and holds back the rest.
const (
	RollingChecked   = "The previous release passed the rolling deploy check."
	RollingNotNeeded = "the previous release was not run on the migrated database: "
	RollingPartly    = "the previous release works on the migrated database, and these workflows gave no answer there: "
)

// rollingTurnedOff reports whether the manifest turned the check off, which is
// already a note of its own.
func rollingTurnedOff(full insights.Full) bool {
	for _, off := range full.Off {
		if strings.HasPrefix(off, insights.RollingOffEntry) {
			return true
		}
	}
	return false
}

// lintDetail puts the row count in the sentence rather than in a footnote,
// because it is what turns "this rewrites the table" from a note into an
// outage.
func lintDetail(l insights.LintFinding) string {
	if l.Table == "" || l.Rows == 0 {
		return l.Detail
	}
	return fmt.Sprintf("%s The branch holds about %d rows in %s.", l.Detail, l.Rows, l.Table)
}

func planTitle(k insights.PlanChange) string {
	switch k {
	case insights.PlanNewSeqScan:
		return "A table is now read end to end that was not before."
	case insights.PlanLostIndex:
		return "An index the planner used before is no longer used."
	default:
		return "The planner's cost estimate grew."
	}
}

func regressionTitle(d insights.Diff) string {
	var parts []string
	if n := len(d.Slower); n > 0 {
		parts = append(parts, plural(n, "statement is slower", "statements are slower"))
	}
	if n := len(d.Heavier); n > 0 {
		parts = append(parts, plural(n, "statement reads much more each time", "statements read much more each time"))
	}
	if n := len(d.Busier); n > 0 {
		parts = append(parts, plural(n, "statement runs more often", "statements run more often"))
	}
	if n := len(d.NewQueries); n > 0 {
		parts = append(parts, plural(n, "statement is new", "statements are new"))
	}
	return "Against the baseline, " + strings.Join(parts, ", ") + "."
}

func regressionDetail(d insights.Diff) string {
	var b strings.Builder
	for _, c := range d.Slower {
		fmt.Fprintf(&b, "%.1f times slower, %.2fms then and %.2fms now: %s ", c.Factor, c.Before, c.After, c.Text)
	}
	for _, c := range d.Heavier {
		fmt.Fprintf(&b, "This query now reads about %.0f times as much of the database as before, %.0f blocks then and %.0f now: %s ",
			c.Factor, c.Before, c.After, c.Text)
	}
	for _, c := range d.Busier {
		fmt.Fprintf(&b, "%.0f times more often, %.0f then and %.0f now: %s ", c.Factor, c.Before, c.After, c.Text)
	}
	for _, q := range d.NewQueries {
		fmt.Fprintf(&b, "new, %d calls and %.1fms in total: %s ", q.Calls, q.TotalMs, q.Text)
	}
	return strings.TrimSpace(b.String())
}

// egressFinding is the environment reaching for something the manifest does
// not mention.
//
// The request was refused either way: the twin sits on a network with no route
// out and the proxy decided against it. What this adds is whether the attempt
// stops the merge, which until now it did not, so a run whose environment tried
// to reach an unknown host still reported pass and exited zero.
// msWord prints milliseconds the way somebody reads them.
func msWord(ms float64) string {
	switch {
	case ms < 1000:
		return fmt.Sprintf("%.0fms", ms)
	case ms < 60000:
		return fmt.Sprintf("%.1fs", ms/1000)
	default:
		return fmt.Sprintf("%dm%02ds", int(ms)/60000, (int(ms)%60000)/1000)
	}
}

// plural and sentence are duplicated from the command line's output helpers
// rather than shared. They are three lines of grammar each, and a package
// dependency in this direction purely to avoid retyping "%d %s" would be a
// worse trade than the retyping.
func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("%d %s", n, one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// sentence capitalises a rule title so it reads beside the findings written as
// sentences. The lint rules name themselves in lower case, because they are
// headings elsewhere.
func sentence(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

// Quote control characters even in terminal output. Markdown adds its own code span.
func migrationPath(p string) string {
	quoted := strconv.Quote(p)
	return quoted[1 : len(quoted)-1]
}

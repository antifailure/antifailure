package mcp

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/dbsecurity"
	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/pgcrash"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// The title, the detail and the fix of a finding can quote a database, a container,
// a migration or antifailure.yaml. So none of them is passed on. Each rule has its
// own sentence here, and a rule that nobody listed gets a sentence that says so. A
// new rule is held back until somebody writes words for it.

// ruleWords is what a rule means and what to do about it.
type ruleWords struct{ says, do string }

const (
	readChaos    = "Run 'af chaos' in a terminal to read the details."
	readInsights = "Run 'af insights' in a terminal to read the details."
	chaosHeld    = "The details are held back here, because they can quote the database, a container or " +
		"antifailure.yaml. " + readChaos
	insightsHeld = "The details are held back here, because they can quote the migration or the database, " +
		"which is untrusted input. " + readInsights
	unlistedRule = "This server has no words of its own for this rule."
)

// chaosWords cover the rules that pgcrash and gate give for a fault.
var chaosWords = map[string]ruleWords{
	gate.RuleFaultRefused: {"A declared fault could not be injected, so recovery from it was not checked.",
		"Correct the fault, or the environment it is aimed at. Its error field in the detail says more."},
	gate.RuleFaultUnsafe: {"A declared fault was refused, because it would have reached outside this copy.",
		"Change the fault so that its effect stays inside the environment, or remove it."},
	gate.RuleFaultNotUndone: {"A fault was left in place, so everything after it ran in a broken environment.",
		"Remove the environment with teardown_environment and start it again."},
	pgcrash.RuleLostCommit: {"After a crash the database lost commits that it had confirmed.",
		"Check synchronous_commit and fsync on this database. With either off, a crash loses confirmed commits."},
	pgcrash.RulePhantomCommit: {"After a crash the database held rows that this run never wrote.",
		"Check that nothing else writes to the engine's schema. If nothing does, keep this database."},
	pgcrash.RuleNoCrash: {"The database did not crash, so its recovery was not checked.",
		"Aim the fault at the database's own container."},
	pgcrash.RuleNoReplay: {"What the database replayed after the crash is not established, or it is wrong.",
		"Read the database's log around the fault."},
	pgcrash.RuleReplayShort: {"The replay ended before what a client had seen as saved, or where it ended is not known.",
		"Keep log_checkpoints on. Read the database's log around the fault."},
	pgcrash.RuleNotInProduction: {"The database did not come back to normal operation after the crash.",
		"Read the database's log for how far the start came."},
	pgcrash.RuleTimelineMoved: {"The database came back on a different timeline after the crash.",
		"Look for a restore or a promotion in the run. A crash alone does not do this."},
	pgcrash.RuleRelationDamaged: {"A table and its index disagree after the crash.",
		"Keep this database. This is damage and not a setting."},
	pgcrash.RuleChecksumsOff: {"Data checksums are off, so a page that the crash tore would not be noticed.",
		"Turn data checksums on if that matters here."},
	pgcrash.RuleAmcheckUnavailable: {"The tables and indexes could not be checked after the crash.",
		"Install the amcheck extension in the database image."},
	pgcrash.RuleInconsistentLedger: {"The numbers of confirmed and present writes do not add up, so nothing is concluded from them.",
		readChaos},
	pgcrash.RuleControlUnreadable: {"The database's control file could not be read, so part of its recovery was not checked.",
		"Check that pg_controldata is in the database image, and that the data directory is the right one."},
	pgcrash.RuleInvariantBroken: {"A data rule held before the fault and does not hold after the recovery.",
		"Keep this database. The invariants in the detail say which rule."},
	pgcrash.RuleInvariantAlreadyViolated: {"A data rule was already broken before the fault, so the fault proves nothing about it.",
		"Fix the data or the rule, then run the fault again."},
	pgcrash.RuleInvariantUnevaluated: {"A data rule could not be asked, so nobody knows whether the fault broke it.",
		"Run 'af invariants' in a terminal to read the database's message."},
}

// migrationWords cover the rules that a migration rehearsal gives. The rules of the
// linter have a title of their own, so they need only a fix.
var migrationWords = map[string]ruleWords{
	gate.RuleRecordLoss:    {"The migration lost records or left a column with fewer filled values.", "Keep the original data until the replacement has been verified."},
	gate.RuleRecordRemoval: {"The migration file says this is intended.", "Confirm the removal was intentional."},
	gate.RuleMigrationFailed: {"The migrations did not apply to a copy with production's shape in it.",
		"Fix the statement that failed. It would have failed in production too."},
	gate.RuleMigrationNotChecked: {"Nobody could check the migrations, because one of their statements was not run.",
		"Move the statement that Antifailure does not run out of the migrations, or have a person look at them."},
	gate.RuleMigrationLock: {"A migration held a lock on a table for too long.",
		"Split the statement, or take the lock in a transaction that does nothing else."},
	gate.RuleMigrationRewrite: {"Postgres rewrote a table, which copies every row under a lock.",
		"Do the change in steps that do not rewrite: add, backfill, then swap."},
	gate.RuleMigrationLint: {"A migration does something that is risky on a large table.", readInsights},
	gate.RulePlanRegression: {"The plan of a query got worse.",
		"Check the index the planner stopped using, and the statistics on that table."},
	gate.RuleQueryRegression: {"Queries are slower, or run more often, than in the saved baseline.",
		"Compare with the baseline of the base branch."},
	gate.RuleRollingBreak: {"The previous release stops working on the migrated database.",
		"Split the change: add the new form first, move the code over, and remove the old form when no release uses it. " +
			"detail.previous_release names the workflows and the schema changes."},
	gate.RuleRollingUnverified: {"Nobody could check whether the previous release still works on the migrated database.",
		"detail.previous_release.not_checked_because says what stopped the check. Fix that and run it again."},
}

var lintFixes = map[insights.Rule]string{
	insights.RuleNoLockTimeout:          "Put SET lock_timeout = '3s' before the first statement.",
	insights.RuleNotNullNoDefault:       "Add the column nullable, backfill it in batches, then add NOT NULL.",
	insights.RuleSetNotNull:             "Add a CHECK (column IS NOT NULL) NOT VALID, validate it, then set NOT NULL.",
	insights.RuleAlterColumnType:        "Add a new column of the new type, backfill it, switch reads and writes, then drop the old one.",
	insights.RuleIndexNotConcurrent:     "Use CREATE INDEX CONCURRENTLY, outside a transaction.",
	insights.RuleDropIndexNotConcurrent: "Use DROP INDEX CONCURRENTLY, outside a transaction.",
	insights.RuleReindexNotConcurrent:   "Use REINDEX CONCURRENTLY, outside a transaction.",
	insights.RuleForeignKeyNotValid:     "Add the constraint NOT VALID, then VALIDATE CONSTRAINT in a second migration.",
	insights.RuleCheckNotValid:          "Add the constraint NOT VALID, then VALIDATE CONSTRAINT in a second migration.",
	insights.RuleUniqueConstraint:       "Use CREATE UNIQUE INDEX CONCURRENTLY first, then add the constraint with USING INDEX.",
	insights.RuleBackfillWithDDL:        "Put the row change in a migration of its own, after the one that changes the table.",
	insights.RuleRenameColumnInUse:      "Add the new column, write to both, move the readers, then drop the old one.",
	insights.RuleDropColumnInView:       "Change or drop the view first, in its own migration.",
}

// wordsForMigration are the words for a rule of the rehearsal, and whether this
// server has any.
func wordsForMigration(rule string) (ruleWords, bool) {
	if w, known := migrationWords[rule]; known {
		return w, true
	}
	if spec, known := dbsecurity.KeySpecFor(report.PolicyKey(rule)); known {
		return ruleWords{asSentence(spec.Title), readInsights}, true
	}
	for _, r := range insights.AllRules() {
		if string(r) == rule {
			fix := lintFixes[r]
			if fix == "" {
				fix = readInsights
			}
			return ruleWords{asSentence(r.Title()), fix}, true
		}
	}
	return ruleWords{unlistedRule, readInsights}, false
}

func asSentence(s string) string {
	s = strings.TrimSuffix(strings.TrimSpace(s), ".")
	if s == "" {
		return unlistedRule
	}
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

// migrationTitles are the shapes of a title that says more than our own sentence: a
// name that was checked as Where, one of Postgres's lock modes, and numbers.
var migrationTitles = map[string]*regexp.Regexp{
	gate.RuleMigrationLock: regexp.MustCompile(`^A migration held (?:ACCESS SHARE|ROW SHARE|ROW EXCLUSIVE|` +
		`SHARE UPDATE EXCLUSIVE|SHARE|SHARE ROW EXCLUSIVE|EXCLUSIVE|ACCESS EXCLUSIVE|` +
		`(?:Access|Row|Share|Update|Exclusive)+Lock) on ([A-Za-z0-9_.-]{1,63}) for (?:at least )?[0-9.ms]{2,12}\.$`),
	gate.RuleMigrationRewrite: regexp.MustCompile(`^Postgres rewrote [0-9]{1,6} tables?\.$`),
	gate.RuleQueryRegression: regexp.MustCompile(`^Against the baseline, ` +
		`(?:[0-9]{1,6} statements? (?:is slower|are slower|runs more often|run more often|is new|are new)(?:, |\.$)){1,3}$`),
}

// The gate uses the same rule for a skipped file and a refused statement.
// Only the file has a location. Never repeat the location or detail as advice.
func findingMigrationWords(f report.Finding) ruleWords {
	if f.Rule == gate.RuleMigrationNotChecked && f.Where != "" {
		if f.Detail == string(insights.AlreadyApplied) {
			return ruleWords{"The database already recorded a migration that changed.", "Write a new migration instead of changing an old one."}
		}
		return ruleWords{"A migration file was not checked.", "Check the file with the migration tool for its database."}
	}
	words, _ := wordsForMigration(f.Rule)
	return words
}

// migrationTitle is the finding's own title when it has the shape of its rule.
func migrationTitle(f report.Finding, own string) string {
	shape := migrationTitles[f.Rule]
	if shape == nil {
		return own
	}
	m := shape.FindStringSubmatch(f.Title)
	if m == nil || len(m) > 1 && m[1] != f.Where {
		return own
	}
	return f.Title
}

var rowsPattern = regexp.MustCompile(` The branch holds about ([0-9]{1,18}) rows in `)

// rowsIn repeats the number of rows that the linter gave, which is what makes a
// warning about a table worth reading.
func rowsIn(detail string) string {
	m := rowsPattern.FindStringSubmatch(detail)
	if m == nil {
		return ""
	}
	if _, err := strconv.ParseInt(m[1], 10, 64); err != nil {
		return ""
	}
	return " The branch holds about " + m[1] + " rows in this table."
}

var ruleNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]*(\.[a-z0-9_-]+){0,3}$`)

// checkedRule repeats a rule that looks like one.
func checkedRule(rule string) string {
	if len(rule) <= 80 && ruleNamePattern.MatchString(rule) {
		return rule
	}
	return "unknown_rule"
}

func faultDetail(f report.Finding, fallback string) string {
	if f.Invariant != nil {
		return f.Invariant.Summary(checkedName(f.Invariant.Name))
	}
	return fallback
}

// chaosFindings are the findings of a run of faults, in our own words.
func chaosFindings(in []report.Finding) []report.Finding {
	out := make([]report.Finding, 0, len(in))
	for _, f := range in {
		words, known := chaosWords[f.Rule]
		if !known {
			words = ruleWords{unlistedRule, readChaos}
		}
		where, _ := safeIdentifierList(f.Where)
		out = append(out, report.Finding{
			Rule: checkedRule(f.Rule), Level: f.Level, Count: f.Count,
			Title: words.says, Detail: faultDetail(f, chaosHeld), Fix: words.do, Where: where,
		})
	}
	return out
}

// controlStates are the words pg_controldata has for the state of a cluster.
var controlStates = map[string]bool{
	"starting up": true, "shut down": true, "shut down in recovery": true, "shutting down": true,
	"in crash recovery": true, "in archive recovery": true, "in production": true,
}

func controlState(s string) string {
	if s == "" || controlStates[s] {
		return s
	}
	return heldBack
}

var walPosition = regexp.MustCompile(`^[0-9A-Fa-f]{1,8}/[0-9A-Fa-f]{1,8}$`)

func walPositionOf(s string) string {
	if s == "" || walPosition.MatchString(s) {
		return s
	}
	return heldBack
}

// amcheckSays is "ok", or that amcheck said something else. What it says quotes the
// names of tables and indexes.
func amcheckSays(s string) string {
	if s == "" || s == "ok" {
		return s
	}
	return "not ok " + heldBack
}

// Both agent tools must use the same fixed descriptions for record checks.
func init() {
	for _, rule := range []string{gate.RuleRecordLoss, gate.RuleRecordRemoval} {
		ruleTexts[rule] = ruleText(migrationWords[rule])
	}
}

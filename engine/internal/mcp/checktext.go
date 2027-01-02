package mcp

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/canaryleak"
	"github.com/antifailure/antifailure/engine/internal/dbsecurity"
	"github.com/antifailure/antifailure/engine/internal/egress"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/pgcrash"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runnerpath"
	"github.com/antifailure/antifailure/engine/internal/security"
	"github.com/antifailure/antifailure/engine/internal/security/authz"
	injectionrules "github.com/antifailure/antifailure/engine/internal/security/injection"
	"github.com/antifailure/antifailure/engine/internal/security/sideeffect"
	"github.com/antifailure/antifailure/engine/internal/security/ssrf"
	"github.com/antifailure/antifailure/engine/internal/servicehealth"
	"github.com/antifailure/antifailure/engine/internal/supply"
)

// What check_change says, and why it copies no sentence out of the run.
//
// A report is written for a person. Its sentences quote a database error, the
// output of a command, a page, a file in the change and the names in
// antifailure.yaml. The change or the application can choose all of those, and a
// database error can quote a value from the copy of production.
//
// So the rule here is the other way round from safeFindings. Nothing a finding
// says is repeated. Its rule picks a sentence that is written in this file, and
// what may go beside it is a number, a level, or a name and a place that look like
// one. A rule that is added tomorrow gets the general sentence, and no text of its
// own, until somebody writes one here.

// ruleText is what a rule means and what to do about it.
type ruleText struct{ says, do string }

const readInTerminal = "Run 'af test' in a terminal to read the details."

// unknownRule is the text for a rule that is not in this file.
var unknownRule = ruleText{"A check found a problem that this tool has no description for.", readInTerminal}

// ruleTexts are the rules outside the families below.
var ruleTexts = map[string]ruleText{
	gate.RuleMigrationFailed: {"The migrations failed on a test copy of the database.",
		"Run 'af ci' in a terminal to read the database's message, then fix the migration."},
	gate.RuleMigrationNotChecked: {"A migration was not checked.", "Run 'af insights' in a terminal to see why."},
	gate.RuleRecordNotChecked: {"Nobody could check whether the migrations lost records.",
		"Run the check again. If it comes back, run 'af insights' in a terminal to see which tables and why."},
	gate.RuleLockNotChecked: {"Nobody could check how long the migrations held their locks.",
		"Run the check again. If it comes back, look for a migration that ends other database sessions."},
	gate.RuleMigrationLock: {"A migration held a lock on this table.",
		"Split the statement, or take the lock in a transaction that does nothing else."},
	gate.RuleMigrationTimeLimit: {"A statement takes longer than production's statement_timeout allows, or nearly as long.",
		"Run 'af insights' in a terminal to see which one. Do its work in smaller steps, or set a longer limit in the migration."},
	gate.RuleMigrationRewrite: {"A migration made Postgres rewrite this table, which blocks every read of it.",
		"Do the change in steps that do not rewrite: add, backfill, then swap."},
	gate.RuleMigrationLint: {"A migration does something that is not safe on a busy table.",
		"Run 'af insights' in a terminal to read which statement."},
	gate.RulePlanRegression: {"Postgres now picks a slower way to run a query on this table.",
		"Check the index the planner stopped using, and the statistics on the table."},
	gate.RuleQueryRegression: {"The application runs more queries, or slower ones, than on the base branch.",
		"Run 'af insights' in a terminal to read which queries."},
	egress.RuleSurprise: {"The application tried to reach a host that antifailure.yaml does not mention. The request was refused.",
		"If the call is meant to happen, add a rule for the host under egress in " +
			"antifailure.yaml. If it is not, remove the call."},
	egress.RuleUnsubstituted: {"A sandbox rule should have swapped the key in a request for a " +
		"test key, and it did not. The request may have carried a live key.",
		"Set the test key that the rule names, then check again."},
	"egress_evidence_unverified": {"The record of outside calls could not be read, so nobody " +
		"knows what the application reached.",
		readInTerminal},
	ruleCheckFailed: {"One of the project's own commands under checks failed.",
		"Run the same command in the checkout and fix what it reports."},
	ruleUnevaluated: {"Something could not be checked, so the change is not proven.",
		"Read not_checked for which. " + readInTerminal},
	ruleWorkflowsUnverified: {"No task (workflows in antifailure.yaml) reached an answer " +
		"about the application.",
		"Read not_checked for which. " + readInTerminal},
	gate.RuleRollingBreak: {"The previous release stops working on the migrated database.",
		"Split the change: add the new form first, move the code over, and remove the old form when no release uses it. " + readInTerminal},
	gate.RuleRollingUnverified: {"Nobody could check whether the previous release still works on the migrated database.",
		readInTerminal},
	"security.side_effect.comparison_unverified": {"The calls and messages this change sends could not all be compared with the base branch.",
		readInTerminal},
	"load_regression": {"Load crossed a limit that antifailure.yaml sets.",
		"Open run_load_test with find_tools to see which route is slow."},
	"masking": {"Data in the copy still looks like real personal data.",
		"Add a masking rule for the column, so that its values are replaced, then make a new " +
			"database copy. Run 'af mask verify' in a terminal to read which column."},
	servicehealth.RuleCrashed: {"A service ended with an error while the change was checked.",
		"Open read_service_logs with find_tools, or run 'af test' in a terminal to read its last lines. Then handle that failure."},
	servicehealth.RuleOutOfMemory: {"A service was ended because it used more memory than it may.",
		"Find what the change keeps in memory, or give the service more under resources.memory."},
	servicehealth.RuleStopped: {"A web service or a worker ended, and it is meant to keep running.",
		"Find out why it finished. " + readInTerminal},
	servicehealth.RuleLogged: {"A service logged a crash and kept running.",
		"Find the request or the job that caused it and handle the failure there. " + readInTerminal},
	servicehealth.RuleNotChecked: {"Nobody could see for all of the time whether this service crashed.",
		readInTerminal},
	env.RuleInvariantHealed: {"A data rule was broken for a while during the workflows.",
		"If the data may never look like this, make the change in one transaction and add always: true to the rule. If it may for a moment, give the rule a timeout. " + readInTerminal},
	env.RuleServerError: {"A page answered with an error of the server, and the tasks passed all the same.",
		"Open read_service_logs with find_tools. If the task is meant to meet this error, nothing has to change."},
	env.RuleMustHappen: {"Something that this run was meant to do did not happen, or nobody could see whether it did.",
		"Check that a workflow still reaches it. " + readInTerminal},
	"cleanup": {"Something was left behind when the copy was deleted.",
		"Run 'af down' in a terminal."},
	report.RuleRouteCoverage: {"The run opened fewer of the application's routes than policy.coverage asks for.",
		"Add a task (workflows in antifailure.yaml) for the routes that were not opened. Run " +
			"'af coverage' in a terminal to list them."},
	gate.RuleFaultRefused: {"A failure listed under chaos in antifailure.yaml could not be " +
		"caused, so recovery from it was not checked.", readInTerminal},
	gate.RuleFaultUnsafe: {"A failure listed under chaos in antifailure.yaml was refused, " +
		"because it would have reached outside this app copy.", readInTerminal},
	gate.RuleFaultNotUndone: {"A failure that was caused on purpose was not undone, so " +
		"everything after it ran in a broken app copy.",
		"Remove the app copy with teardown_environment, then check again."},
	pgcrash.RuleLostCommit:    {"After a crash the database lost a row that it had confirmed.", readInTerminal},
	pgcrash.RulePhantomCommit: {"After a crash the database held a row that was never confirmed.", readInTerminal},
	pgcrash.RuleNoCrash:       {"The database did not crash, so its recovery was not checked.", readInTerminal},
	pgcrash.RuleNoReplay: {"The database had no saved changes to repeat after " +
		"its crash, so its recovery was not checked.", readInTerminal},
	pgcrash.RuleReplayShort:     {"The database's recovery stopped before the end of its log.", readInTerminal},
	pgcrash.RuleNotInProduction: {"The database did not come back to normal operation after the crash.", readInTerminal},
	pgcrash.RuleTimelineMoved:   {"The database came back on a different timeline after the crash.", readInTerminal},
	pgcrash.RuleRelationDamaged: {"A table or an index was damaged after the crash.", readInTerminal},
	pgcrash.RuleChecksumsOff: {"Data checksums are off, so a page that the crash " +
		"left half written would not be noticed.", readInTerminal},
	pgcrash.RuleAmcheckUnavailable: {"The indexes could not be checked after the crash.", readInTerminal},
	pgcrash.RuleInconsistentLedger: {"The record of confirmed writes was not consistent, so durability was not checked.", readInTerminal},
	pgcrash.RuleControlUnreadable:  {"The database's control file could not be read, so its recovery was not checked.", readInTerminal},
	pgcrash.RuleInvariantBroken: {"A data rule held before the failure and does not " +
		"hold after the recovery.", readInTerminal},
	pgcrash.RuleInvariantAlreadyViolated: {"A data rule was already broken before the " +
		"failure, so the failure proves nothing about it.", readInTerminal},
	pgcrash.RuleInvariantUnevaluated: {"A data rule could not be checked, so nobody knows " +
		"whether the failure broke it.", readInTerminal},
	"review.security":       {"The code review found a possible security problem here.", reviewAgain},
	"review.correctness":    {"The code review found a possible bug here.", reviewAgain},
	"review.edge_case":      {"The code review found a case here that the code may not handle.", reviewAgain},
	"review.error_handling": {"The code review found an error here that may not be handled.", reviewAgain},
	"review.concurrency":    {"The code review found a possible race or deadlock here.", reviewAgain},
	"review.data_shape":     {"The code review found data here that may not have the shape the code expects.", reviewAgain},
	"review.dead_code":      {"The code review found code here that nothing calls.", reviewAgain},
}

const reviewAgain = "Open review_change with find_tools to read it."

// familyTexts are the titles that each security family declares for its keys.
// They are constants in those packages and take no value from a run.
var familyTexts = func() map[string]ruleText {
	out := map[string]ruleText{}
	for _, keys := range [][]security.KeySpec{
		authz.New().Keys(), injectionrules.New().Keys(), ssrf.New().Keys(), sideeffect.New().Keys(),
		supply.New().Keys(), dbsecurity.New().Keys(), canaryleak.New().Keys(),
	} {
		for _, k := range keys {
			title := strings.TrimSuffix(strings.TrimSpace(k.Title), ".")
			if title == "" {
				continue
			}
			out[string(k.Key)] = ruleText{strings.ToUpper(title[:1]) + title[1:] + ".",
				"Open read_security_findings with find_tools to list these by family. " + readInTerminal}
		}
	}
	return out
}()

// textFor is the text for a rule, and whether this file knows it.
func textFor(rule string) (ruleText, bool) {
	if t, ok := ruleTexts[rule]; ok {
		return t, true
	}
	if t, ok := familyTexts[rule]; ok {
		return t, true
	}
	for _, r := range insights.AllRules() {
		if string(r) == rule {
			do := lintFixes[r]
			if do == "" {
				do = "Run 'af insights' in a terminal to read which statement."
			}
			return ruleText{strings.TrimSuffix(r.Title(), ".") + ".", do}, true
		}
	}
	if strings.HasPrefix(rule, "ui.") {
		return ruleText{"The check of your pages found a problem on this page. The rule names " +
			"its kind.",
			"Open the page and look for it. " + readInTerminal}, true
	}
	return unknownRule, false
}

// The names and places that may stand beside a sentence.
var (
	// branchPattern and commitPattern are a git branch and a commit.
	branchPattern     = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_./-]{0,99}$`)
	commitPattern     = regexp.MustCompile(`^[0-9a-f]{7,64}$`)
	migrationLocation = regexp.MustCompile(`^[A-Za-z0-9_./-]{1,200}(?::[0-9]+| statement [0-9]+)?$`)
	// routePattern is a route, with or without a method, or a file with a line.
	// It has no other space, no query and no @, so it is not a sentence and not
	// an address.
	routePattern = regexp.MustCompile(`^(?:(?:GET|POST|PUT|PATCH|DELETE|HEAD|OPTIONS) )?[A-Za-z0-9_./:{}\[\]-]{1,120}$`)
)

// checkedLevel is one of the three levels. Anything else is a failure, because
// it must not read as less.
func checkedLevel(l report.Level) report.Level {
	switch l {
	case report.LevelFail, report.LevelWarn, report.LevelIgnore:
		return l
	}
	return report.LevelFail
}

// checkedName repeats a name that looks like one. The redactor runs first,
// because a name can hold a secret.
func checkedName(s string) string {
	if s == "" {
		return ""
	}
	name, _ := safeIdentifier(resultRedactor.String(s))
	return name
}

// matching repeats a value that the pattern accepts, and nothing else.
func matching(p *regexp.Regexp, s string) string {
	if s = resultRedactor.String(s); p.MatchString(s) {
		return s
	}
	return ""
}

func checkFindingText(f report.Finding) ruleText {
	if f.Rule == gate.RuleMigrationNotChecked || f.Rule == gate.RuleRecordLoss || f.Rule == gate.RuleRecordRewrite {
		return ruleText(findingMigrationWords(f))
	}
	if f.FixLine != "" {
		if fix := cloudFix(f.Rule, f.FixLine); fix != "" {
			return ruleText{securityTitle(f.Rule, "cloud_setup"), fix}
		}
	}
	text, _ := textFor(f.Rule)
	return text
}

// placeOf is where a finding is. A route or a file is accepted only from the
// families whose place is one. For every other rule it has to be a name, or a list where
// the rule joins several places.
func placeOf(rule, where string) string {
	if rule == gate.RuleMigrationFailed {
		return matching(migrationLocation, where)
	}
	if rule == gate.RuleMigrationNotChecked {
		return matching(migrationFile, where)
	}
	if where == "" {
		return ""
	}
	where = resultRedactor.String(where)
	if strings.HasPrefix(rule, "ui.") || strings.HasPrefix(rule, "review.") ||
		strings.HasPrefix(rule, security.Prefix()) && !namesATable(rule) {
		if at := matching(routePattern, where); at != "" {
			return at
		}
	}
	at, _ := safeWhere(rule, where)
	return at
}

// gapTexts say what is missing for each kind of gap and what to do about it.
var gapTexts = map[string]ruleText{
	report.GapSkipped: {"The application was not checked. The summary says why.",
		readInTerminal},
	report.GapStopped: {"The app copy did not start, so nothing that needs it was checked: " +
		"tasks, data rules, pages and the security checks.",
		"Open read_service_logs or check_prerequisites with find_tools, fix the start, then check again."},
	report.GapUnfinished: {"A check started and did not finish.", "Check again. " + readInTerminal},
	report.GapNotCompared: {"Nobody knows whether this change made the problems on the pages, because they " +
		"were not looked for on the target branch.",
		"Look at each problem and decide whether this change made it. Checking again without a new " +
			"change gives the same answer. " + readInTerminal},
	report.GapNeverRan: {"A task listed under workflows in antifailure.yaml never ran.",
		"Look at the other entries for what stopped the run, then check again."},
	report.GapNoWorkflow: {"Nothing used the application, because antifailure.yaml lists no " +
		"tasks under workflows.",
		"Add a task under workflows in antifailure.yaml for what this change does."},
	report.GapWorkflow: {"This task ran and did not reach an answer, so what it covers is not " +
		"checked.",
		"Run 'af test --only' with its name in a terminal to see where it stopped."},
	report.GapFlaky: {"No task passed every time it was tried.", "Check again, and look for a race in the change."},
	report.GapCheck: {"This command under checks could not be run, so it says nothing about the change.",
		"Run the command in the checkout. Often a program is not installed, or Docker is not running."},
	report.GapInvariant: {"This data rule could not be checked, so nobody knows whether the " +
		"data is right.",
		"Run 'af invariants' in a terminal to read the database's message."},
	report.GapLoad: {"Behavior under load was not measured.", "Open run_load_test with find_tools."},
	report.GapExploration: {"The exploration that antifailure.yaml asks for did not finish.",
		"Open explore_for_friction with find_tools."},
	report.GapMasking: {"Nobody checked whether personal details in the copy are replaced.",
		"Open inspect_data_masking with find_tools and ask it to verify."},
	report.GapChaos: {"No failure was caused on purpose, so recovery from one was not checked.",
		"Open inject_declared_faults with find_tools."},
	report.GapFault: {"This planned failure did not finish, so recovery from it was not " +
		"checked.",
		"Open inject_declared_faults with find_tools."},
	report.GapFinding: {"A finding says that something could not be checked. The name is its rule.",
		"Read the finding with that rule."},
	report.GapOldRunner: {oldRunnerSays, oldRunnerNext},
	report.GapNote:      {"Another part of the check did not run.", readInTerminal},
}

// oldRunnerSays and oldRunnerNext are the words for a run that used a copy of the
// runner that did not come with this af.
const (
	oldRunnerSays = "The browser checks ran with the copy of the runner in ~/.antifailure/runner, and " +
		"it is not the one that came with this af. So the checks of this af did not run."
	oldRunnerNext = "Run 'af runner install' in a terminal, then check again."
)

// oldRunner says so in front of a summary when the notes of a run have it.
func oldRunner(notes []string) string {
	if slices.ContainsFunc(notes, func(n string) bool { return strings.HasPrefix(n, runnerpath.OldNote) }) {
		return oldRunnerSays + " " + oldRunnerNext + " "
	}
	return ""
}

// unknownGap is the text for a kind that is not in this file.
var unknownGap = ruleText{"A check that was meant to run has no answer.", readInTerminal}

// errorCause is an engine error for a caller, without the values that fill its
// message. Those can quote antifailure.yaml, a database or a command.
type errorCause struct {
	Code string `json:"code"`
	// Means and Next are the sentences of the error list, with their {places}
	// left open.
	Means string `json:"means"`
	Next  string `json:"next"`
	More  string `json:"more"`
}

func causeWithoutValues(err error) *errorCause {
	var coded *aferrors.Error
	if err == nil || !aferrors.As(err, &coded) {
		return nil
	}
	return &errorCause{
		Code: string(coded.Entry.Code), Means: coded.Entry.Message, Next: coded.Entry.NextStep, More: coded.DocsURL(),
	}
}

// sentences is the cause as text, for a stored fault, which keeps only that.
func (c *errorCause) sentences() string {
	if c == nil {
		return "The error has no code. " + readInTerminal
	}
	return fmt.Sprintf("%s: %s Next: %s The words in braces are left out here, because they can quote the project. "+
		"The same command in a terminal prints them. More: %s", c.Code, c.Means, c.Next, c.More)
}

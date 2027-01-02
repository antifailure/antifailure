package report

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/runnerpath"
)

var NoUsersTable = aferrors.Coded(aferrors.AFDB022).Error()

var VisitorLimit = NoUsersTable + " Nothing behind sign-in was checked. " +
	"Set auth.table to your users table or use 'login: none' for visitors."

func (r *Run) VisitorsOnly() {
	if !slices.Contains(r.Notes, VisitorLimit) {
		r.Notes = append(r.Notes, VisitorLimit)
	}
}

// Unfinished is one check that was meant to run and has no answer, from any part
// of the run that has no field of its own for that. Every entry keeps the report
// from saying ready to merge.
type Unfinished struct {
	// Check says what was meant to happen, in words a stranger can read.
	Check string `json:"check"`
	// Reason says why there is no answer, when that is known.
	Reason string `json:"reason,omitempty"`
}

// ComparisonNotMade is the Check of the problems on the pages that nobody looked for on
// the target branch. It has a kind of its own, because running the check again gives
// the same answer.
const ComparisonNotMade = "The problems were not looked for on the target branch"

// gap is one thing this run did not check. The first line of the report, the
// list of what could not be checked and the count of what was not are all read
// from gaps(), so they cannot disagree.
type gap struct {
	kind gapKind
	// n and the two phrases are this gap's share of the line of counts.
	n         int
	one, many string
	// line is the sentence that names it. finding is used instead when a finding
	// already says it. Both are empty when another part of the report does.
	line    string
	says    string
	finding *Finding
	// about is what this gap is about, as the run carries it, for Answer. line is
	// already escaped and cut, so nothing can be read back out of it.
	about []subject
}

// subject is one named thing with no answer, and the reason that was given.
type subject struct{ name, reason string }

type gapKind string

const (
	gapSkipped        gapKind = "skipped"
	gapStopped        gapKind = "stopped"
	gapUnfinished     gapKind = "unfinished"
	gapNotCompared    gapKind = "not compared"
	gapNeverRan       gapKind = "workflows never ran"
	gapNoWorkflow     gapKind = "no workflow"
	gapWorkflow       gapKind = "workflow"
	gapFlaky          gapKind = "only flaky"
	gapCheck          gapKind = "check"
	gapInvariant      gapKind = "invariant"
	gapLoad           gapKind = "load"
	gapExploration    gapKind = "exploration"
	gapMasking        gapKind = "masking"
	gapChaos          gapKind = "chaos"
	gapFault          gapKind = "fault"
	gapFinding        gapKind = "finding"
	gapNote           gapKind = "note"
	gapOldRunner      gapKind = "old runner"
	gapExpectedNote   gapKind = "expected note"
	gapExpectedChecks gapKind = "checksums off"
	gapRoutes         gapKind = "routes"
	gapAccess         gapKind = "access between users"
)

// gapRule says what one kind of gap does to the answer, and why.
type gapRule struct {
	// expected is a gap a healthy run has: the report may say ready to merge, and
	// still lists it. False is a check that was meant to run and did not.
	expected bool
	why      string
}

// gapRules sorts every kind. A kind that is not here is not expected, so a gap
// added without a decision keeps the report from saying ready to merge.
var gapRules = map[gapKind]gapRule{
	gapSkipped:     {why: "the whole run was refused, so nothing was checked"},
	gapStopped:     {why: "nothing that needs a running application was checked"},
	gapUnfinished:  {why: "the part that sent it says the check was meant to run"},
	gapNotCompared: {why: "nobody knows whether the change made the problems it names"},
	gapNeverRan:    {why: "the manifest asks for more workflows than came back"},
	gapNoWorkflow:  {why: "nothing used the application"},
	gapWorkflow:    {why: "the workflow started and never reached an answer"},
	gapFlaky:       {why: "no workflow gave the same answer twice"},
	gapCheck:       {why: "the command never started, so it says nothing"},
	gapInvariant:   {why: "nobody read the data"},
	gapLoad:        {why: "the manifest asks for load and none was measured"},
	gapExploration: {why: "the manifest asks for a goal that has no complete result"},
	gapMasking:     {why: "nobody knows whether real data is in the copy"},
	gapChaos:       {why: "the manifest asks for faults and none was injected"},
	gapFault:       {why: "a declared fault did not happen, so the recovery was not seen"},
	gapFinding:     {why: "the finding itself says that something could not be looked at"},
	gapOldRunner:   {why: "the checks of this af did not run, only the ones of the copy"},
	gapNote:        {why: "nobody has said that this note is expected, and a check that did not run is reported as a note"},

	gapExpectedNote: {expected: true, why: "expectedNotes says why, note by note"},
	gapExpectedChecks: {expected: true, why: "a setting of the project's own database, the same on every run: " +
		"the recovery was checked, and a torn page is the one thing it could not have shown"},
	gapRoutes: {expected: true, why: "no run opens every route, and policy.coverage is where a project sets the share it wants"},
	gapAccess: {expected: true, why: "a visitor run can finish without accounts or a private record to try"},
}

func (g gap) expected() bool { return gapRules[g.kind].expected }

// expectedNotes are the notes a healthy run carries. Each is matched from its
// first word, because a note can end in an error's own text and that text must
// not be able to excuse it. Anything not here is a check that did not run.
var expectedNotes = []struct {
	starts *regexp.Regexp
	why    string
}{
	{regexp.MustCompile(`^Cloud setup files that could not be read: `), "no check reads these formats, and the note names the files"},
	{regexp.MustCompile(`^\d+ kinds? of address (was|were) opened as another user`), "the access between users was tested, and this says how far"},
	{regexp.MustCompile(`^access between users was not tested without setup: `), "the objects the project named were opened, and this is about the check that needs no setup"},
	{regexp.MustCompile(`^no baseline, so query counts are not compared`), "the note says why there was nothing to compare with"},
	{regexp.MustCompile(`^both versions ran with the settings of this change, so the query counts do not show `), "the counts were compared, and this says what they cannot show"},
	{regexp.MustCompile(`^\d+ statements? this run shows could not be compared: `), "the saved baseline is too old or too short to hold them"},
	{regexp.MustCompile(`^\d+ statements? reported as new may have run before`), "the comparison ran, and this says how sure it is"},
	{regexp.MustCompile(`^The pages were not compared with the version before this change\. (This change and the base branch are the same commit|The version before this change would have run with other settings)`), "the two copies cannot show what the change did, and this says why"},
	{regexp.MustCompile(`^Pages compared with the version before this change(, over the same data)?: \d`), "the pages were compared, and this says how many"},
	{regexp.MustCompile(`^the base and this change are the same commit`), "a commit has no difference from itself"},
	{regexp.MustCompile(`^every lock timing here was measured against this branch's own row counts`), "the locks were measured, and this says how far the number goes"},
	{regexp.MustCompile(`^the locks held on \S+ for \S+ could not be put against production's row count`), "the lock was measured, and this says how far the number goes"},
	{regexp.MustCompile(`^\d+ old migrations? (was|were) left out: `), "the base branch ships them, and the ones the change adds were tested"},
	{regexp.MustCompile(`^every migration counts as new on this empty copy, because the base branch could not be read: `), "every migration was tested, and this says why the old ones are among them"},
	{regexp.MustCompile(`^pg_locks was not read for up to \S+ at a time, so a lock may `), "the gate keeps this note only for a time shorter than the project's limit for a lock, so no lock over it fits in there unseen"},
	{regexp.MustCompile(`^production stops a statement after \S+, and only schema changes could be timed one by one\. `), "the schema changes were compared with the limit, and this says how long the rest took"},
	{regexp.MustCompile(`^no lock was seen in \d+ reads? of pg_locks while `), "the migrations were rehearsed with the project's own command, and a short lock in it cannot be seen"},
	{regexp.MustCompile(`^no ledger table was found on the branch under `), "every migration was rehearsed, including the ones already applied"},
	{regexp.MustCompile(`^what undoes a migration was not run, because a deploy does not run it either$`), "the way to production was tested, and nobody undoes a migration on it"},
	{regexp.MustCompile(`^The number of pending files was unknown\.$`), "the project's migration command does not give a file count"},
	{regexp.MustCompile(`^Without SQL migration files, we could not count pending files, check for edits to applied files or check the SQL before it ran\.$`), "the command ran, but there were no files to read first"},
	{regexp.MustCompile(`^(Rails migrations are Ruby|Django migrations are Python|Alembic revisions are Python|Knex migrations are JavaScript)`), "the migrations were rehearsed with the project's own command"},
	{regexp.MustCompile(`^the previous release was not run on the migrated database: (these migrations only add|the previous release already has) `), "nothing in the change can break it"},
	{regexp.MustCompile(`^the previous release was not run on the migrated database: this change adds nothing that could break the previous release$`), "the command made no new narrowing change"},
	{regexp.MustCompile(`^the previous release works on the migrated database, and these workflows gave no answer there: `), "at least one workflow proved it, and this names the others"},
	{regexp.MustCompile(`^The previous release passed the rolling deploy check\.`), "the note names the statement that led to the check"},
	{regexp.MustCompile(`^Only pages without sign-in were checked on the previous release\.`), "the note says which pages were checked"},
	{regexp.MustCompile(`^turned off in the manifest: `), "the project turned the check off"},
	{regexp.MustCompile(`^the database checks did not run, because insights\.enabled is false`), "the project turned the checks off"},
	{regexp.MustCompile(`^the plan diff had nothing to compare: migration rehearsal is off`), "the project turned the rehearsal off"},
	{regexp.MustCompile(`^No migrations were found and this change touches none, `), "there is no migration to test, and a changed one is a finding of its own"},
	{regexp.MustCompile(`^the migrations were not rehearsed, because --no-rehearsal was given`), "the person who started the run turned it off"},
	{regexp.MustCompile(`^read by the code review with the \d+ lines around each added line, because the file is large: `), "the model was shown every added line, and the line names the file"},
	{regexp.MustCompile(`^not read by the code review, because the name says test: `), "a test is not what a customer runs, and the line names it"},
	{regexp.MustCompile(`^not read by the code review, because the change is large and source in a folder of tests or documents comes last: `), "the application's own code was read, and the line names the rest"},
	{regexp.MustCompile(`^not read by the code review; the project accepts that for this file: `), "change.rules on the base branch names the file by its exact path"},
	{regexp.MustCompile(`^the code review asked the model in \d+ parts, each a call of its own, because the change is large$`), "it says what the review cost, and a part without an answer has its own line"},
	{regexp.MustCompile(`^not read, because change\.rules on the base branch accepts it as it comes: `), "the project takes it as it comes"},
	{regexp.MustCompile(`^links to files that the checks read when they change: `), "what each leads to is read by itself, and the line names both"},
	{regexp.MustCompile(`^code review skipped: no model key configured`), "the project has not set the review up"},
	{regexp.MustCompile(`^the code reviewer's model returned findings that were left out: \d+ sat on a line the change did not add$`), "the review ran, and only findings on lines the change did not add were left out"},
	{regexp.MustCompile(`^the \S+ security family was not run: this edition does not license `), "the check is not part of this edition"},
	{regexp.MustCompile(`^Interface(?: of \S+)?: \d+ screens, `), "the inspection finished, and this is its size"},
	{regexp.MustCompile(`^Interface(?: of \S+)?: still loading after \d+ seconds, so not measured: `), "the page was opened, and this says which of its looks were not read"},
	// Only of the first service. Another one is opened because its code has pages, so
	// an answer that is no page means that nobody saw them.
	{regexp.MustCompile(`^Interface: .* rather than a page, so there is no interface to inspect\.$`), "the application has no pages"},
	{regexp.MustCompile(`^The pages of \S+ were not opened: the change does not reach it\.$`), "every changed file is known to belong elsewhere"},
	{regexp.MustCompile(`^The pages of \S+ were not opened: every changed file belongs elsewhere or is in no image\.$`), "every Dockerfile was read in full, and none holds the rest"},
	{regexp.MustCompile(`^The pages of \S+ were not opened: no page of it could be listed, and its address answers with data\.$`), "the service is an API, as its own answer says"},
	{regexp.MustCompile(`^The pages of \S+ were not opened: no page of it was found in the code\.$`), "the service is an API, as far as its code says"},
	{regexp.MustCompile(`^personalities: \d+ built in used`), "it describes how the workflows were driven"},
	{regexp.MustCompile(`^Pages not measured, because (too little time was left \([0-9]+ seconds, [0-9]+ needed\)|this run includes faults, which only hit the new copy|no safe read-only page was available|the page sent us elsewhere|this system cannot capture workflow sessions|the page refused access|the time ran out|the app set a rate limit|no complete readings were available)(?:\. Requests sent: [0-9]+)?(?:\. Pages left out: [0-9]+)?\.$`), "the optional sample needs a page, a session and time"},
	{regexp.MustCompile(`^load ran at the same time as the agents, `), "both were measured, and this says how they affect each other"},
	{regexp.MustCompile(`^a model invented \d+ responses outside any workflow's run`), "no answer in this report depends on them"},
	{regexp.MustCompile(`^the run's recordings stayed on this machine`), "a recording is not a check"},
	{regexp.MustCompile(`^the \S+ for \S+ was not uploaded: `), "a recording is not a check"},
	{regexp.MustCompile(`^the remaining recordings were not sent, `), "a recording is not a check"},
	{regexp.MustCompile(`^these services run a published image, and nothing here says that this repository makes it: `), "nothing ties the image to this repository"},
	{regexp.MustCompile(`^uploaded \d+ recording\(s\) for \d+ workflow\(s\), `), "the recordings arrived, and nothing is missing"},
	{regexp.MustCompile(`^there is no more room for recordings of workflows that passed, so \d+ of \d+ stayed on the machine that ran this: `), "a recording is not a check"},
	{regexp.MustCompile(`^the storage for recordings is full, so \d+ of \d+ stayed on the machine that ran this: `), "a recording is not a check"},
	{regexp.MustCompile(`^the run's recordings were not uploaded: `), "a recording is not a check"},
	{regexp.MustCompile(`^\d+ values? that looks? like (?:a secret|secrets) (?:was|were) hidden from the code reviewer's model, at `), "the review ran, and this says which lines it saw only in part"},
	{regexp.MustCompile(`^\d+ lines? of .* (?:was|were) hidden as a key and (?:was|were) not reviewed$`), "only lines of a key were hidden, and there is no code in them to review"},
	{regexp.MustCompile(`^the value of \S+ could not be looked up, so it was not known when secrets were hidden from the code reviewer's model$`), "the review ran, and whoever needs the value says that it is missing"},
	{regexp.MustCompile(`^the value of \S+ is too short to be looked for, so it may not have been hidden from the code reviewer's model$`), "the review ran, and this says which value it may have seen"},
	{regexp.MustCompile(`^of a very large changed file at most the new lines were searched for secrets, `), "this names the file, and the lines of it that were given to the model were searched"},
	{regexp.MustCompile(`^files made to hold secrets are not shown to the code reviewer's model, `), "such a file has nothing to review, and the search for leaked keys reads it"},
	{regexp.MustCompile(`^the names in .* were hidden from the model that made up answers, `), "it says what a made up answer was made without, and that answer proves nothing anyway"},
	{regexp.MustCompile(`^Not looked at, which policy\.unevaluated accepts\. `), "the project has said that it accepts this"},
	{regexp.MustCompile(`^Nothing watched the services for crashes after the security checks`), "what comes next stops services on purpose"},
	{regexp.MustCompile(`^The \S+ service ended with exit code 0 after `), "it was looked at, and it may be what the service is for"},
	{regexp.MustCompile(`^the drafted manifest assumed `), "it says what the draft chose"},
	{regexp.MustCompile(`^drafted checks, no environment will be brought up`), "the project has checks and no services"},
	{regexp.MustCompile(`^Known vulnerabilities: `), "the search finished, and this says what was accepted and which lockfiles it never reads"},
	{regexp.MustCompile(`^Antifailure has no supply chain rules for these files yet: `), "the check has rules for npm and Python files, and says which other ones the change touches"},
	{regexp.MustCompile(`^Keys marked as made up for a test: \d+, at `), "the files were searched, and these keys were already marked"},
	{regexp.MustCompile(`^Git LFS pointers read: \d+\. `), "the files they stand for are not in git"},
	{regexp.MustCompile(`^the (database|MySQL server|ClickHouse server) \S+ was started by an older af, (with a password that is public|without a limit on the kinds of table)\. `), "every check ran, and this says how to close the database"},
	{regexp.MustCompile(`^the side-effect base environment is still up`), "the comparison ran, and something was left behind"},
	{regexp.MustCompile(`^emptied: `), "the sessions are gone, and this is how many there were"},
	{regexp.MustCompile(`^removed with those sessions: `), "the project's own foreign key says so"},
	{regexp.MustCompile(`^kept without the reference to a session: `), "the rows are there, and the sessions are gone"},
	{regexp.MustCompile(`^tokens cleared: `), "the tokens are gone, and this is how many there were"},
	{regexp.MustCompile(`^emptied only after your services had started: `), "the sessions are gone, and this says when"},
	{regexp.MustCompile(`^not emptied: .*, because auth\.keep_sessions keeps it$`), "the project keeps the table"},
	{regexp.MustCompile(`^not emptied: .* may hold real people's sessions`), "the tables were read, and only the project knows what is in these"},
	{regexp.MustCompile(`^not recorded: what was emptied when the masked copy was made`), "the database of the app copy was emptied all the same"},
	{regexp.MustCompile(`^not cleared: `), "the columns were read, and only the project knows what is in these"},
	{regexp.MustCompile(`^no such table in this copy: .*, named in auth\.sessions`), "the database was asked, and only the project knows what the name was for"},
	{regexp.MustCompile(`^a migration renamed or removed .*, which auth\.sessions names`), "the table was emptied before the migration ran"},
}

// namesFiles opens the lines that name files no check has read. They are printed
// whole, because one that holds nothing back must show every name. change.NamesNote
// says how many there can be.
var namesFiles = regexp.MustCompile(`^(\d+ files are more than this report can name, so this is not a clean bill: )?` +
	`(not read by the code review, because |not read, because change\.rules |links to files that the checks read |of a very large changed file at most |the code reviewer was not (shown every line that the change takes away|told of every file))`)

// Alternative views are optional, not tasks the project asked to run.
const AlternativeViewLimit = "Skipped alternative views. They need a local copy without a source database or extra stores. Outside calls must be blocked or mocked."

// HoldsBack reports that a run with this note is not called ready to merge.
func HoldsBack(note string) bool { return !gapRules[noteKind(note)].expected }

func noteKind(note string) gapKind {
	note = plainNote(note)
	if note == AlternativeViewLimit {
		return gapExpectedNote
	}
	if note == VisitorLimit {
		return gapAccess
	}
	if strings.HasPrefix(note, runnerpath.OldNote) {
		return gapOldRunner
	}
	for _, e := range expectedNotes {
		if e.starts.MatchString(note) {
			return gapExpectedNote
		}
	}
	return gapNote
}

// interfaceNote opens the notes that reach this package already written with
// AsText, because they quote the names of pages. There is one for each web service.
var interfaceNote = regexp.MustCompile(`^Interface(?: of \S+)?: `)

var undoText = strings.NewReplacer(
	"&amp;", "&", "&lt;", "<", "&gt;", ">", `\\`, `\`, `\*`, "*", `\_`, "_",
	`\[`, "[", `\]`, "]", `\~`, "~", `\|`, "|", `\#`, "#", "@\u200b", "@",
)

// plainNote is a note on one line, without the escaping it may have arrived with.
func plainNote(note string) string {
	if interfaceNote.MatchString(note) {
		note = undoText.Replace(note)
	}
	return strings.Join(strings.Fields(note), " ")
}

// prose is a sentence that may quote an error, a page or a file in the change,
// written as text.
func prose(s string) string { return AsText(flatten(s)) }

// proseWithCode is prose that keeps its code spans. Words inside a closed span
// are never markup, and words outside one are written as text. With a backtick
// left over there is no telling which is which, so all of it is text. Two
// backticks together are the same: they open a span that one backtick does not
// close, so counting single ones would take markup for code.
func proseWithCode(s string) string {
	if strings.Contains(s, "``") {
		return prose(s)
	}
	parts := strings.Split(flatten(s), "`")
	if len(parts)%2 == 0 {
		return prose(s)
	}
	for i := range parts {
		if i%2 == 0 {
			parts[i] = AsText(parts[i])
		}
	}
	return strings.Join(parts, "`")
}

// notLookedWords end the name of a rule that means nobody looked.
var notLookedWords = []string{
	"not_checked", "unchecked", "unverified", "unevaluated", "unavailable",
	"unreadable", "unmeasured", "not_run", "incomplete", "inconclusive",
}

// couldNotLook reports whether a finding means that nobody looked, and not that
// somebody looked and it was wrong. A new check says so with NotChecked, or with
// the last words of its rule. The rules named here are the older ones whose
// names do neither, and gate.ChaosUnverified lists the same ones.
func couldNotLook(f Finding) bool {
	switch f.Rule {
	case "chaos.recovery.no_crash", "chaos.recovery.no_replay",
		"chaos.integrity.checksums_off", "chaos.durability.inconsistent_ledger",
		"chaos.invariant.already_violated",
		"chaos.fault.refused", "chaos.fault.unsafe", "chaos.fault.not_undone":
		return true
	}
	// The kinds under ui. are named after the defect. ui.code_not_checked is a
	// form that accepts a wrong code, which is a finding about the application.
	if strings.HasPrefix(f.Rule, "ui.") {
		return f.NotChecked || f.Rule == "ui.unverified"
	}
	return f.NotChecked || slices.ContainsFunc(notLookedWords, func(word string) bool {
		rest, ok := strings.CutSuffix(f.Rule, word)
		return ok && (rest == "" || strings.HasSuffix(rest, "_") || strings.HasSuffix(rest, "."))
	})
}

// because is a gap with a reason and no name.
func because(why string) []subject { return []subject{{reason: why}} }

// gaps is everything this run did not check, of both kinds.
func (r Run) gaps() []gap {
	var out []gap
	add := func(kind gapKind, n int, one, many, line string, about ...subject) {
		if n > 0 {
			out = append(out, gap{kind: kind, n: n, one: one, many: many, line: line, about: about})
		}
	}
	reason := func(line, why string) string {
		if why == "" {
			return line
		}
		return line + " " + prose(why)
	}

	// These two are printed whole, above the list.
	if r.Skipped != "" {
		out = append(out, gap{kind: gapSkipped, one: "everything, because this run was refused before it started", about: because(r.Skipped)})
	}
	if r.Stopped != "" {
		out = append(out, gap{kind: gapStopped, one: "everything that needs your app running", about: because(r.Stopped)})
	}
	for _, u := range r.Unfinished {
		line := prose(u.Check)
		if u.Reason != "" {
			line += ": " + prose(u.Reason)
		}
		if u.Check == ComparisonNotMade {
			add(gapNotCompared, 1, "the comparison with the target branch", "", line, subject{reason: u.Reason})
			continue
		}
		add(gapUnfinished, 1, "check that did not finish", "checks that did not finish", line, subject{u.Check, u.Reason})
	}

	for _, c := range r.PageChanges {
		// The line of these stands above, with the questions.
		switch c.Kind {
		case PageAlmostEmpty:
			add(gapUnfinished, 1, "page that is almost empty now", "pages that are almost empty now", "", subject{name: "A page that is almost empty with this change"})
		case PageListEmpty:
			add(gapUnfinished, 1, "list that is empty now", "lists that are empty now", "", subject{name: "A list that is empty with this change"})
		}
	}

	missing := r.Declared - len(r.Workflows)
	line := plural(missing, "task", "tasks") + " in antifailure.yaml never ran."
	if r.Stopped != "" || r.Skipped != "" {
		line = ""
	}
	add(gapNeverRan, missing, "task that never ran", "tasks that never ran", line)
	if r.Declared == 0 && len(r.Workflows)+len(r.Checks) == 0 && !r.checksStandIn() && r.Stopped == "" && r.Skipped == "" {
		out = append(out, gap{kind: gapNoWorkflow, one: "your app, because no task ran", line: "No task ran, because antifailure.yaml has none."})
	}
	out = append(out, r.unfinishedWorkflows()...)
	if n := len(r.workflowsWith(VerdictFlaky)); n > 0 {
		g := gap{kind: gapFlaky, one: "whether any task passes every time", line: "No task passed every time it was tried."}
		if len(r.workflowsWith(VerdictPass)) > 0 {
			// Beside one that passed this said ready to merge, and the check on the
			// same pull request said no. Nobody knows which of its tries is right.
			g.one = "whether " + plural(n, "task passes", "tasks pass") + " every time"
			g.line = plural(n, "task", "tasks") + " passed on one try and failed on another."
		}
		out = append(out, g)
	}

	// A check has two answers. Any other word is no answer.
	for _, c := range r.Checks {
		if c.missingDeliveryEvidence() {
			says := "Required delivery evidence was unavailable from the project-written sink."
			if c.DirectOutbox {
				says = "The configured PostgreSQL delivery check could not verify delivery."
			}
			out = append(out, gap{kind: gapCheck, n: 1, one: "check missing delivery evidence", many: "checks missing delivery evidence", says: says, line: reason(fmt.Sprintf("Check %s lacked required delivery evidence.", codeSpan(c.Name)), c.Detail), about: []subject{{c.Name, c.Detail}}})
			continue
		}
		if v := read(c.Verdict); v != VerdictPass && v != VerdictFail {
			add(gapCheck, 1, "check that could not be run", "checks that could not be run",
				reason(fmt.Sprintf("Check %s could not be run.", codeSpan(c.Name)), c.Detail), subject{c.Name, c.Detail})
		}
	}
	for _, i := range r.Invariants {
		if i.Error != "" {
			add(gapInvariant, 1, "data rule that could not be checked", "data rules that could not be checked",
				fmt.Sprintf("Data rule %s could not be checked%s: %s The policy.unevaluated setting in antifailure.yaml decides whether this fails the check.",
					codeSpan(i.Name), checksNote(i), prose(i.Error)), subject{i.Name, i.Error})
		}
	}
	const underLoad = "how your app behaves under load"
	if l := r.Load; l != nil && l.Unavailable != "" {
		out = append(out, gap{kind: gapLoad, one: underLoad, line: "The load test gave no clear answer: " + prose(l.Unavailable), about: because(l.Unavailable)})
	} else if l != nil && l.Sent == 0 {
		out = append(out, gap{kind: gapLoad, one: underLoad, line: "Load sent no requests, so it measured nothing."})
	}
	if r.Exploration.Incomplete() {
		line := r.Exploration.unfinished()
		if r.Stopped != "" {
			line = ""
		}
		out = append(out, gap{kind: gapExploration, one: "all of the exploration", line: line, about: because(r.Exploration.Unavailable)})
	}
	if v := r.Verification; v != nil && v.Unavailable != "" {
		out = append(out, gap{kind: gapMasking, one: "whether personal data was replaced",
			line: "The app copy's database was not scanned for personal data: " + prose(v.Unavailable), about: because(v.Unavailable)})
	}

	findings := append(r.findingsAt(LevelFail, true), r.findingsAt(LevelWarn, true)...)
	if c := r.Chaos; c != nil {
		if c.Skipped != "" {
			out = append(out, gap{kind: gapChaos, one: "recovery from a fault", line: "No fault was injected: " + prose(c.Skipped), about: because(c.Skipped)})
		}
		for _, f := range c.Faults {
			told := slices.ContainsFunc(findings, func(x Finding) bool { return x.Where == f.Name })
			if (f.Injected && f.Error == "") || told {
				continue
			}
			add(gapFault, 1, "fault that did not finish", "faults that did not finish",
				reason(fmt.Sprintf("Fault %s did not finish.", codeSpan(f.Name)), f.Error), subject{f.Name, f.Error})
		}
	}
	for _, f := range findings {
		// These two count things that are already in the list, one by one.
		repeats := (f.Rule == "unevaluated" || f.Rule == "workflows_unverified") &&
			slices.ContainsFunc(out, func(g gap) bool { return !g.expected() && g.one != "" })
		g := gap{kind: gapFinding, finding: &f, about: []subject{{f.Rule, strings.TrimSpace(f.Title + " " + f.Detail)}}}
		// A project that set the rule to fail has said that it is not normal.
		if f.Rule == "chaos.integrity.checksums_off" && f.Level == LevelWarn {
			// Counted with the warnings, where it is listed.
			g.kind = gapExpectedChecks
		} else if !repeats {
			g.n, g.one, g.many = 1, "finding that says something could not be checked", "findings that say something could not be checked"
		}
		out = append(out, g)
	}

	if c := r.Coverage; c != nil && c.Total > c.Exercised {
		out = append(out, gap{kind: gapRoutes, one: fmt.Sprintf("%d of %d routes were not opened", c.Total-c.Exercised, c.Total)})
	}
	blockedUser := slices.ContainsFunc(r.Workflows, func(w Workflow) bool {
		return w.Verdict == VerdictBlocked && w.Detail == NoUsersTable
	})
	if a := r.AccessNotTested; a != nil && r.Stopped == "" && r.Skipped == "" && !blockedUser && !slices.Contains(r.Notes, VisitorLimit) {
		out = append(out, gap{kind: gapAccess, one: "access between users was not tested", line: a.line(r.Drafted)})
	}
	for _, note := range r.allNotes() {
		kind, line := noteKind(note), prose(plainNote(note))
		if namesFiles.MatchString(note) {
			line = AsText(plainNote(note))
		}
		switch kind {
		case gapAccess:
			if !blockedUser {
				out = append(out, gap{kind: gapAccess, one: "access between users was not tested", line: line})
			}
		case gapNote:
			add(kind, 1, "other check that did not run", "other checks that did not run", line, subject{reason: note})
		case gapOldRunner:
			out = append(out, gap{kind: kind, one: "the browser checks of this af, because another runner was used", line: line, about: because(note)})
		default:
			add(kind, 1, "normal limit", "normal limits", line)
		}
	}
	return out
}

// allNotes is every note the run carries, once. The database checks hand the same
// sentence to the migration and to the statistics.
func (r Run) allNotes() []string {
	all := slices.Clone(r.Notes)
	if r.Migration != nil {
		all = append(all, r.Migration.Notes...)
	}
	if r.Insights != nil {
		all = append(all, r.Insights.Missing...)
	}
	var out []string
	for _, n := range all {
		if strings.TrimSpace(n) != "" && !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// unfinishedWorkflows names the workflows with no answer, one line for each
// reason. A sign in page that did not load stops every workflow behind it for
// the same reason, and nineteen copies of one sentence hide the other one.
func (r Run) unfinishedWorkflows() []gap {
	type reason struct{ said, detail string }
	names := map[reason][]string{}
	about := map[reason][]subject{}
	var order []reason
	for _, w := range r.Workflows {
		var said string
		switch read(w.Verdict) {
		case VerdictBlocked:
			said = "did not finish"
		case VerdictUnverified:
			said = "ran and proved nothing either way"
		default:
			continue
		}
		detail := w.Detail
		if detail == NoUsersTable && w.Verdict == VerdictBlocked {
			detail = VisitorLimit
		}
		k := reason{said, detail}
		if _, seen := names[k]; !seen {
			order = append(order, k)
		}
		names[k] = append(names[k], codeSpan(w.Name))
		about[k] = append(about[k], subject{w.Name, w.Detail})
	}
	out := make([]gap, 0, len(order))
	for _, k := range order {
		var line string
		n := len(names[k])
		switch {
		case n == 1:
			line = "Task " + names[k][0]
		case n <= 3:
			line = "Tasks " + andList(names[k])
		default:
			line = fmt.Sprintf("%d tasks, named in the table below,", n)
		}
		line += " " + k.said
		if k.detail != "" {
			line += ": " + prose(k.detail)
		} else {
			line += "."
		}
		out = append(out, gap{kind: gapWorkflow, n: n, line: line, about: about[k],
			one: "task that did not reach an answer", many: "tasks that did not reach an answer"})
	}
	return out
}

// DialogFinding keeps a passing task from hiding another that needed an
// answer to a browser question. The question itself may contain private data.
func (r Run) DialogFinding(p Policy) *Finding {
	if p.Unevaluated == LevelIgnore {
		return nil
	}
	var first string
	count := 0
	for _, w := range r.Workflows {
		if w.Verdict == VerdictBlocked && w.Cause == "dialog-blocked" {
			if count == 0 {
				first = w.Name
			}
			count++
		}
	}
	if count == 0 {
		return nil
	}
	return &Finding{
		Rule: "unevaluated", Level: p.Unevaluated, Where: first, Count: count,
		Title:  "A browser dialog stopped a task.",
		Detail: "The runner dismissed a question on the last step and could not verify the result.",
		Fix:    "Give the task a path that does not need a browser dialog, or set policy.unevaluated to warn to accept the gap.",
	}
}

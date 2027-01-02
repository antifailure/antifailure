package report

import (
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/coverage"
)

// A docs base appears in both a quoted HTML attribute and a Markdown link.
var docsAddress = regexp.MustCompile(`^https?://[A-Za-z0-9.-]+(:[0-9]+)?(/[A-Za-z0-9._~/-]*)?$`)

// Markdown renders the comment.
//
// The order is the reader's: may this merge, what is wrong and how to see it
// again, one line saying what was and was not checked, and one folded section
// with everything else. Nothing above the fold is a route list or a passing
// workflow. It used to put nineteen passed workflows and fifteen unvisited
// routes in front of the first server error.
//
// Other programs read this text too. A workflow row starts a line and keeps its
// three cells, and a finding keeps its rule and its place on one line, because
// tools/dogfood reads both. A trace keeps a line to itself, because the control
// plane rewrites that line. TestTheReadersOfThisReportStillFindWhatTheyRead
// holds them.
func (r Run) Markdown() string {
	docs := r.DocsBase
	if !docsAddress.MatchString(docs) {
		docs = "https://antifailure.dev/docs"
	}
	answer := r.readiness()
	var b strings.Builder

	fmt.Fprintf(&b, "### Antifailure: %s\n\n%s\n\n", r.heading(answer), r.because(answer)+r.toRead())

	if r.Skipped != "" {
		fmt.Fprintf(&b, "**This check did not run.** %s\n\n", proseWithCode(r.Skipped))
	}
	// Before the problems, because every line under them is about a
	// configuration nobody wrote, or about a database with no rows in it.
	if r.Drafted {
		b.WriteString(DraftedSentence + "\n\n")
	}
	if r.EmptySource {
		b.WriteString(EmptySourceSentence + "\n\n")
	}
	if r.OldDatabase != "" {
		b.WriteString("**The database was not new.** " + prose(r.OldDatabase) + "\n\n")
	}

	b.WriteString(r.appAndDatabase())
	b.WriteString(r.questionSection())
	b.WriteString(r.askSection())
	b.WriteString(r.problemSection())
	b.WriteString(r.fixedSection())
	b.WriteString(r.gapSection(answer))
	b.WriteString(r.tally() + "\n\n")
	b.WriteString(r.restSection(docs))

	fmt.Fprintf(&b, "<sub>%s", prose(r.Branch))
	if r.Commit != "" {
		fmt.Fprintf(&b, " at %s", codeSpan(short(r.Commit)))
	}
	if r.Duration != "" {
		fmt.Fprintf(&b, " in %s", prose(r.Duration))
	}
	if r.Golden != "" {
		fmt.Fprintf(&b, ", from database copy %s", codeSpan(r.Golden))
	}
	fmt.Fprintf(&b, ". <a href=\"%s\">Docs</a></sub>\n", docs)
	return b.String()
}

// A task and a rule belong to the same run, not necessarily to each
// other. The database is read after all the tasks have finished.
func (r Run) appAndDatabase() string {
	tasks, rules := max(r.Declared, len(r.Workflows)), max(r.DeclaredRules, len(r.Invariants)+r.EffectsPassed+r.EffectsFailed+r.EffectsUnknown)
	if rules == 0 || tasks == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("| Checked | Passed | Failed | No clear answer |\n| --- | --- | --- | --- |\n")
	row := func(label string, total, passed, failed int) {
		fmt.Fprintf(&b, "| %s | %d | %d | %d |\n", label, passed, failed, total-passed-failed)
	}
	row("App", tasks, len(r.workflowsWith(VerdictPass)), len(r.workflowsWith(VerdictFail)))
	row("Database", rules, r.invariantsHeld()+r.EffectsPassed, r.InvariantsViolated()+r.EffectsFailed)
	b.WriteString("\n")
	return b.String()
}

// askSection is what changed so much that somebody should say whether it was meant. It
// is directly under the answer, because the answer can be "ready".
func (r Run) askSection() string {
	var differs, alone strings.Builder
	for _, f := range r.asked() {
		if !f.Uncompared {
			differs.WriteString(findingBlock(f, "", r.sinceFinding(f)))
		}
	}
	uncompared := r.askedUncompared()
	for _, f := range uncompared[:min(mostQuestions, len(uncompared))] {
		alone.WriteString(findingBlock(f, "", r.sinceFinding(f)))
	}
	if n := len(uncompared) - mostQuestions; n > 0 {
		fmt.Fprintf(&alone, "And %d more, listed below.\n\n", n)
	}
	var out string
	if differs.Len() > 0 {
		out = "**Different from the base branch. Did you mean to?**\n\n" + differs.String()
	}
	if alone.Len() > 0 {
		out += "**Look at this before you merge**\n\n" + alone.String()
	}
	return out
}

// moreAsked are the rest of them, under the fold.
func (r Run) moreAsked() string {
	uncompared := r.askedUncompared()
	if len(uncompared) <= mostQuestions {
		return ""
	}
	var b strings.Builder
	b.WriteString("**More to look at before you merge**\n\n")
	for _, f := range uncompared[mostQuestions:] {
		b.WriteString(findingBlock(f, "", r.sinceFinding(f)))
	}
	return b.String()
}

func (r Run) askedUncompared() []Finding {
	return slices.DeleteFunc(r.asked(), func(f Finding) bool { return !f.Uncompared })
}

func (r Run) asked() []Finding {
	return slices.DeleteFunc(r.findingsAt(LevelWarn, false), func(f Finding) bool { return !f.Ask })
}

// watchLink is an address that stays a link: nothing in it can end the link and
// begin something else in the comment.
var watchLink = regexp.MustCompile(`^https?://[A-Za-z0-9.-]+(?::[0-9]+)?/[A-Za-z0-9/._~%?&=#-]*$`)

// problemSection is everything that stops the merge: what a person would see,
// and how to see it again.
func (r Run) problemSection() string {
	var b strings.Builder
	for _, w := range r.workflowsWith(VerdictFail) {
		fmt.Fprintf(&b, "**Task %s failed.**%s", codeSpan(w.Name), r.sinceCheck(historyWorkflow, w.Name))
		if w.Detail != "" {
			b.WriteString(" " + prose(w.Detail))
		}
		b.WriteString("\n\n")
		if len(w.Steps) > 0 {
			b.WriteString(stepList(w, true))
		} else {
			fmt.Fprintf(&b, "- See it again: %s\n", r.rerun())
		}
		if watchLink.MatchString(w.Watch) {
			fmt.Fprintf(&b, "\n[Watch it happen](%s)\n", w.Watch)
		}
		b.WriteString(traceLine(w.Trace))
		b.WriteString("\n")
	}
	for _, i := range r.Invariants {
		if i.Violated() {
			b.WriteString(r.violated(i, r.sinceCheck(historyInvariant, i.Name)))
			fmt.Fprintf(&b, "- See it again: %s\n\n", r.rerun())
		}
	}
	for _, f := range r.findingsAt(LevelFail, false) {
		again := r.rerun()
		ownOutput := f.Rule == ruleCheckFailed && r.checksWith(VerdictFail) > 0
		if ownOutput {
			again = "run the command below."
		}
		b.WriteString(findingBlock(f, again, r.sinceFinding(f)))
		if ownOutput {
			b.WriteString(r.checkOutput(VerdictFail))
		}
	}
	return b.String()
}

// ruleCheckFailed is the rule a failing plain command is reported under.
const ruleCheckFailed = "check_failed"

// rerun is how to see a problem again when nothing more exact is known.
func (r Run) rerun() string {
	cmd := "`af ci`"
	if r.ReplayCommand != "" {
		cmd = codeSpan(r.ReplayCommand)
	}
	if r.Commit == "" {
		return "run " + cmd + "."
	}
	return fmt.Sprintf("check out %s and run %s.", codeSpan(short(r.Commit)), cmd)
}

// gapSection is what was not looked at, kept apart from what failed so the two
// cannot be read as one.
func (r Run) gapSection(answer readiness) string {
	var b strings.Builder
	if r.Stopped != "" {
		// Fenced past any fence of its own, as a check's output is.
		body := tail(r.Stopped, 3000)
		fence := strings.Repeat("`", max(3, longestBacktickRun(body)+1))
		fmt.Fprintf(&b, "**The app copy did not start.**\n\n%s\n%s\n%s\n\n", fence, body, fence)
	}
	var lines, findings strings.Builder
	for _, g := range r.openGaps() {
		if g.expected() {
			continue
		}
		if g.finding != nil {
			findings.WriteString(findingBlock(*g.finding, "", ""))
		} else if g.line != "" {
			lines.WriteString("- " + g.line + "\n")
		}
	}
	if lines.Len()+findings.Len() == 0 {
		return b.String()
	}
	if answer == notReady {
		b.WriteString("**Could not be checked.** These checks have no answer. They are separate from the problems above.\n\n")
	} else {
		b.WriteString("**Could not be checked**\n\n")
	}
	if lines.Len() > 0 {
		b.WriteString(lines.String() + "\n")
	}
	b.WriteString(findings.String())
	return b.String()
}

// expectedSection is what a healthy run does not check. It is under the fold,
// because it is no reason to stop, and it is still said.
func (r Run) expectedSection() string {
	var b strings.Builder
	for _, g := range r.openGaps() {
		if g.expected() && g.finding == nil && g.line != "" {
			b.WriteString("- " + g.line + "\n")
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "**Normal limits of this run**\n\nEach line is true of a healthy run.\n\n" + b.String() + "\n"
}

// restSection is the one folded section. It holds everything that is not a
// reason to stop, warnings first, and it drops nothing.
func (r Run) restSection(docs string) string {
	var b strings.Builder
	b.WriteString(r.moreQuestions())
	b.WriteString(r.moreAsked())
	b.WriteString(r.comparedSection())
	b.WriteString(r.warningSection(docs))
	older := r.olderProblems()
	if len(older) > 0 {
		b.WriteString("**Older problems**\n\nThe target branch shows these problems too, so they were there before this change and do not count against it.\n\n")
		for _, f := range older {
			b.WriteString(findingBlock(f, "", r.sinceFinding(f)))
		}
	}
	b.WriteString(r.workflowSection())
	b.WriteString(r.decisionSection())
	b.WriteString(r.checksSection())
	b.WriteString(r.invariantSection())
	if len(r.MustHappen) > 0 {
		b.WriteString("| Expected write (direct database query) | Result |\n| --- | --- |\n")
		for _, write := range r.MustHappen {
			result := "Missing"
			if write.Unavailable {
				result = "Unverified"
			} else if write.Happened {
				result = "Happened"
			}
			fmt.Fprintf(&b, "| %s | %s |\n", tableSpan(write.Name), result)
		}
		b.WriteString("\n")
	}

	b.WriteString(r.expectedSection())

	b.WriteString(r.migrationSection())
	b.WriteString(r.chaosSection())
	b.WriteString(r.environmentSection())
	b.WriteString(r.LoadSection())
	b.WriteString(r.Exploration.markdown())
	if r.Coverage != nil {
		if section := strings.TrimSpace(r.Coverage.Markdown(15)); section != "" {
			b.WriteString(section + "\n\n")
		}
	}

	// Not on a run that was refused before it started. "The environment or the
	// runner could not carry a workflow through" is the wrong sentence for a
	// decision somebody made on purpose, and it reads as an apology for a bug.
	if r.Verdict() == VerdictBlocked && r.Skipped == "" {
		fmt.Fprintf(&b,
			"Blocked means the app copy or the runner could not finish a task. "+
				"It is not counted against this change. [What blocked means](%s/concepts/verdicts)\n\n",
			docs)
	}
	if b.Len() == 0 {
		return ""
	}
	summary := "Everything else this run recorded"
	var counts []string
	if n := len(r.warnings()); n > 0 {
		counts = append(counts, plural(n, "warning", "warnings"))
	}
	if n := len(older); n > 0 {
		counts = append(counts, plural(n, "older problem", "older problems"))
	}
	if len(counts) > 0 {
		summary = strings.Join(counts, ", ") + ", and everything else this run recorded"
	}
	return "<details><summary>" + summary + "</summary>\n\n" + b.String() + "</details>\n\n"
}

func (r Run) warningSection(docs string) string {
	var b strings.Builder
	for _, w := range r.workflowsWith(VerdictFlaky) {
		fmt.Fprintf(&b, "Task %s passed only sometimes.", codeSpan(w.Name))
		if w.Detail != "" {
			b.WriteString(" " + prose(w.Detail))
		}
		b.WriteString("\n\n")
	}
	warned := r.warnings()
	for _, f := range warned {
		b.WriteString(findingBlock(f, "", r.sinceFinding(f)))
	}
	switch {
	case len(warned) == 0:
	case !slices.ContainsFunc(warned, func(f Finding) bool { return !f.Setup }):
		fmt.Fprintf(&b, "This is about the setup, and says nothing about this change. [What the results mean](%s/concepts/verdicts)\n\n", docs)
	default:
		fmt.Fprintf(&b,
			"A warning is worth a look and does not fail the check. This change is not always its cause. "+
				"The `policy` block in antifailure.yaml sets which findings fail it. "+
				"[What the results mean](%s/concepts/verdicts)\n\n",
			docs)
	}
	if b.Len() == 0 {
		return ""
	}
	return "**Warnings**\n\n" + b.String()
}

func (r Run) olderProblems() []Finding {
	return slices.DeleteFunc(r.findingsAt(LevelWarn, false), func(f Finding) bool { return !f.Older })
}

// Warnings leave out questions above the fold and problems the target branch showed too.
func (r Run) warnings() []Finding {
	out := slices.DeleteFunc(r.findingsAt(LevelWarn, false), func(f Finding) bool { return f.Ask || f.Older })
	for _, g := range r.openGaps() {
		if g.expected() && g.finding != nil && g.finding.Level == LevelWarn {
			out = append(out, *g.finding)
		}
	}
	return out
}

// toSeeIt is what the interface inspection writes in front of its steps.
const toSeeIt = " To see it: "

// findingBlock is one finding: what is wrong, what a person would see, how to see
// it again, and what to do. again is the general answer, given after any steps the
// finding carries itself, and empty says nothing. since is what the last run of the
// base branch says about it, or empty. A finding that stops the
// merge or could not look is bold and a warning is not.
func findingBlock(f Finding, again, since string) string {
	detail := f.Says()
	// The inspection removes newlines from page text before adding its list of affected pages.
	var pages string
	if f.FromPage && (f.Rule == "ui.uncaught_error" || f.Rule == "ui.hydration_mismatch") {
		if list, rest, ok := strings.Cut(detail, "\n"); ok {
			pages, detail = AsText(list), rest
		}
	}
	// Only the inspection writes its steps this way. Any other finding can quote
	// the application, and the application can write anything.
	if i := strings.LastIndex(detail, toSeeIt); i >= 0 && strings.HasPrefix(f.Rule, "ui.") {
		steps := prose(detail[i+len(toSeeIt):])
		if again != "" {
			steps += " Or " + again
		}
		detail, again = detail[:i], steps
	}
	title, detail, fix := prose(f.Title), prose(detail), prose(f.Fix)
	if f.Level == LevelFail {
		title = "**" + title + "**"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s", title, codeSpan(f.Rule))
	if f.Where != "" {
		fmt.Fprintf(&b, " on %s", codeSpan(strings.ReplaceAll(f.Where, "`", "'")))
	}
	if since != "" {
		b.WriteString("." + since)
	}
	b.WriteString("\n\n")
	if pages != "" {
		b.WriteString(pages + "\n\n")
	}
	if detail != "" {
		b.WriteString(detail + "\n\n")
	}
	if again != "" {
		b.WriteString("- See it again: " + again + "\n")
	}
	if fix != "" {
		b.WriteString("- Fix: " + fix + "\n")
	}
	if again != "" || fix != "" {
		b.WriteString("\n")
	}
	if f.FixLine != "" {
		b.WriteString(codeSpan(f.FixLine) + "\n\n")
	}
	return b.String()
}

// decisionSection is why the run did what it did, in order. It is under the fold,
// because a reader wants to know what broke before how the run was planned.
func (r Run) decisionSection() string {
	if len(r.Decisions) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("**How this run was planned**\n\n")
	for _, d := range r.Decisions {
		fmt.Fprintf(&b, "- %s because %s.\n", prose(d.Action), prose(d.Why))
	}
	return b.String() + "\n"
}

// workflowSection is the table of every workflow, then the steps of each one that
// has no answer. The steps of a failed one are above the fold.
func (r Run) workflowSection() string {
	if len(r.Workflows) == 0 {
		return ""
	}
	var b strings.Builder
	numberedTasks := len(r.Decisions) > 0
	if numberedTasks {
		// Last, so that a row still begins with the task and its result.
		b.WriteString("| Task | Result | Detail | No. |\n| --- | --- | --- | --- |\n")
	} else {
		b.WriteString("| Task | Result | Detail |\n| --- | --- | --- |\n")
	}
	sorted := make([]int, len(r.Workflows))
	for i := range sorted {
		sorted[i] = i
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		return rank(r.Workflows[sorted[i]].Verdict) < rank(r.Workflows[sorted[j]].Verdict)
	})
	for _, index := range sorted {
		w := r.Workflows[index]
		detail := w.Detail
		if w.Verdict == VerdictPass && w.Cause != "opens-as-before" {
			detail = ""
		} else if w.Verdict == VerdictBlocked && detail == NoUsersTable {
			detail = "Needs a test user."
		}
		fmt.Fprintf(&b, "| %s | %s | %s |", tableSpan(w.Name), symbol(w.Verdict), cell(detail))
		if numberedTasks {
			fmt.Fprintf(&b, " %d |", index+1)
		}
		b.WriteString("\n")
	}
	b.WriteString("\n")
	showPassed := r.InvariantsViolated()+r.EffectsFailed > 0
	for _, w := range r.Workflows {
		if len(w.Steps) == 0 || (w.Verdict == VerdictPass && !showPassed) {
			continue
		}
		if read(w.Verdict) == VerdictFail && !cutShort(w.Detail) {
			continue
		}
		fmt.Fprintf(&b, "**How to see %s yourself**\n\n%s", codeSpan(w.Name), stepList(w, false))
		b.WriteString(traceLine(w.Trace) + "\n")
	}
	return b.String()
}

// cutShort reports whether flatten loses the end of this text, so the whole of it
// has to be somewhere else in the report.
func cutShort(s string) bool { return len(strings.Join(strings.Fields(s), " ")) > proseCap }

var numbered = regexp.MustCompile(`^\d+\. `)

// stepList is a workflow's steps as the runner wrote them, which quote the page.
// Each line that is not numbered gets a blank line before it, or Markdown reads
// it as the end of the step above. withoutDetail leaves out the line that only
// repeats the detail the caller has just printed.
func stepList(w Workflow, withoutDetail bool) string {
	var b strings.Builder
	for i, step := range w.Steps {
		if withoutDetail && strings.TrimSpace(strings.TrimPrefix(step, "Got: ")) == strings.TrimSpace(w.Detail) {
			continue
		}
		if i > 0 && (!numbered.MatchString(step) || !numbered.MatchString(w.Steps[i-1])) {
			b.WriteString("\n")
		}
		b.WriteString(AsText(step) + "\n")
	}
	return b.String()
}

func traceLine(trace string) string {
	if trace == "" {
		return ""
	}
	return fmt.Sprintf("\nTrace: %s\n", codeSpan(trace))
}

// violated is one invariant that does not hold, with the rows that break it. The
// rows are the diagnosis, and a reader who has to run the query to get them has
// been told there is a problem and not what it is.
func (r Run) violated(i Invariant, since string) string {
	var b strings.Builder
	if i.TimedOut {
		// Says how long it was asked for and how often, so a reader can tell a
		// check that was given a fair chance from one read once and found wrong.
		fmt.Fprintf(&b, "**Data rule %s does not hold after %s (%d checks).**",
			codeSpan(i.Name), FormatWait(i.Waited), i.Attempts)
	} else if r.ReplaySummary != "" {
		fmt.Fprintf(&b, "**Failed database check:** %s", codeSpan(i.Name))
	} else {
		fmt.Fprintf(&b, "**Data rule %s does not hold.**", codeSpan(i.Name))
	}
	b.WriteString(since)
	if i.Description != "" {
		fmt.Fprintf(&b, " %s", prose(i.Description))
	}
	b.WriteString("\n\n")
	if i.Note != "" {
		fmt.Fprintf(&b, "%s\n\n", prose(i.Note))
	}
	if i.WatchError != "" {
		fmt.Fprintf(&b, "The database said: %s\n\n", prose(i.WatchError))
	}
	if i.WithheldRows > 0 {
		if r.ReplayCommand == "" {
			b.WriteString(i.RowSummary() + "\n\n")
		}
	} else {
		b.WriteString(evidenceTable(i))
	}
	return b.String()
}

// RowSummary describes the sample without treating the sample size as a total.
func (i Invariant) RowSummary() string {
	count := plural(RowCount(i.Rows, i.WithheldRows), "row", "rows")
	if i.More {
		count = "more than " + count
	}
	return "The query returned " + count + ". Run `af ci` locally on this commit to see the rows."
}

// invariantSection is the invariants that held. The others are above the fold.
func (r Run) invariantSection() string {
	if len(r.Invariants) == 0 {
		return ""
	}
	var b strings.Builder
	held := plural(r.invariantsHeld(), "data rule", "data rules")
	switch {
	case r.invariantsHeld() == len(r.Invariants):
		fmt.Fprintf(&b, "Data rules: %s held.\n\n", held)
	case r.invariantsHeld() > 0:
		fmt.Fprintf(&b, "%s of %d held.\n\n", held, len(r.Invariants))
	}
	b.WriteString(polledHeldSentences(r.Invariants))
	if len(r.Workflows) > 0 {
		for _, i := range r.Invariants {
			if i.Held && i.Error == "" && !i.Polled() {
				fmt.Fprintf(&b, "- %s passed.\n", codeSpan(i.Name))
			}
		}
		if r.invariantsHeld() > 0 {
			b.WriteString("\n")
		}
	}
	return b.String()
}

// checksSection is the table of plain commands the run judged, and the output of
// each one that did not pass and is not already above the fold. Empty when the
// manifest declares no checks.
func (r Run) checksSection() string {
	if len(r.Checks) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("| Check | Result | Duration |\n| --- | --- | --- |\n")
	for _, c := range r.Checks {
		fmt.Fprintf(&b, "| %s | %s | %s |\n", tableSpan(c.Name), checkSymbol(c), checkTiming(c))
	}
	b.WriteString("\n")
	above := slices.ContainsFunc(r.findingsAt(LevelFail, false), isCheckFailed)
	for _, verdict := range []string{VerdictFail, VerdictFlaky, VerdictBlocked, VerdictUnverified} {
		if verdict == VerdictFail && above {
			continue
		}
		b.WriteString(r.checkOutput(verdict))
	}
	return b.String()
}

// checkOutput is the output of every check with this verdict. It is in the
// comment because a failure a reader has to reproduce from a link is one they
// will not reproduce.
func (r Run) checkOutput(verdict string) string {
	var b strings.Builder
	for _, c := range r.Checks {
		if read(c.Verdict) != verdict || c.Detail == "" {
			continue
		}
		// The command is shown so the reader can run exactly what ran. It is
		// quoted as a code span, not as text, so a backtick in it cannot end the
		// span and put the rest of the line into the comment's Markdown.
		fmt.Fprintf(&b, "**Check %s %s.** Ran %s.%s\n\n",
			codeSpan(c.Name), checkOutcome(c), codeSpan(flatten(c.Command)), r.sinceCheck(historyCheck, c.Name))
		// The output is the command's own text, so it is fenced with a run of
		// backticks longer than any run inside it. A line of output cannot close
		// the fence early and turn what follows into links, mentions or HTML.
		body := capDetail(c.Detail)
		fence := strings.Repeat("`", max(3, longestBacktickRun(body)+1))
		fmt.Fprintf(&b, "%s\n%s\n%s\n\n", fence, body, fence)
	}
	return b.String()
}

// migrationSection is what the rehearsal did. The answer is in the findings; this
// is the evidence. A run with nothing pending still gets a line, because "no
// migrations in this change" reads nothing like a rehearsal that did not happen.
func (r Run) migrationSection() string {
	m := r.Migration
	if m == nil {
		return ""
	}
	var b strings.Builder
	for _, note := range m.RecordNotes {
		fmt.Fprintf(&b, "%s\n\n", prose(note))
	}
	if m.Pending <= 0 && m.Tool != "command" {
		// With notes, the notes say what happened, and it may be that nobody
		// could look for one.
		if m.Pending == 0 && len(m.Notes) == 0 && !m.Interrupted {
			b.WriteString("Migrations: nothing pending on this branch.\n\n")
		}
		return b.String()
	}

	switch {
	case m.Interrupted && m.Pending > 0:
		fmt.Fprintf(&b, "**%s pending when the test started.**\n\n", plural(m.Pending, "migration", "migrations"))
	case m.Interrupted:
		// The notes say that the command did not get to its end.
	case m.Tool == "command":
		fmt.Fprintf(&b, "**Migration command tried on a test copy in %s**\n\n", duration(m.TotalMS))
	default:
		fmt.Fprintf(&b, "**%s tried on a test copy, %s in total**\n\n",
			plural(m.Pending, "migration", "migrations"), duration(m.TotalMS))
	}
	if m.Tool != "" && m.Tool != "command" {
		fmt.Fprintf(&b, "Tool: %s\n\n", codeSpan(m.Tool))
	}
	if len(m.Slowest) > 0 {
		hasAdvice := slices.ContainsFunc(m.Slowest, func(st Statement) bool { return st.Advice != "" })
		if hasAdvice {
			b.WriteString("| Statement | Took | Rewrote | Lock details |\n| --- | --- | --- | --- |\n")
		} else {
			b.WriteString("| Statement | Took | Rewrote |\n| --- | --- | --- |\n")
		}
		for _, st := range m.Slowest {
			took := duration(st.MS)
			if st.MS > 0 && st.MS < 1 {
				took = "under 1ms"
			}
			fmt.Fprintf(&b, "| %s | %s | %s |",
				tableSpan(clip(strings.TrimSpace(st.SQL), 120)), took, cell(coverage.Names(st.Rewrote)))
			if hasAdvice {
				fmt.Fprintf(&b, " %s |", cell(st.Advice))
			}
			b.WriteString("\n")
		}
		b.WriteString("\n")
	}
	if len(m.Locks) > 0 {
		b.WriteString("| Table | Strongest lock | Locked for at least | Blocked another session |\n")
		b.WriteString("| --- | --- | --- | --- |\n")
		for _, l := range m.Locks {
			waited := "no"
			if l.Blocking {
				waited = "yes"
			}
			held := duration(l.HeldMS)
			if l.HeldMS == 0 {
				held = "not seen long enough to time"
			}
			fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", tableSpan(l.Table), cell(l.Mode), held, waited)
		}
		b.WriteString("\nSampled every 50ms, so each figure is a lower bound rather than a measurement.\n\n")
	}
	return b.String()
}

// environmentSection is the environment itself: where it was, whether its data
// was masked, what the database noticed, what tried to leave it, and what
// teardown did.
func (r Run) environmentSection() string {
	var b strings.Builder
	if r.URL != "" {
		fmt.Fprintf(&b, "App copy %s is at %s\n\n", codeSpan(r.Environment), codeSpan(r.URL))
	}
	if v := r.Verification; v != nil {
		switch why := v.NothingToScan(); {
		case v.Unavailable != "":
			// Said above the fold, with the rest that could not be checked.
		case why != "":
			fmt.Fprintf(&b, "%s\n\n", why)
		case v.Clean:
			fmt.Fprintf(&b,
				"The app copy's database passed the scan: %d columns read back, %d rows sampled, nothing that still looks like real data.\n\n",
				v.Columns, v.RowsSampled)
		default:
			fmt.Fprintf(&b, "**The app copy's database did not pass the scan.** %s\n\n", AsText(strings.Join(v.Findings, " ")))
		}
	}
	b.WriteString(r.Insights.markdown())
	b.WriteString(r.Egress.markdown())
	if c := r.Cleanup; c != nil {
		switch {
		case c.Error != "":
			fmt.Fprintf(&b, "**Cleanup failed after removing %d resources.** %s\n\n",
				c.Removed, prose(c.Error))
		case len(c.Pending) > 0:
			fmt.Fprintf(&b, "**Cleanup removed %d resources and left %s behind:**\n\n",
				c.Removed, plural(len(c.Pending), "resource", "resources"))
			for _, p := range c.Pending {
				fmt.Fprintf(&b, "- %s\n", prose(p))
			}
			if c.OnlyUnproven() {
				b.WriteString("\nThis does not count against the change.\n\n")
				break
			}
			b.WriteString("\nAntifailure has a record of them. Run `af down` against this app copy to finish the job.\n\n")
		default:
			fmt.Fprintf(&b, "Cleaned up: %d resources removed, nothing left behind.\n\n", c.Removed)
		}
	}
	return b.String()
}

func (i *Insights) markdown() string {
	if i == nil {
		return ""
	}
	if len(i.Missing) > 0 && len(i.Sequential) == 0 && i.Slowest == "" {
		// Said out loud rather than rendered as a clean result. A section that
		// looked at nothing and one that looked and found nothing are the same
		// four words on a pull request, and only one of them is evidence.
		return fmt.Sprintf("Insights could not look: %s.\n\n", prose(strings.Join(i.Missing, ", ")))
	}
	parts := []string{}
	if len(i.Sequential) > 0 {
		names := make([]string, 0, len(i.Sequential))
		for _, s := range i.Sequential {
			names = append(names, fmt.Sprintf("%s (%d rows)", codeSpan(s.Table), s.Rows))
		}
		parts = append(parts, "read end to end: "+strings.Join(names, ", "))
	}
	if i.Slowest != "" {
		parts = append(parts, fmt.Sprintf("slowest query %.0fms", i.SlowestMs))
	}
	if len(i.Unused) > 0 {
		parts = append(parts, fmt.Sprintf("%d indexes nothing read", len(i.Unused)))
	}
	if len(parts) == 0 {
		parts = append(parts, "no table read end to end and no slow query")
	}
	return fmt.Sprintf("Insights: %s.\n\n", strings.Join(parts, "; "))
}

// hostToPaste is a host as a rule can name it. A page chose these words, and this is
// the one place of the section where they are not escaped.
var hostToPaste = regexp.MustCompile(`^[a-z0-9]([a-z0-9._-]*[a-z0-9])?$`)

// browserRules is every host a page asked for and no rule mentions, as one block to
// paste. A project that meets these rules for the first time needs one paste for all
// of them, and not one run for each.
func browserRules(hosts []string) string {
	var b strings.Builder
	for _, h := range hosts {
		if hostToPaste.MatchString(h) {
			b.WriteString("    - host: " + h + "\n      mode: allow\n")
		}
	}
	if b.Len() == 0 {
		return ""
	}
	return "Pages asked for hosts no rule mentions, and were refused. Paste the ones your pages need under " +
		"`egress.rules`, and use `mode: block` for the rest. A rule with `mode: allow` opens the host for your services " +
		"too, so look twice at a host that this change added.\n\n```yaml\n" + b.String() + "```\n\n"
}

func (e *Egress) markdown() string {
	if e == nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Outbound: %d allowed, %d refused, %d captured, %d mocked.\n",
		e.Allowed, e.Refused, e.Captured, e.Mocked)
	for _, why := range e.BrowserUnwatched {
		b.WriteString("These counts are not all that left. " + AsText(why) + "\n")
	}
	if e.Sandbox > 0 {
		// Stated either way. "All 4 sandbox calls had the credential replaced"
		// is worth a line precisely because its absence is the thing that
		// matters, and a reader who only ever sees the line when something is
		// wrong learns nothing from its absence.
		fmt.Fprintf(&b, "Sandbox: %d of %d calls had the credential replaced on the way out.\n",
			e.Substituted, e.Sandbox)
	}
	if e.Unsubstituted > 0 {
		fmt.Fprintf(&b,
			"%s left under a sandbox rule WITHOUT the credential being replaced, so the "+
				"application's own credential reached %s. Set the sandbox credential the "+
				"rule names.\n",
			plural(e.Unsubstituted, "request", "requests"),
			AsText(strings.Join(e.UnsubstitutedHosts, ", ")))
	}
	if e.Sockets > 0 {
		fmt.Fprintf(&b, "%s opened to %s. What was sent inside was not looked at.\n",
			plural(e.Sockets, "websocket was", "websockets were"), AsText(strings.Join(e.SocketHosts, ", ")))
	}
	if e.BrowserUnsubstituted > 0 {
		fmt.Fprintf(&b,
			"%d of those came from a page in the test browser, to %s. The application hands that credential to its "+
				"front end, where every visitor can read it.\n",
			e.BrowserUnsubstituted, AsText(strings.Join(e.BrowserCredentials, ", ")))
	}
	if len(e.BrowserLive) > 0 {
		fmt.Fprintf(&b,
			"A page in the test browser tried to send a live credential to %s, and was refused. The application "+
				"hands it to its front end. Give this app copy a test one.\n",
			AsText(strings.Join(e.BrowserLive, ", ")))
	}
	if len(e.BrowserUnknown) > 0 {
		fmt.Fprintf(&b,
			"Could not tell whether a page sent a credential of its own to %s.\n",
			AsText(strings.Join(e.BrowserUnknown, ", ")))
	}
	if len(e.BrowserInside) > 0 {
		fmt.Fprintf(&b,
			"A page asked for %s, a name only the services know. A visitor's browser cannot open it either. Use the "+
				"application's public address.\n",
			AsText(strings.Join(e.BrowserInside, ", ")))
	}
	if len(e.BrowserLocal) > 0 {
		fmt.Fprintf(&b,
			"A page asked for %s, on the machine the test ran on, and was refused. It is not an address of the "+
				"application, and no rule opens it.\n",
			AsText(strings.Join(e.BrowserLocal, ", ")))
	}
	if len(e.MadeUp) > 0 {
		fmt.Fprintf(&b, "Refused made-up hosts: %s. These names are reserved for tests, so no real service has one.\n",
			AsText(strings.Join(e.MadeUp, ", ")))
	}
	b.WriteString(browserRules(e.BrowserSurprises))
	if len(e.Surprises) > 0 {
		fmt.Fprintf(&b,
			"Refused hosts that antifailure.yaml does not mention: %s. If this change means to reach one, add a rule.\n",
			AsText(strings.Join(e.Surprises, ", ")))
	}
	return b.String() + "\n"
}

func loadTime(ms float64) string {
	if ms > 0 && ms < 1 {
		return fmt.Sprintf("%.3f", ms)
	}
	return fmt.Sprintf("%.0f", ms)
}

// LoadSection is shared by the pull request and the local test output.
func (r Run) LoadSection() string {
	l := r.Load
	if l == nil {
		return ""
	}
	var b strings.Builder
	if l.Clients == 2 {
		fmt.Fprintf(&b, "Load: %d requests in all.\n", max(l.TotalSent, l.Sent))
	} else {
		fmt.Fprintf(&b, "Load: %d requests at %.0f a second, p95 %sms, %.1f%% failed.\n",
			l.Sent, l.Rate, loadTime(l.P95Ms), l.ErrorRate*100)
	}
	if l.DuringAgents {
		b.WriteString("Measured while the agents ran.\n")
	}
	if l.Source != "" {
		fmt.Fprintf(&b, "Traffic source: %s.\n", cell(l.Source))
	}
	if l.Clients == 2 {
		b.WriteString("Sent two requests at the same time.\n")
	} else if l.Clients > 0 {
		fmt.Fprintf(&b, "Up to %d requests at the same time.\n", l.Clients)
	}
	for _, breach := range l.Regressed {
		if strings.HasPrefix(breach, "error rate") {
			b.WriteString("Too many requests failed.\n")
			break
		}
	}
	if l.LeftOut > 0 {
		fmt.Fprintf(&b, "Pages left out: %d.\n", l.LeftOut)
	}

	if len(l.Refused) > 0 {
		// The verb travels with the noun, because the singular case rendered
		// "1 route were not sent".
		fmt.Fprintf(&b, "%s not sent, because antifailure.yaml did not name them safe: %s\n",
			plural(len(l.Refused), "route was", "routes were"), AsText(strings.Join(l.Refused, ", ")))
	}
	b.WriteString("\n")
	for _, route := range l.Routes {
		if l.Clients == 2 {
			fmt.Fprintf(&b, "- %s: %d measured requests on the change, %d errors.", cell(route.Route), route.Sent, route.Errors)
		} else {
			fmt.Fprintf(&b, "- %s: %d requests, %d errors.", cell(route.Route), route.Sent, route.Errors)
		}
		switch {
		case route.NotMeasured != "":
			fmt.Fprintf(&b, " Page not measured, %s.", cell(route.NotMeasured))
		case !route.Production && route.MiddleMs > 0:
			if route.BeforeMs > 0 {
				fmt.Fprintf(&b, " The middle %sms before, %sms after. The slowest %sms before, %sms after.", loadTime(route.BeforeMs), loadTime(route.MiddleMs), loadTime(route.BeforeSlowestMs), loadTime(route.SlowestMs))
				if route.Slower {
					fmt.Fprintf(&b, " Paired p95 %sms before, %sms after. Slower.", loadTime(route.PairedBeforeP95Ms), loadTime(route.PairedAfterP95Ms))
				}
			} else {
				fmt.Fprintf(&b, " The middle %sms, slowest %sms, not compared.", loadTime(route.MiddleMs), loadTime(route.SlowestMs))
			}
		case route.P95Ms <= 0:
			if route.Errors > 0 {
				b.WriteString(" No time available, not compared.")
			}
		case route.BeforeMs <= 0:
			fmt.Fprintf(&b, " %sms, not compared.", loadTime(route.P95Ms))
		default:
			before := "before"
			if route.Production {
				before = "in production"
			}
			fmt.Fprintf(&b, " %sms %s, %sms after.", loadTime(route.BeforeMs), before, loadTime(route.P95Ms))
			if route.Slower {
				b.WriteString(" Slower.")
			}
		}
		if route.Unjudged {
			b.WriteString(" These readings cannot tell if it got slower.")
		}
		if route.Stopped != "" {
			fmt.Fprintf(&b, " Stopped because %s.", cell(route.Stopped))
		}
		if route.FailedPairs > 0 {
			fmt.Fprintf(&b, " Timing excludes %s with failed requests.", plural(route.FailedPairs, "pair", "pairs"))
		}
		if route.BeforeSent > 0 {
			fmt.Fprintf(&b, " Before the change, %d of %d measured requests failed.", route.BeforeErrors, route.BeforeSent)
		}
		b.WriteByte('\n')
	}
	if len(l.Routes) > 0 {
		b.WriteString("\n")
	}
	return b.String()
}

// markdown is what the exploration saw, one short list for each goal. The words
// come from pages, so they are written as text.
func (e *Exploration) markdown() string {
	if e == nil {
		return ""
	}
	var b strings.Builder
	b.WriteString("**Exploration observations**\n\n")
	b.WriteString("These are things the exploration saw. They are not task checks.\n\n")
	if e.Incomplete() {
		b.WriteString("Configured exploration is incomplete. This is not a clean exploration.\n\n")
	}
	if e.Unavailable != "" {
		fmt.Fprintf(&b, "%s\n\n", prose(e.Unavailable))
	}
	for _, name := range e.Declared {
		found := false
		for _, x := range e.Results {
			if x.Name == name {
				found = true
			}
		}
		if !found {
			fmt.Fprintf(&b, "Goal %s produced no browser result.\n\n", codeSpan(clip(name, 120)))
		}
	}
	for _, x := range e.Results {
		fmt.Fprintf(&b, "Goal %s: %s visited, %s, %s. %s\n\n", codeSpan(clip(x.Name, 120)),
			plural(len(x.Visited), "page", "pages"), plural(len(x.Journey), "move", "moves"),
			plural(len(x.Findings), "observation", "observations"), prose(x.Outcome.Detail))
		for _, f := range x.Findings {
			fmt.Fprintf(&b, "- %s at %s, step %d: %s\n", prose(f.Kind.Title()), cell(f.URL), f.Step, prose(f.Detail))
		}
		for _, missing := range x.Missing {
			fmt.Fprintf(&b, "- Not explored: %s\n", prose(missing))
		}
		b.WriteString(traceLine(x.Evidence.Trace) + "\n")
	}
	return b.String()
}

// Package review is the static, model-backed code reviewer: it reads the lines a
// change adds and takes away, and reports the concrete correctness defects that
// the diff introduces.
//
// It is the complement to the rehearsal the rest of the product does. The twin
// proves what the change does when it runs; this reads what the change is, the
// way a senior reviewer reads a pull request, and it catches the class of bug
// that never reaches a running environment because no workflow happened to
// exercise it: an off-by-one, a nil dereference on a newly added path, an error
// that is checked and then dropped, a boundary the new code does not hold, a new
// function nothing calls, a data shape assumed wrong, an ordering hazard.
//
// Three things keep it honest rather than noisy.
//
// It reports ONLY what the change adds or takes away. A reviewer that reported
// pre-existing problems would drown the one thing the author can act on now, and
// would make every unrelated change red. Everything around the changed lines is
// shown as context, with the line numbers of the new file, and a finding on it is
// dropped.
//
// It is told to prefer silence. An empty review is the common, correct outcome
// for a small clean change, and a model that invents a defect to look useful is
// the failure this feature would be judged by. The prompt asks for high
// confidence, concrete, actionable defects only, and the parser drops anything
// it cannot read rather than guessing at it.
//
// Its findings are advisory by default. A probabilistic reviewer must not fail a
// build on its own say-so, so the collector gives every finding the level the
// manifest's policy resolved (warn unless the project raised it), never a level
// this package chose. The level is a parameter here for exactly that reason.
package review

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/modelcall"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// Client sends one review to a model and returns its raw text completion.
//
// An interface, and the whole reason the package is testable without a network:
// the collector builds a real client that posts the diff to the user's own
// provider through the air gap guard, and a test hands the package a fake that
// returns a canned review. Nothing here makes an HTTP call; the client does.
type Client interface {
	// Complete sends a prompt that went through the guard and returns the model's
	// text. The type is the guard: nothing else can be handed to a client.
	// An error is a fact about the call, not a verdict about the change, so the
	// collector records it as a note and emits no finding.
	Complete(ctx context.Context, prompt modelcall.Safe) (string, error)
}

// FileReader returns the whole new side of a changed file, so the reviewer can
// show the model the file around the lines a diff added rather than the added
// lines alone. It is an interface for the same reason Client is: the collector
// backs it with git, and a test hands the package a fake, so nothing here shells
// out or needs a checkout.
//
// A file the reader cannot produce, a deletion, a path absent at head, a diff
// read from a file with no checkout behind it, returns ok=false with no error,
// and the reviewer falls back to that file's added lines alone. An error is a
// real failure to read, which the reviewer records as a note and still falls
// back from, so a reader that cannot answer never blanks a review. A nil reader
// is the honest no context mode: every file is shown as its added lines, exactly
// as the reviewer behaved before whole file context existed.
//
// The reviewer reads several files at the same time, so a reader has to be safe for calls
// from several goroutines. So has the OldFileReader below.
type FileReader interface {
	FullFile(ctx context.Context, path string) (content string, ok bool, err error)
}

// OldFileReader is a FileReader that also reads a file as it was before the change. A
// secret that the change took out of a file made to hold it can stand in the others.
type OldFileReader interface {
	OldFile(ctx context.Context, path string) (content string, ok bool, err error)
}

// Caps bound how much of a change is sent to the model.
//
// A model call is paid per token and a huge mechanical change (a generated file,
// a vendored dependency, a mass rename) would spend that budget on lines with no
// signal. So the diff is capped: the files with the most added lines are read
// first, because a file the change rewrote is where a review is worth most, and
// the rest are dropped with a note that says so. A note rather than a silent
// truncation, because "we reviewed part of this" and "we reviewed all of this
// and found nothing" are different claims and a reader must be able to tell them
// apart.
type Caps struct {
	// MaxFiles is how many changed files are reviewed, largest first.
	MaxFiles int
	// MaxLines is the ceiling on total added lines across those files.
	MaxLines int
	// MaxBytes is the ceiling on the total added-line bytes, a second bound so a
	// file of very long lines cannot blow the budget under a small line count.
	MaxBytes int
	// MaxFileBytes bounds the full new file content shown as context for one
	// changed file. A file whose head content exceeds it is not shown whole: its
	// added lines are shown with a window of surrounding context instead, and a
	// note says so without holding the change back. Zero disables
	// the per file bound, which sends every selected file whole.
	MaxFileBytes int
	// MaxContextBytes bounds the total rendered context across all reviewed
	// files. The files are taken highest signal first, most added lines first,
	// and once the budget is spent the rest are not sent to the model and a note
	// says so. The highest signal file is always sent even when it alone exceeds
	// the budget, because dropping the file a review is worth most on would be
	// the worse failure. Zero disables the total bound.
	MaxContextBytes int
	// CleanName takes secrets out of the name of a file before a note says it. Each
	// name goes through it alone. A pattern that runs over a whole line can begin in
	// one name and end in another, and take away those between them. Nil leaves the
	// names as they are.
	CleanName func(string) string
	// MaxRemovedBytes bounds what is shown of what the change takes away: the
	// removed lines, and the files that only lose lines with what is around them.
	// It is a room of its own, so that a deleted file costs no added line its
	// place. The smallest come first, and a file that finds no room is named.
	MaxRemovedBytes int
	// ContextWindow is how many unchanged lines are shown on each side of an
	// added hunk in the per file fallback, when a file is too large to show
	// whole. Zero leaves only the added lines with no surrounding context.
	ContextWindow int
}

// name is what a note calls a file.
func (c Caps) name(f change.File) string {
	if c.CleanName == nil {
		return f.Path
	}
	return c.CleanName(f.Path)
}

// DefaultCaps are generous enough that an ordinary change is reviewed whole and
// tight enough that a mechanical one does not spend a fortune. They are the
// collector's default; a caller may pass its own.
//
// The context bounds are the ones that make whole file review affordable: a file
// up to MaxFileBytes is shown entire, a larger one falls back to its added lines
// with ContextWindow lines of context on each side, and the whole change is held
// under MaxContextBytes of context so a sprawling pull request cannot run the
// bill up on files with little signal.
var DefaultCaps = Caps{
	MaxFiles: 40, MaxLines: 1500, MaxBytes: 60000,
	MaxFileBytes: 24000, MaxContextBytes: 120000, ContextWindow: 40,
	MaxRemovedBytes: 120000,
}

// Result is what one review produced.
type Result struct {
	// Findings are the defects, already mapped to the report's shape, at the
	// level the caller passed. Deduplicated and ordered deterministically.
	Findings []report.Finding
	// Notes are facts about the review itself: the diff was capped, or the model
	// answered with something that could not be read. They belong on the run as
	// notes, never as findings, because they say nothing about the change.
	Notes []string
	// Answered is true only when the model was asked and its answer was read.
	// It is the one fact that makes an empty Findings a clean bill. Without it,
	// no findings means the model was never asked (nothing had added lines) or
	// never usefully answered, and neither of those says the change is clean.
	// It is false on the zero Result, so a caller that forgets to set it reports
	// "not reviewed" and never a false pass.
	Answered bool
	// Incomplete is true when the model was asked and the review still did not
	// finish: the call failed, or the answer was not JSON that could be read. A
	// caller must report it as no verdict, never as an empty review.
	Incomplete bool
}

// StatusError is a model call the provider answered with a non-2xx status.
//
// It is typed so a caller that must not render the provider's own text, which
// is untrusted and may describe the host or the account, can still say which
// status came back. Error keeps the full redacted wording for a log line or a
// local report.
type StatusError struct {
	// Status is the HTTP status the provider answered.
	Status int
	msg    string
}

func (e *StatusError) Error() string { return e.msg }

// FailureNote is the note a failed model call leaves wherever a review is
// reported: a fixed sentence plus, when the provider answered at all, the HTTP
// status. The provider's own words never go in it. They can quote the request,
// and a note travels to places a log does not, a pull request comment or an
// agent's tool result. A 401 is the key and a 429 or 529 is load, which is the
// part a reader can act on.
func FailureNote(err error) string {
	const lead = "the code reviewer could not complete, so it reached no verdict: the model call failed"
	var status *StatusError
	if errors.As(err, &status) {
		return fmt.Sprintf("%s with HTTP %d", lead, status.Status)
	}
	return lead
}

// The finding categories, which become the "review.<category>" rule namespace.
// A closed set, because the rule is what a person greps for and what a manifest
// key would raise the level of, so a model inventing a new category name would
// produce a finding nobody can configure. An entry whose category is none of
// these is mapped to correctness rather than dropped: a real defect with an odd
// label is still a real defect, and correctness is the honest superset.
const (
	categoryCorrectness   = "correctness"
	categoryEdgeCase      = "edge_case"
	categoryErrorHandling = "error_handling"
	categoryConcurrency   = "concurrency"
	categoryDataShape     = "data_shape"
	categoryDeadCode      = "dead_code"
	categorySecurity      = "security"
)

// knownCategories is the set a model may return, for normalisation.
var knownCategories = map[string]bool{
	categoryCorrectness:   true,
	categoryEdgeCase:      true,
	categoryErrorHandling: true,
	categoryConcurrency:   true,
	categoryDataShape:     true,
	categoryDeadCode:      true,
	categorySecurity:      true,
}

// Review reads the added lines of the changed files and returns the defects a
// model found in them, at the level the caller passed.
//
// It never returns an error for an empty change or an empty review: both are
// ordinary. It returns an error only when the model call itself failed, so the
// collector can tell "the reviewer ran and found nothing" from "the reviewer
// could not run", which are the two outcomes that must never look alike.
//
// known holds the secrets that this run has read. They and everything that looks
// like a secret are taken out of the files before the model sees them.
//
// changed are all files of the change, also those that nobody reviews. They are only read
// to learn which secrets to take out of the files that the model sees.
func Review(
	ctx context.Context, client Client, reader FileReader, known *redact.Redactor,
	files, changed []change.File, level report.Level, caps Caps,
) (Result, error) {
	hide := newHider(known)
	res, err := review(ctx, client, reader, hide, files, changed, level, caps)
	for i, note := range res.Notes {
		// A note names files, and a value that was hidden can stand in the name of one.
		res.Notes[i] = hide.repeated(note)
	}
	return res, err
}

func review(
	ctx context.Context, client Client, reader FileReader, hide *hider,
	files, changed []change.File, level report.Level, caps Caps,
) (Result, error) {
	caps.CleanName = func(name string) string { return hide.called(ctx, name) }
	selected, notes := boundDiff(files, caps)
	taken := boundRemoved(ctx, reader, hide, files, selected, caps)
	if len(selected) == 0 && taken.text == "" {
		// Not an error and not a finding: a change of a file's mode has nothing to
		// read, and of one that found no room, or that holds a key, the notes speak.
		return Result{Notes: append(append(notes, taken.notes...), hide.said()...)}, nil
	}

	user, renderNotes, around, addedByFile, shownFiles := renderContext(ctx, reader, hide, taken.inline(selected), caps)
	notes = append(append(notes, renderNotes...), taken.notes...)
	user += taken.text
	for _, f := range taken.files {
		hide.loses(f)
	}
	// The same name can be in both. What one of them shows must not take away what
	// the other does.
	for path, lines := range taken.spots {
		if addedByFile[path] == nil {
			addedByFile[path] = lines
			continue
		}
		maps.Copy(addedByFile[path], lines)
	}
	maps.Copy(shownFiles, taken.shown)
	if len(addedByFile) > 0 {
		silent, unclean, cut := hide.learnFrom(ctx, reader, changed, shownFiles)
		for _, of := range []struct {
			said  string
			files []change.File
		}{{noneFound, silent}, {notRead, unclean}, {readInPart, cut}} {
			if len(of.files) > 0 {
				names := make([]string, len(of.files))
				for i, f := range of.files {
					names[i] = caps.name(f)
				}
				notes = append(notes, change.NamesNote(strings.TrimSuffix(of.said, ": "), names))
			}
		}
	}
	user = hide.again(user, addedByFile)
	notes = append(notes, hide.said()...)
	if len(addedByFile) == 0 {
		// No file could be shown without a key in it.
		return Result{Notes: notes}, nil
	}

	prompt := modelcall.Compose(systemPrompt, user, hide.known)
	if prompt.Caught() {
		notes = append(notes, "something that looks like a secret was still in the text for the code reviewer's model "+
			"after each file was cleaned, so it was hidden there and code beside it may not have been reviewed")
	}
	raw, err := client.Complete(ctx, prompt)
	if err != nil {
		return Result{Notes: notes, Incomplete: true}, err
	}

	entries, ok := parseEntries(raw)
	if !ok {
		// The response was not JSON we could read. Tolerant on the read
		// boundary: rather than blank the feature or trust a guess, the whole
		// response is discarded and the fact is noted, so a malformed answer
		// costs a note and not a false clean pass.
		notes = append(notes, "the code reviewer's model answered with something that was not the "+
			"expected JSON, so no review finding was produced from it")
		return Result{Notes: notes, Incomplete: true}, nil
	}

	// What a model writes is not taken on trust. It saw marks, and a value it wrote
	// all the same must not come back through the report.
	for i := range entries {
		e := &entries[i]
		for _, text := range []*string{&e.Title, &e.Explanation, &e.SuggestedFix} {
			*text = hide.answer(*text)
		}
	}

	// Only now, because until the model has answered nobody has read anything.
	if len(around) > 0 {
		notes = append(notes, fmt.Sprintf(
			"read by the code review with the %d lines around each added line, because the file is large: %s",
			caps.ContextWindow, change.Names(around)))
	}

	findings, dropped := mapEntries(entries, level, addedByFile)
	if note := dropped.note(); note != "" {
		notes = append(notes, note)
	}
	return Result{Findings: findings, Notes: notes, Answered: true}, nil
}

// boundDiff keeps only files that added lines, orders them by how much they
// added (most first, so the highest-signal files are reviewed when the budget is
// tight), and caps the total against the three limits. It returns the files to
// review and any note the capping produced.
func boundDiff(files []change.File, caps Caps) ([]change.File, []string) {
	withAdds := make([]change.File, 0, len(files))
	for _, f := range files {
		if f.Binary || len(f.AddedLines) == 0 {
			continue
		}
		withAdds = append(withAdds, f)
	}
	// Most-added first, and by path second so the order is deterministic when
	// two files added the same number of lines. A deterministic order is what
	// makes the whole reviewer testable and its output diffable run to run.
	// The application's own code comes before source from a folder of tests or
	// documents, or one large fixture would take its room.
	sort.SliceStable(withAdds, func(i, j int) bool {
		if withAdds[i].Aside != withAdds[j].Aside {
			return withAdds[j].Aside
		}
		if len(withAdds[i].AddedLines) != len(withAdds[j].AddedLines) {
			return len(withAdds[i].AddedLines) > len(withAdds[j].AddedLines)
		}
		return withAdds[i].Path < withAdds[j].Path
	})

	var (
		selected   []change.File
		left       []change.File
		lines      int
		bytesTotal int
	)
	total := len(withAdds)
	for i, f := range withAdds {
		if caps.MaxFiles > 0 && len(selected) >= caps.MaxFiles {
			left = append(left, withAdds[i:]...)
			break
		}
		// Take the file whole only if it fits both remaining budgets. A file
		// that would overflow the line or byte budget is dropped rather than
		// half-read: a diff cut mid-file would hand the model a hunk with no
		// context and invite exactly the low-confidence noise this reviewer is
		// built to avoid.
		fileBytes := 0
		for _, al := range f.AddedLines {
			fileBytes += len(al.Text)
		}
		if caps.MaxLines > 0 && lines+len(f.AddedLines) > caps.MaxLines {
			left = append(left, f)
			continue
		}
		if caps.MaxBytes > 0 && bytesTotal+fileBytes > caps.MaxBytes {
			left = append(left, f)
			continue
		}
		selected = append(selected, f)
		lines += len(f.AddedLines)
		bytesTotal += fileBytes
	}

	var notes []string
	if len(left) > 0 {
		notes = append(notes, leftOut(left, caps, fmt.Sprintf(
			"the change was large, so the code reviewer read the %d highest-signal files of %d "+
				"and did not review the rest; a finding's absence on an unreviewed file is not a clean bill. Not reviewed: ",
			len(selected), total)))
	}
	return selected, notes
}

// leftOut says which files found no room. When all of them are source from a
// folder of tests or documents, the application's own code was read, and a line
// that names them is enough. Otherwise it is held, which keeps the change from
// being ready.
func leftOut(files []change.File, caps Caps, held string) string {
	names, mayWait := make([]string, 0, len(files)), true
	for _, f := range files {
		names, mayWait = append(names, caps.name(f)), mayWait && f.MayWait
	}
	if !mayWait {
		return held + change.Names(names)
	}
	return change.NamesNote(
		"not read by the code review, because the change is large and source in a folder of tests or documents comes last", names)
}

// renderContext turns the selected files into the view the model reads: each
// file with line numbers, the lines the change added marked, and the unchanged
// lines around them shown as context so a finding on an added line can be judged
// against the whole file rather than the added line alone.
//
// It returns the rendered text, any notes the rendering produced (a file with an
// added line that is not in the text, a file whose context could not be read, a
// total budget that cut the change short), the files shown only around their
// added lines, and the set of added line numbers per rendered file. That set is
// the drop rule's authority: only a finding on a line the change added survives,
// so widening the model's view to the whole file can never turn a pre existing
// bug into a reported one. A file that was not sent, because the total budget
// was spent before it, is absent from the set, so a finding the model somehow
// returns for it is dropped too. Last come the real names of the files that were sent.
func renderContext(
	ctx context.Context, reader FileReader, hide *hider, files []change.File, caps Caps,
) (string, []string, []string, map[string]map[int]bool, map[string]bool) {
	var b strings.Builder
	b.WriteString(contextLegend)
	var notes, around []string
	addedByFile := make(map[string]map[int]bool, len(files))
	total := 0
	sent := 0
	shownFiles := map[string]bool{}
	for i, f := range files {
		f, ok := hide.open(ctx, reader, f)
		if !ok {
			continue
		}
		seen, places := len(hide.marks), len(hide.places)
		text, windowed, note, err := renderFile(ctx, reader, hide, &f, caps)
		if err != nil {
			hide.refuse(f.Path, err)
			hide.forget(seen, places)
			continue
		}

		// The total context budget. The highest signal file is always sent, even
		// alone over budget, so a review is never cut to nothing; each further
		// file is sent only while the budget holds, and the rest are noted rather
		// than dropped in silence.
		size := len(text) - removedBytes(f)
		if caps.MaxContextBytes > 0 && sent > 0 && total+size > caps.MaxContextBytes {
			hide.forget(seen, places)
			remaining := len(files) - i
			notes = append(notes, leftOut(files[i:], caps, fmt.Sprintf(
				"the change's context did not fit the reviewer's budget, so it reviewed the %d "+
					"highest-signal files and did not send the remaining %d; a finding's absence on "+
					"an unsent file is not a clean bill. Not sent: ", sent, remaining)))
			break
		}

		b.WriteString(text)
		b.WriteByte('\n')
		total += size
		sent++
		addedByFile[f.Path] = spots(f)
		hide.loses(f)
		shownFiles[hide.real] = true
		if note != "" {
			notes = append(notes, note)
		} else if windowed {
			around = append(around, caps.name(f))
		}
	}
	return b.String(), notes, around, addedByFile, shownFiles
}

// contextLegend heads the model's input so it reads the markers the way the
// renderer writes them, and repeats the one rule the whole context feature turns
// on: report only on the added lines.
const contextLegend = "Each file below is shown with its line numbers. A line that begins with \"+ \" was ADDED by this change. A line that begins with \"- \" was REMOVED by this change: it stood there before, it is not in the file any more, and it has no number. A line that begins with two spaces is unchanged context, shown only so you can understand the change. Report ONLY defects that the added (\"+ \") and the removed (\"- \") lines cause; use the surrounding context to decide whether one is wrong. For a removed line give the number of the line that follows it. Of a file that was deleted, or that was only renamed, give 0.\n\n"

// noneFound is said of files made to hold secrets that no rule can read, or whose secrets are
// too short or too plain to be looked for in other files.
const noneFound = "no secret that can be looked for elsewhere was found in a changed file made to hold secrets, so one of them can stand unhidden " +
	"in what the code reviewer's model was shown: "

// notRead is said of any other file whose secrets could not be told from the rest of it.
const notRead = "a changed file could not be searched for secrets, so one that it has or had can stand unhidden " +
	"in what the code reviewer's model was shown: "

// readInPart is said of one that is so large that at most its new lines were searched. When
// the change itself is cut, not even all of those were.
const readInPart = "of a very large changed file at most the new lines were searched for secrets, so one that it has or had " +
	"can stand unhidden in what the code reviewer's model was shown: "

var (
	errHoldsSecrets = errors.New("the file is made to hold secrets")
	errStillHasOne  = errors.New("a secret in the file could not be taken out")
)

// renderFile renders one file for the model. It shows the whole file when it fits
// the per file byte cap, falls back to the added lines with a window of context
// when the file is too large, which windowed reports, and falls back again to the
// added lines alone when the file's content cannot be read at all. The note is
// for a file of which the model does not get all that it should. An error says why
// the file must not be shown. The secrets are taken out of its removed lines in place.
func renderFile(
	ctx context.Context, reader FileReader, hide *hider, file *change.File, caps Caps,
) (text string, windowed bool, note string, err error) {
	content, ok, note := fetchContent(ctx, reader, *file, hide.real)
	if *file, err = hide.removed(ctx, *file, content, ok); err != nil {
		return "", false, "", err
	}
	f, added := *file, addedSet(*file)
	// What was hidden on a line of the change is a part of it that nobody reviewed. That
	// is about the lines it adds: a secret that it takes away is the ordinary case.
	places := len(hide.places)
	if !ok {
		clean, ok := hide.added(ctx, f, addedText(f))
		if !ok {
			return "", false, "", errStillHasOne
		}
		hide.hold(ctx, places, f)
		return renderAddedOnly(clean), false, note, nil
	}
	if isServiceAccount(content) {
		return "", false, "", errStillHasOne
	}
	windowed = caps.MaxFileBytes > 0 && len(content) > caps.MaxFileBytes
	before := splitLines(content)
	// What is hidden goes by the whole file, so a key that begins above the lines that are
	// sent is hidden in them too. What is said about it goes by the lines that are sent.
	if content, ok = hide.file(ctx, f.Path, content, nil); !ok {
		return "", false, "", errStillHasOne
	}
	hide.hold(ctx, places, f)
	if windowed {
		show := inWindow(len(splitLines(content)), spots(f), caps.ContextWindow)
		hide.onlyShown(places, show)
		text = renderWindowed(f, content, added, show)
	} else {
		text = renderWhole(f, content, added)
	}
	if !showsEveryAddedLine(text, asShown(f, before, splitLines(content)), len(before), caps.ContextWindow) {
		note = fmt.Sprintf("the code reviewer was not shown every line that the change adds to %s, "+
			"so a finding's absence there is not a clean bill", f.Path)
	} else if !showsEveryRemovedLine(text, f) {
		note = heldRemoved + f.Path
	}
	return text, windowed, note, nil
}

// asShown is a file with each added line as it reads once its secrets are hidden. A line
// that is not in the content where the change says it is stays as it was, so that it is
// missed.
func asShown(f change.File, before, after []string) change.File {
	f.AddedLines = slices.Clone(f.AddedLines)
	for i, al := range f.AddedLines {
		if n := al.N - 1; n >= 0 && n < min(len(before), len(after)) && strings.TrimSuffix(before[n], "\r") == strings.TrimSuffix(al.Text, "\r") {
			f.AddedLines[i].Text = strings.TrimSuffix(after[n], "\r")
		}
	}
	return f
}

// showsEveryAddedLine looks in the text itself, as the model gets it, for each
// line that the change adds and for the window of lines around it. How the text
// was made does not count, so whatever leaves a line out is noticed here.
func showsEveryAddedLine(text string, f change.File, length, window int) bool {
	if f.LinesTruncated {
		return false
	}
	numbers, added := map[string]bool{}, map[string]bool{}
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if strings.HasPrefix(line, "- ") {
			// It has no number, and its text may look like one.
			continue
		}
		if number, _, ok := strings.Cut(line, ": "); ok && len(number) > 2 {
			numbers[number[2:]] = true
		}
		if strings.HasPrefix(line, "+ ") {
			added[line] = true
		}
	}
	for _, al := range f.AddedLines {
		if !added[fmt.Sprintf("+ %d: %s", al.N, al.Text)] {
			return false
		}
		for n := max(al.N-window, 1); n <= min(al.N+window, length); n++ {
			if !numbers[strconv.Itoa(n)] {
				return false
			}
		}
	}
	return true
}

// fetchContent asks the reader for a file's head side content. A nil reader is
// the no context mode and produces no note. A reader that returns not ok, or an
// error, is a file whose context could not be read, which is noted so the
// narrower review is visible.
func fetchContent(ctx context.Context, reader FileReader, f change.File, real string) (string, bool, string) {
	if reader == nil {
		return "", false, ""
	}
	content, ok, err := reader.FullFile(ctx, real)
	if err != nil {
		return "", false, fmt.Sprintf(
			"the code reviewer could not read the full contents of %s, so it reviewed that file's "+
				"added lines without surrounding context, because reading it failed", f.Path)
	}
	if !ok {
		return "", false, fmt.Sprintf(
			"the code reviewer could not read the full contents of %s, so it reviewed that file's "+
				"added lines without surrounding context", f.Path)
	}
	return content, true, ""
}

// renderWhole shows every line of the file, the added ones marked. The line
// number is the file's own, so a finding names a line the author can open, and
// the marker is what tells the model which lines it may report on.
func renderWhole(f change.File, content string, added map[int]bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "FILE: %s (%s)\n", f.Path, statusOf(f))
	gone := removedAt(f)
	if f.LinesTruncated {
		b.WriteString("  (this file added more lines than the reviewer marks; some added lines below are shown as context)\n")
	}
	lines := splitLines(content)
	for i, ln := range lines {
		gone.writeUpTo(&b, i+1)
		writeLine(&b, i+1, ln, added[i+1])
	}
	gone.writeRest(&b)
	return b.String()
}

// inWindow says of each line of a file of n lines, from 1, if it is shown: the changed
// ones and the lines around each. Changed are the added lines, and those on either side
// of one that is gone.
func inWindow(n int, changed map[int]bool, window int) []bool {
	show := make([]bool, n+1)
	for a := range changed {
		if a < 1 || a > n {
			continue
		}
		lo, hi := a-window, a+window
		if lo < 1 {
			lo = 1
		}
		if hi > n {
			hi = n
		}
		for k := lo; k <= hi; k++ {
			show[k] = true
		}
	}
	return show
}

// renderWindowed shows the added lines of a file too large to show whole, each
// with window unchanged lines on either side, and a gap marker where lines were
// left out. The added markers still come from the diff, so the model sees which
// lines it may report on even in the trimmed view.
func renderWindowed(f change.File, content string, added map[int]bool, show []bool) string {
	lines := splitLines(content)
	n := len(lines)
	var b strings.Builder
	fmt.Fprintf(&b, "FILE: %s (%s)\n", f.Path, statusOf(f))
	prev := false
	gone := removedAt(f)
	for i := 1; i <= n; i++ {
		if !show[i] {
			if prev {
				b.WriteString("  ...\n")
			}
			prev = false
			continue
		}
		gone.writeUpTo(&b, i)
		writeLine(&b, i, lines[i-1], added[i])
		prev = true
	}
	gone.writeRest(&b)
	return b.String()
}

// renderAddedOnly shows a file's added lines alone, the view the reviewer had
// before whole file context, used when a file's content cannot be read. The
// added lines carry the same marker so the model's rule does not change with the
// available context.
func renderAddedOnly(f change.File) string {
	var b strings.Builder
	fmt.Fprintf(&b, "FILE: %s (%s)\n", f.Path, statusOf(f))
	if f.LinesTruncated {
		b.WriteString("  (the added lines below are a prefix; this file's diff was truncated)\n")
	}
	gone := removedAt(f)
	for _, al := range f.AddedLines {
		gone.writeUpTo(&b, al.N)
		writeLine(&b, al.N, al.Text, true)
	}
	gone.writeRest(&b)
	return b.String()
}

// writeLine writes one numbered line with the marker that says whether the
// change added it: "+ " for an added line, two spaces for context.
func writeLine(b *strings.Builder, n int, text string, isAdded bool) {
	marker := "  "
	if isAdded {
		marker = "+ "
	}
	fmt.Fprintf(b, "%s%d: %s\n", marker, n, text)
}

// addedSet is the set of new file line numbers a change added to a file, which
// marks the rendered lines and is the drop rule's authority for which lines a
// finding may sit on.
func addedSet(f change.File) map[int]bool {
	set := make(map[int]bool, len(f.AddedLines))
	for _, al := range f.AddedLines {
		set[al.N] = true
	}
	return set
}

// statusOf is the file's status, defaulting to modified when the diff carried
// none, so the model always sees what happened to the path.
func statusOf(f change.File) string {
	switch {
	case f.Gone != "":
		return f.Gone
	case f.Status == "":
		return "modified"
	case f.Status == change.StatusRenamed && f.OldPath != "":
		return "renamed from " + f.OldPath
	}
	return string(f.Status)
}

// splitLines splits file content into its lines, dropping the empty trailing
// element a final newline produces so the last real line keeps its own number.
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	lines := strings.Split(s, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

// mapEntries turns the model's parsed entries into findings at the caller's
// level, dropping the malformed and deduplicating the rest.
//
// Strict on what an entry must carry (a title and a file), tolerant of what it
// may get wrong (an unknown category becomes correctness, a missing or zero line
// drops the line from Where rather than the whole entry). One bad element must
// never blank the feature: a single unreadable entry is skipped and the rest
// stand, the same discipline the read boundary uses everywhere.
//
// addedByFile is the drop rule that keeps whole file context honest. The model
// now sees unchanged code around the added lines, so it could report a pre
// existing defect the change did not introduce. Only a line the change added is
// eligible for a finding, or one beside a line it removed: an entry on a file that was not sent is dropped, and
// an entry on a line the change did not add, a context line, is dropped, so
// widening the model's view can never widen what it may flag. An entry with no
// line stays a file level finding, because it names no context line to have been
// read off.
func mapEntries(entries []rawFinding, level report.Level, addedByFile map[string]map[int]bool) ([]report.Finding, droppedEntries) {
	seen := map[string]bool{}
	var out []report.Finding
	var dropped droppedEntries
	for _, e := range entries {
		title := strings.TrimSpace(e.Title)
		file := strings.TrimSpace(e.File)
		if title == "" || file == "" {
			// Nothing to point a reader at. Dropped, not guessed.
			dropped.unplaced++
			continue
		}
		added, sent := addedByFile[file]
		if !sent {
			// A file the reviewer did not send the model. A finding on it cannot
			// be trusted, so it is dropped rather than reported on code the model
			// was never shown.
			dropped.unsent++
			continue
		}
		line := int(e.Line)
		if added == nil {
			// The file is gone or only has another name, so it has no line to point
			// at. A finding about it is about the file, whatever line it names.
			line = 0
		}
		if line > 0 && !added[line] {
			// The finding sits on a context line the change did not add. Dropped:
			// the reviewer reports only what the change introduced, and the extra
			// context is there to judge the added lines, not to be flagged itself.
			dropped.context++
			continue
		}
		category := strings.ToLower(strings.TrimSpace(e.Category))
		if !knownCategories[category] {
			category = categoryCorrectness
		}
		rule := "review." + category

		where := file
		if line > 0 {
			where = fmt.Sprintf("%s:%d", file, line)
		}

		key := rule + "\x00" + where + "\x00" + strings.ToLower(title)
		if seen[key] {
			continue
		}
		seen[key] = true

		out = append(out, report.Finding{
			Rule:   rule,
			Level:  level,
			Title:  clip(title, 200),
			Detail: clip(strings.TrimSpace(e.Explanation), 800),
			Fix:    clip(strings.TrimSpace(e.SuggestedFix), 800),
			Count:  1,
			Where:  where,
		})
	}
	return out, dropped
}

// droppedEntries counts the entries the model returned that mapEntries did not
// keep, by why.
type droppedEntries struct {
	unplaced, unsent, context int
}

// note says what was dropped, or nothing when nothing was. Without it a review
// whose every entry was dropped read exactly like a model that found nothing,
// and an entry dropped because the model named no file, or a file it was never
// shown, is the model misbehaving rather than the change being clean. Only
// counts go in it, never the dropped entries' words.
func (d droppedEntries) note() string {
	var parts []string
	if d.unplaced > 0 {
		parts = append(parts, plural(d.unplaced, "named no file or title"))
	}
	if d.unsent > 0 {
		parts = append(parts, plural(d.unsent, "named a file it was not shown"))
	}
	if d.context > 0 {
		parts = append(parts, plural(d.context, "sat on a line the change did not add"))
	}
	if len(parts) == 0 {
		return ""
	}
	return "the code reviewer's model returned findings that were left out: " + strings.Join(parts, "; ")
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return fmt.Sprintf("%d %s", n, what)
}

// clip bounds a string a model produced, so one verbose finding cannot fill the
// report. Runes, not bytes, so a multibyte character is never cut in half.
func clip(s string, limit int) string {
	if limit <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return strings.TrimSpace(string(r[:limit])) + "..."
}

// addedText is the lines that a change added to a file, one on each line.
func addedText(f change.File) string {
	all := make([]string, len(f.AddedLines))
	for i, al := range f.AddedLines {
		all[i] = strings.ReplaceAll(al.Text, "\n", " ")
	}
	return strings.Join(all, "\n")
}

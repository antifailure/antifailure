package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/samepage"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/internal/urlshape"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// pagesNotCompared opens the note of a run that did not compare. gaps.go knows it.
const pagesNotCompared = "The pages were not compared with the version before this change. "

// pageCheck compares what the pages say with what they said before the change, in the
// base twin of the same run.
type pageCheck struct {
	both *env.SamePages
	// got is the comparison, and not why there is none.
	got *samepage.Result
	not string
	// leftover is what could not be removed of a base that stayed for one more look.
	leftover []env.Leftover
}

// newPageCheck begins it when there will be a base twin made for this run.
func newPageCheck(ctx context.Context, wanted bool) (pageCheck, context.Context) {
	if !wanted {
		return pageCheck{}, ctx
	}
	both, ctx := env.NewSamePages(ctx)
	return pageCheck{both: both}, ctx
}

func (p *pageCheck) read(ctx context.Context, o copyTarget, runner string) {
	p.both.Hand(o.ReadPages(ctx, env.PageReading{RunnerPath: runner}))
}

// compare holds the two copies to each other when both were read, and opens each page that
// differs once more in both. The change was read before the base, at an earlier point of its life.
func (p *pageCheck) compare(ctx context.Context, e *Env, o copyTarget, runner string, held *heldBaseline) {
	if p.both.Err == nil && p.both.Change == nil {
		return
	}
	for _, err := range []error{p.both.Err, p.both.BaseErr} {
		if err != nil {
			e.Out.Printf("  %s The pages could not be read: %s\n", e.Out.S(StyleWarn, SymbolWarn), reasonCleaner(e)(err.Error()))
		}
	}
	if p.not = p.notComparable(held); p.not != "" {
		return
	}
	got := samepage.Compare(p.both.Change, p.both.Base)
	if again := got.Again(); len(again) > 0 {
		later, laterBase := p.both.Again(ctx, o, runner, again)
		got.Confirm(p.both.Change, p.both.Base, later, laterBase)
	}
	p.got = &got
}

// findings writes the comparison into the run and returns the problems. inspected are
// what the inspection of the interface found, and none of them is said twice.
func (p *pageCheck) findings(
	ctx context.Context, e *Env, run *report.Run, m *schema.Manifest, gate report.Policy, inspected []report.Finding,
) []report.Finding {
	clean := cleanerFor(e)
	if p.not != "" {
		run.Notes = append(run.Notes, pagesNotCompared+clean(p.not))
	}
	if p.got == nil {
		return nil
	}
	found, empty := pageProblems(m, gate, clean, p.got.Problems, inspected)
	note := comparedPages(p.both, *p.got, gate.UI == report.LevelFail)
	for _, one := range p.unfinished(m) {
		switch {
		case gate.UI != report.LevelFail:
			// The project lets nothing about its pages stop a merge.
			note += " " + one.Check + ": " + one.Reason
		case !slices.Contains(run.Unfinished, one):
			run.Unfinished = append(run.Unfinished, one)
		}
	}
	inProject := labelsOf(ctx, projectRoot(e))
	for _, q := range append(empty, p.got.Questions...) {
		q.Named = q.Named && inProject(q.Label)
		if !slices.ContainsFunc(found, func(f report.Finding) bool { return f.Where == q.Page }) {
			run.PageChanges = append(run.PageChanges, q)
		}
	}
	run.Notes = append(run.Notes, clean(note))
	return found
}

// labelsOf answers whether a label stands in the files of the project as a whole text of its
// own, between tags or in quotes, translations as well. The head of a column can be somebody
// as easily as a word of the app, and a name such as Mark is a word in many files. Only a text
// of the app may be shared. Without an answer from git it is not one.
func labelsOf(ctx context.Context, root string) func(string) bool {
	known := map[string]bool{}
	return func(label string) bool {
		is, asked := known[label]
		if !asked && label != "" {
			_, err := projectgit.Output(ctx, root, "grep", "-F", "-I", "-q", "-e", ">"+label+"<", "-e", `"`+label+`"`, "-e", "'"+label+"'")
			is = err == nil
			known[label] = is
		}
		return is
	}
}

// unfinished is what the comparison began and could not judge, for a reason that is not a
// limit of our own.
func (p *pageCheck) unfinished(m *schema.Manifest) (out []report.Unfinished) {
	for _, f := range p.got.Unsure {
		if !accepts(m.UI, f.Kind, f.Where) {
			out = append(out, report.Unfinished{Check: "The page " + urlshape.Public(f.Where) + " could not be judged",
				Reason: f.Detail + " Before this change it was well both times."})
		}
	}
	for _, who := range slices.Sorted(maps.Keys(p.both.Change.Absent)) {
		if _, before := p.both.Base.Absent[who]; !before {
			out = append(out, report.Unfinished{Check: "The pages of " + who + " were not compared",
				Reason: who + " could not sign in with this change, and could before."})
		}
	}
	for _, at := range slowedDown(p.both) {
		if len(at.Left) > 0 {
			out = append(out, report.Unfinished{Check: "The pages were not all compared",
				Reason: at.why + " Nobody saw these kinds of page: " + firstOf(at.Left) + "."})
		}
	}
	return out
}

type slowed struct {
	samepage.Slowed
	why string
}

// slowedDown is where the app asked us to slow down, in each copy and for each person.
func slowedDown(both *env.SamePages) (out []slowed) {
	for _, at := range []struct {
		of   map[string]samepage.Slowed
		side string
	}{{both.Change.TooFast, "with"}, {both.Base.TooFast, "without"}} {
		for _, who := range slices.Sorted(maps.Keys(at.of)) {
			s, as := at.of[who], ""
			if who != "" {
				as = " as " + who
			}
			out = append(out, slowed{s, fmt.Sprintf("The app %s this change asked us to slow down at %s (HTTP 429), so no more pages were opened%s: %d.",
				at.side, urlshape.Public(urlshape.Reduce(s.Page)), as, len(s.Left)+s.More)})
		}
	}
	return out
}

// pageProblems writes the problems as findings, and the lists nobody can judge as
// questions, without those somebody accepted.
func pageProblems(
	m *schema.Manifest, gate report.Policy, clean func(string) string, problems []samepage.Problem, inspected []report.Finding,
) (found []report.Finding, empty []report.PageChange) {
	for _, f := range problems {
		where := f.Where
		if gate.UI == report.LevelIgnore || accepts(m.UI, f.Kind, where) {
			continue
		}
		if f.Undecided {
			one := report.PageChange{Kind: report.PageListEmpty, Page: where, Person: f.Person, Rows: f.Rows, Of: f.Rows, Words: clean(f.Quoted)}
			warns := "rows_missing"
			if f.Kind == "page_lost" {
				one.Kind, one.What, warns = report.PageAlmostEmpty, "has almost no text now", "page"
			}
			if gate.UI != report.LevelFail {
				one.Kind = warns
			}
			if !slices.ContainsFunc(empty, func(o report.PageChange) bool { return o.Page == where && o.Words == one.Words }) {
				empty = append(empty, one)
			}
			continue
		}
		if slices.ContainsFunc(found, func(o report.Finding) bool {
			return o.Rule == uiinspect.RulePrefix+f.Kind && o.Where == where
		}) || strings.HasPrefix(f.Kind, "page_") && slices.ContainsFunc(inspected, func(o report.Finding) bool {
			return o.Level == report.LevelFail && !o.NotChecked && o.Where != "" && o.Where == urlshape.Reduce(f.Address)
		}) {
			continue
		}
		detail := f.Detail
		if f.Person != "" {
			detail += " It was opened as " + f.Person + "."
		}
		found = append(found, report.Finding{
			FromPage: true, NewHere: true, Rule: uiinspect.RulePrefix + f.Kind, Level: gate.UI, Title: f.Title,
			Detail: detail, Quoted: clean(f.Quoted), Where: where, Count: 1,
			Fix: fmt.Sprintf("Look at what this change does to %s. If it is meant, add kind %s, path %s and a reason under ui.ignore in antifailure.yaml.",
				where, f.Kind, where),
		})
	}
	return found, empty
}

func accepts(ui *schema.UI, kind, where string) bool {
	if ui == nil {
		return false
	}
	_, known := uiinspect.Ignored([]uiinspect.Finding{{Kind: kind, URL: where}}, ui.Ignore)
	return len(known) > 0
}

// notComparable says why the two copies say nothing about the change, or nothing. The
// errors are for the person at the terminal, because one can quote somebody's data.
func (p *pageCheck) notComparable(held *heldBaseline) string {
	base := held.tried
	switch {
	case errors.Is(held.err, env.ErrBaselineSameCommit):
		return "This change and the base branch are the same commit."
	case p.both.Err != nil:
		return "The pages could not be read with the change: " + env.ShortCause(p.both.Err) + "."
	case held.skipped != "":
		return "The version before this change was not started, because " + held.skipped + "."
	case base != nil && base.Settings != "":
		return "The version before this change would have run with other settings: " + base.Settings + "."
	case base != nil && (base.SameCode != "" || len(base.Published) > 0):
		// Whatever is wrong is then wrong in both.
		return "The comparison would say nothing, because " + cmp.Or(base.SameCode, sameImage(base.Published)) + "."
	case p.both.BaseErr != nil:
		return "The pages could not be read without the change: " + env.ShortCause(p.both.BaseErr) + "."
	case p.both.Base == nil && held.err != nil:
		return "The version before this change could not be measured: " + env.ShortCause(held.err) + "."
	case p.both.Base == nil:
		return "No page could be opened."
	case base == nil:
		// The pages were read, and nobody can say with which settings.
		return "The version before this change could not be measured to its end."
	}
	return ""
}

// firstOf is how many there are, with the first names. A note is for everybody to read.
func firstOf(names []string) string {
	seen := []string{}
	for _, n := range names {
		if n = urlshape.Public(urlshape.Reduce(n)); !slices.Contains(seen, n) {
			seen = append(seen, n)
		}
	}
	more := ""
	if len(seen) > 3 {
		seen, more = seen[:3], " and more"
	}
	return fmt.Sprintf("%d (%s%s)", len(names), strings.Join(seen, ", "), more)
}

// comparedPages is the size of the comparison, with what was left out. A strict project is
// not ready when nothing at all was compared.
func comparedPages(both *env.SamePages, got samepage.Result, strict bool) string {
	var b strings.Builder
	switch {
	case got.Pages == 0 && strict:
		b.WriteString(pagesNotCompared + "Not one of them could be.")
	case got.SameRows:
		fmt.Fprintf(&b, "Pages compared with the version before this change, over the same data: %d.", got.Pages)
	default:
		fmt.Fprintf(&b, "Pages compared with the version before this change: %d. Nobody could show that both had the same data, "+
			"so a difference can come from that.", got.Pages)
	}
	for _, why := range slices.Sorted(maps.Keys(got.Skipped)) {
		fmt.Fprintf(&b, " Not compared, because they %s: %s.", why, firstOf(got.Skipped[why]))
	}
	if len(got.Healed) > 0 {
		names := make([]string, 0, len(got.Healed))
		for _, p := range got.Healed {
			names = append(names, p.Where)
		}
		fmt.Fprintf(&b, " Not well when the copy had just started, and well both times later: %s.", firstOf(names))
	}
	if left := both.Change.Left; len(left) > 0 {
		fmt.Fprintf(&b, " Not opened, because the number of pages and the time have a limit: %s.", firstOf(left))
	}
	if n := both.Change.Alike; n > 0 {
		fmt.Fprintf(&b, " More pages of a kind that was opened: %d.", n)
	}
	if left := both.Change.LeftPeople; len(left) > 0 {
		fmt.Fprintf(&b, " Nobody opened a page as %s, because only a few people sign in.", strings.Join(left, ", "))
	}
	for _, at := range slowedDown(both) {
		if len(at.Left) == 0 {
			b.WriteString(" " + at.why)
		}
	}
	if got.Moving > 0 {
		fmt.Fprintf(&b, " Places left out, because they changed between two readings or the difference was not the same later: %d. A real change can be among them.", got.Moving)
	}
	if got.Unseen > 0 {
		fmt.Fprintf(&b, " Differences not told, because the pages could not be opened once more: %d.", got.Unseen)
	}
	if got.Reworded > 0 {
		fmt.Fprintf(&b, " Places with other words, not judged: %d.", got.Reworded)
	}
	for _, who := range slices.Sorted(maps.Keys(both.Change.Absent)) {
		if _, before := both.Base.Absent[who]; before {
			fmt.Fprintf(&b, " %s could not sign in on either side, so no page was opened as them.", who)
		}
	}
	for _, who := range slices.Sorted(maps.Keys(both.Base.Absent)) {
		if _, here := both.Change.Absent[who]; !here {
			fmt.Fprintf(&b, " %s could not sign in without this change, so no page of theirs was compared.", who)
		}
	}
	return b.String()
}

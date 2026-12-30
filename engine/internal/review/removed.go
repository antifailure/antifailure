package review

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
)

// heldRemoved keeps the change from being called ready.
const heldRemoved = "the code reviewer was not shown every line that the change takes away, so a finding's absence there is not a clean bill. Not shown: "

// heldRenames does the same for files that only have another name. Where a file
// lies can decide who may call it.
const heldRenames = "the code reviewer was not told of every file that the change renames, so a finding's absence there is not a clean bill. Not named: "

// takeAway shows the files that only lose lines, as far as the part has room for them.
// A guard that is gone is as much a change as a new line, and taking it away adds
// nothing. It returns the files that found no room.
func (p *portion) takeAway(ctx context.Context, reader FileReader, hide *hider, files []change.File, caps Caps) (over []change.File) {
	room := caps.MaxRemovedBytes - p.removed
	fits := func(size int) bool { return caps.MaxRemovedBytes <= 0 || size <= room }
	var b strings.Builder
	for _, f := range files {
		if !fits(removedBytes(f)) {
			over = append(over, f)
			continue
		}
		before := hide.now()
		shown, ok := hide.open(ctx, reader, f)
		if !ok {
			continue
		}
		was := hide.now()
		text, note, err := renderLoss(ctx, reader, hide, &shown, caps)
		if err != nil {
			hide.back(was)
			hide.refuse(shown.Path, err)
			continue
		}
		if !fits(len(text)) || !showsEveryRemovedLine(text, shown) {
			hide.back(before)
			over = append(over, f)
			continue
		}
		room -= len(text)
		b.WriteString(text + "\n")
		p.names = append(p.names, caps.name(f))
		p.mayName(shown)
		p.shown = append(p.shown, f.Path)
		if note != "" {
			p.notes = append(p.notes, note)
		}
	}
	p.text += b.String()
	return over
}

// rename lists the files that only have another name.
func (p *portion) rename(ctx context.Context, hide *hider, files []change.File) {
	var b strings.Builder
	for _, f := range files[:min(len(files), maxRenames)] {
		f, ok := hide.named(ctx, f)
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "FILE: %s (renamed from %s, with nothing changed in it)\n", f.Path, f.OldPath)
		p.names = append(p.names, f.Path)
		p.mayName(change.File{Path: f.Path, Status: change.StatusDeleted})
	}
	if len(files) > maxRenames {
		fmt.Fprintf(&b, "%d more files were renamed.\n", len(files)-maxRenames)
	}
	p.text += b.String()
}

// maxRenames is how many files that only have another name are listed. A folder
// that moves is ordinary, and one line for each file takes little room.
const maxRenames = 1000

// renderLoss shows a file that only loses lines, with what is around them now.
// Of a file that is gone there is nothing around them. The secrets are taken out of
// the file in place.
func renderLoss(ctx context.Context, reader FileReader, hide *hider, f *change.File, caps Caps) (text, note string, err error) {
	content, ok := "", false
	if f.Status != change.StatusDeleted {
		content, ok, note = fetchContent(ctx, reader, *f, hide.real)
	}
	if *f, err = hide.removed(ctx, *f, content, ok); err != nil {
		return "", "", err
	}
	if !ok {
		return renderAddedOnly(*f), note, nil
	}
	if isServiceAccount(content) {
		return "", "", errHoldsSecrets
	}
	noted := len(hide.places)
	if content, ok = hide.file(ctx, f.Path, content, nil); !ok {
		return "", "", errStillHasOne
	}
	show := inWindow(len(splitLines(content)), spots(*f), caps.ContextWindow)
	hide.onlyShown(noted, show)
	text = renderWindowed(*f, content, nil, show)
	return text, "", nil
}

func removedBytes(f change.File) int {
	n := 0
	for _, l := range f.RemovedLines {
		n += len(l.Text) + len("- \n")
	}
	return n
}

// spots are the lines that a finding may name: those that the change adds, and
// the ones on either side of what it takes away. Of a file that is gone there is
// none, which nil says, and a finding names the file.
func spots(f change.File) map[int]bool {
	if f.Status == change.StatusDeleted {
		return nil
	}
	set := addedSet(f)
	for _, l := range f.RemovedLines {
		set[l.At], set[l.At-1] = true, true
	}
	return set
}

// showsEveryRemovedLine looks for each of them in the text that is sent.
func showsEveryRemovedLine(text string, f change.File) bool {
	shown := map[string]int{}
	for _, line := range strings.Split(text, "\n") {
		shown[line]++
	}
	for _, l := range f.RemovedLines {
		line := "- " + l.Text
		if shown[line]--; shown[line] < 0 {
			return false
		}
	}
	return true
}

// losses writes the removed lines where they stood.
type losses struct{ lines []change.RemovedLine }

func removedAt(f change.File) *losses {
	lines := slices.Clone(f.RemovedLines)
	slices.SortStableFunc(lines, func(a, b change.RemovedLine) int { return cmp.Compare(a.At, b.At) })
	return &losses{lines}
}

func (l *losses) writeUpTo(b *strings.Builder, n int) {
	for len(l.lines) > 0 && l.lines[0].At <= n {
		b.WriteString("- " + l.lines[0].Text + "\n")
		l.lines = l.lines[1:]
	}
}

// writeRest writes what stood behind the last line.
func (l *losses) writeRest(b *strings.Builder) { l.writeUpTo(b, math.MaxInt) }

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

// takenAway is what the model is shown of what a change removes.
type takenAway struct {
	// inside are the files whose removed lines stand among the added ones.
	inside map[string]bool
	// text shows the others, and the renames. spots are the lines in them that a
	// finding may name.
	text  string
	spots map[string]map[int]bool
	notes []string
	// shown are the real names of the files in text, and files are those files.
	shown map[string]bool
	files []change.File
}

// boundRemoved decides which files are shown with what they lose. A guard that is
// gone is as much a change as a new line, and taking it away adds nothing.
func boundRemoved(ctx context.Context, reader FileReader, hide *hider, files, selected []change.File, caps Caps) takenAway {
	out := takenAway{inside: map[string]bool{}, spots: map[string]map[int]bool{}, shown: map[string]bool{}}
	adds := map[string]bool{}
	for _, f := range selected {
		adds[f.Path] = true
	}
	var lose, left []change.File
	for _, f := range files {
		switch {
		case !f.RemovedCut && len(f.RemovedLines) == 0:
		case len(f.AddedLines) > 0 && !adds[f.Path]:
			// It found no room for what it adds, and is named for that.
		case f.RemovedCut:
			left = append(left, f)
		default:
			lose = append(lose, f)
		}
	}
	// The application's own code first, and then the small ones. One large file
	// that is deleted must not hide a guard that is gone from another.
	slices.SortStableFunc(lose, func(a, b change.File) int {
		return cmp.Or(ownFirst(a, b), cmp.Compare(removedBytes(a), removedBytes(b)), cmp.Compare(a.Path, b.Path))
	})
	var b strings.Builder
	room := caps.MaxRemovedBytes
	fits := func(size int) bool { return caps.MaxRemovedBytes <= 0 || size <= room }
	for _, f := range lose {
		if !fits(removedBytes(f)) {
			left = append(left, f)
			continue
		}
		if adds[f.Path] {
			out.inside[f.Path] = true
			room -= removedBytes(f)
			continue
		}
		shown, ok := hide.open(ctx, reader, f)
		if !ok {
			continue
		}
		seen, places := len(hide.marks), len(hide.places)
		text, note, err := renderLoss(ctx, reader, hide, &shown, caps)
		if err == nil && fits(len(text)) && showsEveryRemovedLine(text, shown) {
			room -= len(text)
			b.WriteString(text + "\n")
			out.spots[shown.Path] = spots(shown)
			out.shown[hide.real] = true
			out.files = append(out.files, shown)
			if note != "" {
				out.notes = append(out.notes, note)
			}
			continue
		}
		hide.forget(seen, places)
		if err != nil {
			hide.refuse(shown.Path, err)
		} else {
			left = append(left, f)
		}
	}
	if len(left) > 0 {
		out.notes = append(out.notes, leftOut(left, caps, heldRemoved))
	}
	var renames []change.File
	for _, f := range files {
		if f.Status == change.StatusRenamed && f.OldPath != "" && f.Added+f.Removed == 0 {
			renames = append(renames, f)
		}
	}
	slices.SortStableFunc(renames, func(a, b change.File) int {
		return cmp.Or(ownFirst(a, b), cmp.Compare(a.Path, b.Path))
	})
	for _, f := range renames[:min(len(renames), maxRenames)] {
		f, ok := hide.named(ctx, f)
		if !ok {
			continue
		}
		fmt.Fprintf(&b, "FILE: %s (renamed from %s, with nothing changed in it)\n", f.Path, f.OldPath)
		out.spots[f.Path] = nil
	}
	if len(renames) > maxRenames {
		fmt.Fprintf(&b, "%d more files were renamed.\n", len(renames)-maxRenames)
		out.notes = append(out.notes, leftOut(renames[maxRenames:], caps, heldRenames))
	}
	out.text = b.String()
	return out
}

// maxRenames is how many files that only have another name are listed. A folder
// that moves is ordinary, and one line for each file takes little room.
const maxRenames = 1000

// inline are the files as they are rendered, without the removed lines of those
// that found no room for them.
func (t takenAway) inline(files []change.File) []change.File {
	files = slices.Clone(files)
	for i := range files {
		if !t.inside[files[i].Path] {
			files[i].RemovedLines = nil
		}
	}
	return files
}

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

// ownFirst puts the application's own code before source from elsewhere.
func ownFirst(a, b change.File) int {
	switch {
	case a.Aside == b.Aside:
		return 0
	case a.Aside:
		return 1
	}
	return -1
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

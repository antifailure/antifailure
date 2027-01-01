package change

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"slices"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// readTakenAway finds the files that the code review read before this change and
// does not read after it, because their new name is one that nobody reads. The
// diff shows only what was edited, so what such a file held is read in full. That
// is what the change took away. assignReaders and settleLinks come first.
//
// A file that is named as unread is left out, because it is held already. So is
// one that became a link.
func readTakenAway(ctx context.Context, dir string, files []File, rules *schema.Change, perFile, inAll int) {
	wanted := map[string][]int{}
	var blobs []string
	for i := range files {
		f := &files[i]
		f.gone = nil
		if f.oldBlob == "" || f.Hides || f.ReadBy(CodeReview) {
			continue
		}
		was := readersOf(f.before(), f.WasScript, rules)
		if !slices.Contains(was, CodeReview) {
			continue
		}
		// Until its contents arrive.
		f.gone = &File{Path: f.before(), Status: StatusDeleted, Kind: KindFile, For: was, RemovedCut: true,
			Aside: len(readersByRule(f.before(), rules)) == 0, Gone: "it is now " + f.Path + ", where no check reads it as code", Opaque: f.Opaque}
		f.gone.MayWait = f.gone.Aside && mayWait(f.gone.Path)
		if wanted[f.oldBlob] == nil {
			blobs = append(blobs, f.oldBlob)
		}
		wanted[f.oldBlob] = append(wanted[f.oldBlob], i)
	}
	lines := 0
	catFile(ctx, dir, "--batch", blobs, func(blob string, n int, in *bufio.Reader) error {
		if n > perFile || n > inAll {
			_, err := in.Discard(n)
			return err
		}
		inAll -= n
		raw := make([]byte, n)
		if _, err := io.ReadFull(in, raw); err != nil {
			return err
		}
		rows := bytes.Count(raw, []byte("\n"))
		if rows > MaxFileLines || lines+rows > MaxDiffLines {
			return nil
		}
		lines += rows
		for _, i := range wanted[blob] {
			g := files[i].gone
			text, wide := TextOf(g.Path, raw)
			if !wide {
				text = string(raw)
			}
			if !wide && bytes.IndexByte(raw, 0) >= 0 {
				continue
			}
			g.RemovedCut = false
			for _, l := range linesBetween("", text) {
				g.RemovedLines = append(g.RemovedLines, RemovedLine{At: 1, Text: l.Text})
			}
			g.Removed = len(g.RemovedLines)
		}
		return nil
	})
}

// For are the files that r reads, with those of which something is gone. A file
// that is somewhere else now is listed under the name it had.
func For(files []File, r Reader) []File {
	var out []File
	for _, f := range WithRemoved(files) {
		if f.ReadBy(r) {
			out = append(out, f)
		}
	}
	return out
}

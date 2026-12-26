package change

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"path"
	"strings"
	"unicode/utf16"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// TextOf is a file that Windows wrote in UTF-16 as the text it is. It answers no
// for a file that holds no zero byte, which is read as it lies, and for one that
// somebody else could read differently.
//
// The mark in front does not make it so. A shell passes over a mark and over zero
// bytes, and runs what is left, which would be shown here as Chinese or as a
// remark. So it is only text in the languages whose tools go by the mark, and in
// lists that no shell runs. Every other file stays as it is and is named. Of the
// languages a long row of pairs that are two letters as well is refused, and of the
// lists one pair.
func TextOf(p string, raw []byte) (string, bool) {
	var order binary.ByteOrder
	switch {
	case bytes.HasPrefix(raw, []byte{0xff, 0xfe}):
		order = binary.LittleEndian
	case bytes.HasPrefix(raw, []byte{0xfe, 0xff}):
		order = binary.BigEndian
	default:
		return "", false
	}
	ending := strings.ToLower(path.Ext(p))
	language := hasExt(ending, ".ps1", ".psm1", ".cs", ".vb", ".fs", ".fsx", ".ts", ".tsx", ".mts", ".cts")
	if !language && ending != ".sql" && !pythonPackages(p, strings.ToLower(path.Base(p)), ending) {
		return "", false
	}
	if len(raw)%2 != 0 || bytes.IndexByte(raw, 0) < 0 {
		return "", false
	}
	most := 0
	if language {
		most = 15
	}
	rows, units, row := 1, make([]uint16, 0, len(raw)/2), 0
	for i := 2; i < len(raw); i += 2 {
		if row++; !isLetter(raw[i]) || !isLetter(raw[i+1]) {
			row = 0
		}
		u := order.Uint16(raw[i:])
		if u == '\n' {
			rows++
		}
		if u == 0 || row > most || rows > MaxFileLines {
			return "", false
		}
		units = append(units, u)
	}
	text := string(utf16.Decode(units))
	// Half a character is written as this one, and so is nothing that is whole.
	if strings.ContainsRune(text, '\uFFFD') {
		return "", false
	}
	return text, true
}

// isLetter reports a byte that stands for something by itself in plain text.
func isLetter(b byte) bool { return b >= ' ' && b <= '~' || b == '\t' || b == '\n' || b == '\r' }

// readBytes looks at the files that hold bytes which are not text, and finds
// the one kind that is no surprise: text in UTF-16, which is then read. Every other
// one stays as it is and is named, also a piece of a video that ends in .ts. Whoever
// writes a file chooses its bytes, so none of them can prove that it is no source.
func readBytes(ctx context.Context, dir string, files []File, rules *schema.Change, perFile, inAll int) {
	var wanted []int
	var blobs []string
	asked := map[string]bool{}
	marked := map[string][]byte{}
	add := func(blob string) {
		if blob != "" && !asked[blob] {
			asked[blob] = true
			blobs = append(blobs, blob)
		}
	}
	for i, f := range files {
		if (!f.Binary || f.Kind != KindFile) && !f.wasBinary || len(f.readers(rules)) == 0 {
			continue
		}
		wanted = append(wanted, i)
		add(f.blob)
		add(f.oldBlob)
	}
	catFile(ctx, dir, "--batch", blobs, func(blob string, n int, in *bufio.Reader) error {
		first, err := in.Peek(min(n, 3))
		if err != nil {
			return err
		}
		body := io.LimitReader(in, int64(n))
		if (bytes.HasPrefix(first, []byte{0xff, 0xfe}) || bytes.HasPrefix(first, []byte{0xfe, 0xff})) && n <= perFile && n <= inAll {
			inAll -= n
			text := make([]byte, n)
			if _, err := io.ReadFull(body, text); err != nil {
				return err
			}
			marked[blob] = text
		}
		_, err = io.Copy(io.Discard, body)
		return err
	})
	for _, i := range wanted {
		f := &files[i]
		was, wasText := "", false
		if f.oldBlob != "" {
			was, wasText = TextOf(f.before(), marked[f.oldBlob])
		}
		// A check that has not read the file before gets all of it.
		from := was
		if f.movedIn(rules) {
			from = ""
		}
		now, ok := TextOf(f.Path, marked[f.blob])
		if ok {
			f.Binary, f.AddedLines = false, linesBetween(from, now)
			f.Added = len(f.AddedLines)
		}
		// Without a text to compare with, all of it is gone from the first line on.
		if wasText {
			f.RemovedLines, f.RemovedCut = nil, false
			for _, l := range linesBetween(now, was) {
				f.RemovedLines = append(f.RemovedLines, RemovedLine{At: l.N, Text: l.Text})
			}
			for i := range f.RemovedLines {
				f.RemovedLines[i].At = f.RemovedLines[0].At
			}
		}
	}
}

// linesBetween are the lines from the first that differs to the last. Git
// compares such a file by its bytes and cuts it in the middle of a character. A
// line in between that did not change is shown as well, and none is left out.
func linesBetween(was, now string) []AddedLine {
	split := func(s string) []string {
		if s = strings.TrimSuffix(s, "\n"); s == "" {
			return nil
		}
		return strings.Split(s, "\n")
	}
	old, lines := split(was), split(now)
	from := 0
	for from < len(old) && from < len(lines) && old[from] == lines[from] {
		from++
	}
	to := len(lines)
	for back := len(old); back > from && to > from && old[back-1] == lines[to-1]; back-- {
		to--
	}
	var out []AddedLine
	for n := from; n < to; n++ {
		out = append(out, AddedLine{N: n + 1, Text: strings.TrimSuffix(lines[n], "\r")})
	}
	return out
}

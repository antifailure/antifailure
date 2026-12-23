package credentials

import (
	"bytes"
	"context"
	"encoding/binary"
	"regexp"
	"unicode/utf16"
)

// scanBody looks for keys in the bytes of a file, and in the same bytes read as
// UTF-16 where they can be. problem says why part of the file may still be
// unread.
//
// Windows tools write UTF-16, where every second byte of a key is zero and no
// pattern matches it. A file says so in its first two bytes, and that is only a
// claim: the bytes as they are get scanned whatever it says, and so does every
// other way they could be meant.
func scanBody(ctx context.Context, body []byte, path string) (hits []hit, problem string, finished bool) {
	seen := map[hit]bool{}
	// where turns a position in the text into the one in the file, so that a key
	// two readings both find is one key.
	scan := func(text string, where func(int) int) bool {
		found, finished := findKeys(ctx, text, path)
		for _, h := range found {
			h.at = where(h.at)
			if same := (hit{at: h.at, provider: h.provider}); !seen[same] {
				seen[same] = true
				hits = append(hits, h)
			}
		}
		return finished
	}
	if !scan(string(body), func(at int) int { return at }) {
		return hits, "", false
	}

	var order binary.ByteOrder
	switch {
	case bytes.HasPrefix(body, []byte{0xFF, 0xFE}):
		order = binary.LittleEndian
	case bytes.HasPrefix(body, []byte{0xFE, 0xFF}):
		order = binary.BigEndian
	}
	if order != nil {
		text, clean := declared(body[2:], order)
		first := 2
		if order == binary.BigEndian {
			first = 3
		}
		if !scan(text, func(at int) int { return first + 2*at }) {
			return hits, "", false
		}
		if !clean {
			problem = "its text encoding is mixed or damaged"
		}
	}
	if bytes.IndexByte(body, 0) >= 0 {
		for first := range 2 {
			if !scan(undeclared(body, first), func(at int) int { return first + 2*at }) {
				return hits, problem, false
			}
		}
	}
	return hits, problem, true
}

// other stands for a character no key has, so that every position in a text
// read from UTF-16 is two bytes of the file.
const other = 0x01

// declared reads UTF-16 in the order the file says it has, and reports whether
// all of it was that.
func declared(body []byte, order binary.ByteOrder) (text string, clean bool) {
	out := make([]byte, 0, len(body)/2)
	clean = len(body)%2 == 0 && !plainRun.Match(body)
	units := make([]uint16, 0, len(body)/2)
	for i := 0; i+1 < len(body); i += 2 {
		u := order.Uint16(body[i:])
		units = append(units, u)
		if u == 0 {
			clean = false
		}
		if u < 128 {
			out = append(out, byte(u))
		} else {
			out = append(out, other)
		}
	}
	// Half of a pair decodes to the replacement character, and a file can also
	// hold that character itself.
	for i, r := 0, utf16.Decode(units); clean && i < len(r); i++ {
		clean = r[i] != 0xFFFD
	}
	return string(out), clean
}

// plainRun is text of one byte a character. Chinese in UTF-16 can look like a few
// characters of it, and never like this many.
var plainRun = regexp.MustCompile(`[\t\r\n -~]{64}`)

// undeclared reads every second byte from first, keeping the ones that have a
// zero beside them. That is what ASCII looks like in UTF-16 of either order.
func undeclared(body []byte, first int) string {
	out := make([]byte, 0, len(body)/2)
	for i := first; i < len(body); i += 2 {
		c := byte(other)
		if body[i] != 0 && body[i] < 128 &&
			((i > 0 && body[i-1] == 0) || (i+1 < len(body) && body[i+1] == 0)) {
			c = body[i]
		}
		out = append(out, c)
	}
	return string(out)
}

// lfsPointer is all of the note Git LFS leaves in place of a file it keeps
// outside git, as its specification writes it.
var lfsPointer = regexp.MustCompile(`^version https://git-lfs\.github\.com/spec/v1\n` +
	`(?:ext-[0-9]-[a-zA-Z0-9.-]+ sha256:[0-9a-f]{64}\n)*` +
	`oid sha256:[0-9a-f]{64}\nsize [0-9]+\n$`)

func isLFSPointer(body []byte) bool { return len(body) <= 1024 && lfsPointer.Match(body) }

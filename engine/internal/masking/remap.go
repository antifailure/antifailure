package masking

import (
	"math"
	"strings"
	"unicode"

	"github.com/antifailure/antifailure/engine/internal/verify"
)

func init() {
	register(stringRemapTransform{})
	register(emptyListTransform{})
}

// stringRemapTransform replaces every letter and digit of a value with another
// of the same kind, for a text column a unique index reads.
//
// Two things can go wrong in one. Two values can get the same replacement:
// hash_hex keeps the length, which for a value of two characters is 256 answers.
// And a replacement can be a value another row still has: the index is checked
// row by row, so a rule that is one to one on paper stops the run partway when
// it writes "de" over "us" before "de" was rewritten. Both go away when there is
// enough choice. A value too short to have it becomes a longer one.
type stringRemapTransform struct{ shape bool }

func (t stringRemapTransform) Name() string {
	if t.shape {
		return shapeRemap
	}
	return "string_remap"
}

func (t stringRemapTransform) Describe() string {
	if t.shape {
		return shapeWhy
	}
	return "Replaces every letter and digit of a string with another of the same kind, so a unique column stays unique. A string of up to about 12 characters becomes 16 letters, because a short one could meet a value that is already there. So does one whose punctuation makes it read as an email address or a card number."
}

func (stringRemapTransform) PreservesUniqueness() bool { return true }

const (
	// remapBits is how much choice a replacement needs. Among ten million rows,
	// two of them meet about once in a hundred thousand runs.
	remapBits = 62
	// remapShort is how many letters a short value becomes, 75 bits of choice.
	remapShort = 16
	// remapTries is how often a replacement is drawn before its shape is given up.
	remapTries = 8
)

// runeBlock is a run of runes that one rune of the run may become.
type runeBlock struct{ first, last rune }

// remapBlocks are the runs. Case and script are kept, so a value looks like what
// it was. A letter outside all of them becomes a lower case Latin one.
var remapBlocks = []runeBlock{
	{'0', '9'}, {'a', 'z'}, {'A', 'Z'},
	{0xE0, 0xF6}, {0xC0, 0xD6}, // Latin with accents
	{0x430, 0x44F}, {0x410, 0x42F}, // Cyrillic
	{0x3B1, 0x3C9},   // Greek
	{0x5D0, 0x5EA},   // Hebrew
	{0x3041, 0x3096}, // Hiragana
	{0x30A1, 0x30FA}, // Katakana
	{0xAC00, 0xD7A3}, // Hangul
	{0x4E00, 0x9FFF}, // Han
}

// blockOf returns the run a rune is replaced from, and false for a space, a
// punctuation mark or a symbol, which stays.
func blockOf(r rune) (runeBlock, bool) {
	for _, b := range remapBlocks {
		if r >= b.first && r <= b.last {
			return b, true
		}
	}
	if unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r) {
		return runeBlock{'a', 'z'}, true
	}
	return runeBlock{}, false
}

func (t stringRemapTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) || *in == "" {
		return in, nil
	}
	sub := k.Sub(c)
	if t.shape {
		if out, ok := safeShape(sub, *in, c.codePrefix); ok {
			return str(out), nil
		}
		// Always use string_remap's short replacement here, even for a long
		// outlier. Its punctuation or script could identify the original.
		// Every code has a digit. This alphabet has none.
		stream := newPRFStream(sub, *in)
		out := remapLetters(stream)
		for c.codePrefix != "" && strings.HasPrefix(out, strings.ToLower(c.codePrefix)) {
			out = remapLetters(stream)
		}
		return str(out), nil
	}
	runes := []rune(*in)
	choice := 0.0
	for _, r := range runes {
		if b, ok := blockOf(r); ok {
			choice += math.Log2(float64(b.last-b.first) + 1)
		}
	}
	stream := newPRFStream(sub, *in)
	if choice < remapBits {
		return str(remapLetters(stream)), nil
	}
	draw := func(like []rune) string {
		out := make([]rune, len(like))
		for i, r := range like {
			out[i] = r
			if b, ok := blockOf(r); ok {
				out[i] = b.first + rune(stream.intn(int(b.last-b.first)+1))
			}
		}
		return string(out)
	}
	for try := 0; try < remapTries; try++ {
		if out := draw(runes); !looksReal(out) {
			return str(out), nil
		}
	}
	return str(remapLetters(stream)), nil
}

func remapLetters(stream *prfStream) string {
	var out [remapShort]byte
	for i := range out {
		out[i] = 'a' + byte(stream.intn(26))
	}
	// A 16-letter outlier could otherwise draw its own spelling.
	if string(out[:]) == stream.input {
		out[0] = 'a' + (out[0]-'a'+1)%26
	}
	return string(out[:])
}

// looksReal reports a value the scan of the finished copy would take for real
// data. The punctuation of an address stays, so a mail's Message-ID was replaced
// by another that still read as somebody's address, and the scan then refused a
// copy that held nothing real. A long number can pass a card's checksum the same
// way, by chance, and another draw settles that.
func looksReal(s string) bool {
	for _, d := range realShapes {
		if d.Match(s) {
			return true
		}
	}
	return false
}

var realShapes = verify.Detectors()

// emptyListTransform empties a list without removing it. The application finds
// a list, as it expects.
type emptyListTransform struct{}

func (emptyListTransform) Name() string { return "empty_list" }

func (emptyListTransform) Describe() string {
	return "Replaces a list or a map with an empty one, for a list whose elements each: cannot rewrite."
}

func (emptyListTransform) PreservesUniqueness() bool { return false }

func (emptyListTransform) Apply(_ *Key, _ Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	// ClickHouse writes a list in square brackets. So does Postgres when a list
	// does not start at one, as in [0:1]={a,b}, and there the rest is in braces.
	if strings.HasPrefix(*in, "[") && !strings.Contains(*in, "]=") {
		return str("[]"), nil
	}
	return str("{}"), nil
}

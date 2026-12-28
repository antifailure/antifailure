package masking

import (
	"encoding/binary"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
)

// This mode of string_remap never widens a short value.
const shapeRemap = "string_remap:shape"
const shapeWhy = "A keyed replacement keeps length, character kinds, spaces, punctuation, leading zeros and repeat patterns. NULL and empty strings stay distinct. A shape with only one value cannot change."

var (
	decimalDigits   = span('0', '9')
	nonzeroDigits   = span('1', '9')
	binaryDigits    = span('0', '1')
	nonBinaryDigits = span('2', '9')
	octalDigits     = span('0', '7')
	nonOctalDigits  = span('8', '9')
	hexLetters      = span('a', 'f')
	nonHexLetters   = span('g', 'z')
	noBaseLetter    = letterSet("acdfghijklmnpqrstuvwyz")
	possibleBase    = regexp.MustCompile(`^[+-]?0[A-Za-z]_*[a-zA-Z0-9][a-zA-Z0-9_]*$`)
	// The letter between the two numbers is the only place where changing
	// a letter could create or destroy a decimal exponent.
	possibleExponent = regexp.MustCompile(`^[+-]?(?:[0-9]+\.?[0-9]*|\.[0-9]+)([a-zA-Z])[+-]?[0-9]+$`)
	noExponentSmall  = letterSet("abcdfghijklmnopqrstuvwxyz")
)

// A fallback to a Latin letter would give two different inputs the same
// output. Give every other letter, digit and mark a place of its own.
var otherSets = sync.OnceValue(func() map[string]letterSet {
	sets := map[string]letterSet{}
	for r := rune(128); r <= unicode.MaxRune; r++ {
		if group := otherGroup(r); group != "" && (group != "pair" || unicode.IsLower(r)) {
			sets[group] = append(sets[group], r)
		}
	}
	return sets
})

// Use a shared rank for letters that map both ways, as in É and é.
func pairedLetter(r rune) bool {
	if !unicode.IsLower(r) && !unicode.IsUpper(r) {
		return false
	}
	lower, upper := unicode.ToLower(r), unicode.ToUpper(r)
	return lower >= 128 && upper >= 128 && unicode.IsLower(lower) && unicode.IsUpper(upper) &&
		unicode.ToUpper(lower) == upper && unicode.ToLower(upper) == lower
}

func otherGroup(r rune) string {
	switch {
	case unicode.IsDigit(r):
		return "digit"
	case pairedLetter(r):
		return "pair"
	case unicode.IsLower(r):
		return "lower"
	case unicode.IsUpper(r):
		return "upper"
	case unicode.IsLetter(r):
		return "letter"
	case unicode.IsNumber(r):
		return "number"
	case unicode.IsMark(r):
		return "mark"
	}
	return ""
}

func shapeSet(r rune) letterSet {
	switch {
	case '0' <= r && r <= '9':
		return decimalDigits
	case 'a' <= r && r <= 'z':
		return latinSmall
	case r < 128:
		return nil
	}
	return otherSets()[otherGroup(r)]
}

// Postgres accepts base prefixes. Keep the marker and keep a bad
// digit outside the base, even if all the other digits are valid.
func baseSet(base, r rune) letterSet {
	switch {
	case base == 'x' && 'a' <= r && r <= 'z':
		if r <= 'f' {
			return hexLetters
		}
		return nonHexLetters
	case base == 'o' && '0' <= r && r <= '9':
		if r <= '7' {
			return octalDigits
		}
		return nonOctalDigits
	case base == 'b' && '0' <= r && r <= '9':
		if r <= '1' {
			return binaryDigits
		}
		return nonBinaryDigits
	}
	return shapeSet(r)
}

type remapPlace struct {
	at, rank int
	set      letterSet
	upper    bool
}

func (p remapPlace) value() rune {
	r := p.set[p.rank]
	if p.upper {
		return unicode.ToUpper(r)
	}
	return r
}

func remapShape(key []byte, text string) string {
	out := []rune(text)
	shape := slices.Clone(out)
	places := make([]remapPlace, 0, len(out))
	number := strings.TrimSpace(text)
	exponent := possibleExponent.MatchString(strings.ReplaceAll(number, "_", ""))
	first := 0
	for first < len(out) && unicode.IsSpace(out[first]) {
		first++
	}
	if first < len(out) && (out[first] == '+' || out[first] == '-') {
		first++
	}
	basePosition := -1
	if possibleBase.MatchString(number) {
		basePosition = first + 1
	}
	var base rune
	for first < len(out) && out[first] == '0' {
		first++
	}
	for i, r := range out {
		if i < first {
			continue
		}
		upper := unicode.IsUpper(r) && (r < 128 || pairedLetter(r))
		if upper {
			r = unicode.ToLower(r)
		}
		set := baseSet(base, r)
		switch {
		case i == first && r >= '1' && r <= '9':
			set = nonzeroDigits
		case i == basePosition:
			if r == 'x' || r == 'b' || r == 'o' || r == 'e' {
				shape[i] = r
				base = r
				continue
			}
			set = noBaseLetter
		case exponent && r >= 'a' && r <= 'z':
			if r == 'e' {
				shape[i] = 'e'
				continue
			}
			set = noExponentSmall
		}
		if len(set) == 0 {
			continue
		}
		rank, _ := slices.BinarySearch(set, r)
		places = append(places, remapPlace{at: i, rank: rank, set: set, upper: upper})
		// Case pairs share the same draws for citext and lower().
		shape[i] = unicode.ToLower(set[0])
	}
	if len(places) == 0 {
		return text
	}
	// A char column can pad the same key to a different width.
	tweak := "shape/" + strings.TrimRight(string(shape), " ")
	if len(places) == 1 {
		p := places[0]
		p.rank = singleRank(newPRFStream(key, tweak), p.rank, len(p.set))
		out[p.at] = p.value()
		return string(out)
	}
	limit := integerLimit(number)
	mixShape(key, tweak, places, limit, false)
	turnShape(key, tweak, places, limit)
	mixShape(key, tweak, places, limit, true)
	for _, p := range places {
		out[p.at] = p.value()
	}
	return string(out)
}

// Sattolo's shuffle makes one cycle, even for a single digit. Avoid
// building a table of every letter of a large alphabet for one character.
func singleRank(s *prfStream, rank, size int) int {
	if size > 256 {
		return (rank + 1 + s.intn(size-1)) % size
	}
	for i := size - 1; i > 0; i -= 1 {
		j := s.intn(i)
		switch rank {
		case i:
			rank = j
		case j:
			rank = i
		}
	}
	return rank
}

// Each pass rotates half the ranks by draws based only on the other half.
// Undoing those passes after a nonzero turn gives a permutation with no
// fixed points. Retrying only unchanged values would cause collisions.
func mixShape(key []byte, tweak string, places []remapPlace, limit string, undo bool) {
	const rounds = 6
	within := fitsLimit(places, limit)
	for {
		for step := range rounds {
			round := step
			if undo {
				round = rounds - 1 - step
			}
			var seed strings.Builder
			seed.WriteString(tweak)
			seed.WriteByte(byte(round))
			for i := 1 - round%2; i < len(places); i += 2 {
				var b [4]byte
				binary.BigEndian.PutUint32(b[:], uint32(places[i].rank))
				seed.Write(b[:])
			}
			// A stream has a one byte block counter. Give long inputs
			// a fresh stream every 1024 draws and hash the seed just once.
			stream := newPRFStream(key, seed.String())
			var sub []byte
			if len(places) > 2048 {
				sub = prfBytes(key, seed.String(), KeyLen)
			}
			for i := round % 2; i < len(places); i += 2 {
				if sub != nil && i%2048 < 2 {
					stream = newPRFStream(sub, strconv.Itoa(i/2048))
				}
				p := &places[i]
				n := len(p.set)
				shift := stream.intn(n)
				if undo {
					shift = n - shift
				}
				p.rank = (p.rank + shift) % n
			}
		}
		// Walk the permutation to the next value on the same side of the limit.
		if fitsLimit(places, limit) == within {
			return
		}
	}
}

// Only these widths can cross a Postgres signed integer limit.
func integerLimit(number string) string {
	digits := number
	if strings.HasPrefix(digits, "+") || strings.HasPrefix(digits, "-") {
		digits = digits[1:]
	}
	digits = strings.TrimLeft(digits, "0")
	var limit string
	switch len(digits) {
	case 5:
		limit = "32767"
	case 10:
		limit = "2147483647"
	case 19:
		limit = "9223372036854775807"
	default:
		return ""
	}
	if strings.Trim(digits, "0123456789") != "" {
		return ""
	}
	if strings.HasPrefix(number, "-") {
		limit = limit[:len(limit)-1] + "8"
	}
	return limit
}

func fitsLimit(places []remapPlace, limit string) bool {
	for i, r := range limit {
		p := places[i]
		if digit := p.set[p.rank]; digit != r {
			return digit < r
		}
	}
	return true
}

func turnShape(key []byte, tweak string, places []remapPlace, limit string) {
	last := len(places) - 1
	if limit == "" {
		p := &places[last]
		// Visit every possible last digit before returning to the input.
		p.rank = singleRank(newPRFStream(key, tweak+"/turn"), p.rank, len(p.set))
		return
	}
	// The last digit alone can have just one choice at a boundary.
	a, b := &places[last-1], &places[last]
	lo, hi := 0, 100
	n := 10*a.rank + b.rank

	equal := true
	for i, p := range places[:last-1] {
		if p.set[p.rank] != rune(limit[i]) {
			equal = false
			break
		}
	}
	if equal {
		cut := 10*int(limit[last-1]-'0') + int(limit[last]-'0') + 1
		if n < cut {
			hi = cut
		} else {
			lo = cut
		}
	}
	n = lo + singleRank(newPRFStream(key, tweak+"/turn"), n-lo, hi-lo)
	a.rank, b.rank = n/10, n%10
}

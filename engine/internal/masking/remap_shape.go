package masking

import (
	"encoding/binary"
	"math/bits"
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

// Sattolo's shuffle makes one cycle. For large alphabets, shuffle the
// ranks, take a full cycle step and undo the shuffle.
func singleRank(s *prfStream, rank, size int) int {
	if size > 256 {
		x := shuffleRank(s, rank, size, false)
		step := coprimeStep(prf(s.subkey, s.input+"/step"), uint64(size))
		return shuffleRank(s, (x+int(step))%size, size, true)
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

// Walk a balanced Feistel permutation on the next even number of bits
// until the result lies in the alphabet. Reverse the rounds to undo it.
func shuffleRank(s *prfStream, rank, size int, undo bool) int {
	half := (bits.Len(uint(size-1)) + 1) / 2
	mask := (1 << half) - 1
	const rounds = 8
	for {
		left, right := rank>>half, rank&mask
		if undo {
			left, right = right, left
		}
		for i := range rounds {
			round := i
			if undo {
				round = rounds - 1 - i
			}
			f := prf(s.subkey, s.input+"/rank/"+strconv.Itoa(round)+"/"+strconv.Itoa(right))
			left, right = right, left^(int(f)&mask)
		}
		if undo {
			left, right = right, left
		}
		rank = left<<half | right
		if rank < size {
			return rank
		}
	}
}

func coprime(a, b uint64) bool {
	for b != 0 {
		a, b = b, a%b
	}
	return a == 1
}

func coprimeStep(draw, size uint64) uint64 {
	step := draw % size
	for !coprime(step, size) {
		step++
	}
	return step
}

// A step coprime to each radix is coprime to their product. Add it
// with carry so the product itself never has to fit in an integer.
func turnShape(key []byte, tweak string, places []remapPlace, limit string) {
	draw := prf(key, tweak+"/turn")
	if limit != "" {
		turnInteger(draw, places, limit)
		return
	}
	for i := 0; i < len(places); {
		if coprime(draw, uint64(len(places[i].set))) {
			i++
			continue
		}
		draw++
		i = 0
	}
	for i := len(places) - 1; i >= 0 && draw != 0; i -= 1 {
		p := &places[i]
		n := uint64(len(p.set))
		sum := uint64(p.rank) + draw%n
		p.rank = int(sum % n)
		draw = draw/n + sum/n
	}
}

// The widest boundary has 19 digits. Each side has fewer than
// nine quintillion values, so even the addition fits in uint64.
func turnInteger(draw uint64, places []remapPlace, limit string) {
	var value uint64
	first := uint64(1)
	for i, p := range places {
		value = value*10 + uint64(p.set[p.rank]-'0')
		if i > 0 {
			first *= 10
		}
	}
	bound, _ := strconv.ParseUint(limit, 10, 64)
	lo, hi := first, first*10
	if value <= bound {
		hi = bound + 1
	} else {
		lo = bound + 1
	}
	size := hi - lo
	value = lo + (value-lo+coprimeStep(draw, size))%size
	for i := len(places) - 1; i >= 0; i -= 1 {
		p := &places[i]
		p.rank = int(value%10) - int(p.set[0]-'0')
		value /= 10
	}
}

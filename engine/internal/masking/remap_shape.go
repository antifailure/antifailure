package masking

import (
	"encoding/binary"
	"strconv"
	"strings"
	"unicode"
)

const shapeRemap = "string_remap:shape"
const shapeWhy = "Plain numbered codes keep their length, letter case, digit positions and punctuation. Equal values still match, so repeat patterns stay visible. Other values and unsafe codes become 16 letters. NULL and empty strings stay distinct. A lone zero stays zero."

var (
	decimalDigits = span('0', '9')
	nonzeroDigits = span('1', '9')
)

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

// The caller has checked numberedCode. Preserve the leading zeros and
// sign of an integer, including on either side of a signed cast limit.
func remapShape(key []byte, text string, fixed int) string {
	out := []byte(text)
	shape := []byte(text)
	places := make([]remapPlace, 0, len(out))
	first := len(text) - len(strings.TrimLeft(strings.TrimPrefix(text, "-"), "0"))
	// Leave the prefix out of the cycle. Every digit after it can
	// change, including the zero in a code ending in a single zero.
	for i := max(first, fixed); i < len(out); i++ {
		r := rune(out[i])
		upper := 'A' <= r && r <= 'Z'
		if upper {
			r = unicode.ToLower(r)
		}
		var set letterSet
		switch {
		case 'a' <= r && r <= 'z':
			set = latinSmall
		case '0' <= r && r <= '9':
			set = decimalDigits
			if i == first {
				set = nonzeroDigits
			}
		default:
			continue
		}
		places = append(places, remapPlace{at: i, rank: int(r - set[0]), set: set, upper: upper})
		// Case pairs share the same draws for citext and lower().
		shape[i] = byte(set[0])
	}
	if len(places) == 0 {
		return text
	}
	tweak := "shape/" + string(shape)
	if len(places) == 1 {
		p := places[0]
		p.rank = singleRank(newPRFStream(key, tweak), p.rank, len(p.set))
		out[p.at] = byte(p.value())
		return string(out)
	}
	limit := integerLimit(text)
	mixShape(key, tweak, places, limit, false)
	turnShape(key, tweak, places, limit)
	mixShape(key, tweak, places, limit, true)
	for _, p := range places {
		out[p.at] = byte(p.value())
	}
	return string(out)
}

// Sattolo's shuffle makes one cycle.
func singleRank(s *prfStream, rank, size int) int {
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
			stream := newPRFStream(key, seed.String())
			for i := round % 2; i < len(places); i += 2 {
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
	digits := strings.TrimLeft(strings.TrimPrefix(number, "-"), "0")
	var limit string
	switch len(digits) {
	case 5:
		limit = "32767"
	case 10:
		limit = "2147483647"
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

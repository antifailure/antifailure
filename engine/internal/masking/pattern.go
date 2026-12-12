package masking

import (
	"math"
	"regexp/syntax"
	"strings"
	"unicode/utf8"
)

// patternPrefix marks a transform that is built from a regular expression
// rather than looked up in the registry. The planner reads a column's CHECK
// constraint, takes the pattern it requires, and names the transform
// matches:<pattern>, so a column such as brands.accent can be masked without
// a person keeping its value.
const patternPrefix = "matches:"

const (
	// patternMaxNodes bounds the parsed tree. A pattern this large is more
	// likely a parser bomb than a CHECK constraint a person wrote.
	patternMaxNodes = 200
	// patternMaxLen bounds the bytes a generated value may take. Both the
	// shortest and the longest value a pattern can produce must fit, so a
	// nested repeat cannot grow a masked row without limit.
	patternMaxLen = 4096
	// patternRepeatExtra is how many extra repetitions an unbounded repeat
	// may add above its minimum when a value is generated.
	patternRepeatExtra = 8
	// patternMinEntropyBits is the entropy at which two distinct inputs are
	// treated as distinct outputs with overwhelming probability. Below it the
	// transform makes no uniqueness promise, and the planner refuses it on a
	// unique column.
	patternMinEntropyBits = 80
	// patternAlphabet is what a dot may stand for. Printable letters and
	// digits only, so a generated value never carries a newline.
	patternAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
)

// patternTransform generates a value that matches a regular expression. The
// output is a pure function of the subkey, the column identity, and the
// input, like every other transform, so a foreign key that carries the same
// value still joins.
type patternTransform struct {
	pattern string
	re      *syntax.Regexp
	bits    float64
}

// newPatternTransform parses a pattern and refuses anything the generator
// cannot honour. Postgres writes its patterns in its own flavour, and Go's
// parser is the single source of truth for what the generator understands,
// so a construct Go refuses is never offered to the planner.
func newPatternTransform(pattern string) (patternTransform, bool) {
	if pattern == "" {
		return patternTransform{}, false
	}
	re, err := syntax.Parse(pattern, syntax.Perl)
	if err != nil {
		return patternTransform{}, false
	}
	budget := patternMaxNodes
	shape, ok := measurePattern(re, &budget)
	if !ok || shape.minLen > patternMaxLen || shape.maxLen > patternMaxLen {
		return patternTransform{}, false
	}
	return patternTransform{pattern: pattern, re: re, bits: shape.bits}, true
}

// PatternSupported reports whether the planner may offer matches:<pattern>
// for a column. It is true exactly when Lookup accepts the name.
func PatternSupported(pattern string) bool {
	_, ok := Lookup(patternPrefix + pattern)
	return ok
}

// PatternEntropyBits returns the entropy the generator draws for a supported
// pattern, or zero for a pattern the generator refuses. It is the number the
// uniqueness decision rests on, so the planner can show it.
func PatternEntropyBits(pattern string) float64 {
	p, ok := newPatternTransform(pattern)
	if !ok {
		return 0
	}
	return p.bits
}

func (p patternTransform) Name() string { return patternPrefix + p.pattern }

func (p patternTransform) Describe() string {
	d := "Replaces a value with a generated one that matches the pattern a CHECK constraint requires."
	if p.PreservesUniqueness() {
		d += " Distinct inputs give distinct outputs with overwhelming probability, not by guarantee."
	}
	return d
}

func (p patternTransform) PreservesUniqueness() bool {
	return p.bits >= patternMinEntropyBits
}

func (p patternTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	w := &patternWriter{s: newPRFStream(k.Sub(c), *in)}
	w.emit(p.re)
	return str(w.out.String()), nil
}

// patternWriter walks a parsed pattern and writes one value that matches it.
// Every choice is a draw from the keyed stream, so the same input always
// writes the same value.
type patternWriter struct {
	s   *prfStream
	out strings.Builder
}

func (w *patternWriter) emit(re *syntax.Regexp) {
	switch re.Op {
	case syntax.OpLiteral:
		// Written as it stands, so a case folded literal keeps the case the
		// pattern wrote.
		for _, r := range re.Rune {
			w.out.WriteRune(r)
		}
	case syntax.OpCharClass:
		w.out.WriteRune(pickRune(w.s, allowedSpans(re.Rune)))
	case syntax.OpAnyCharNotNL, syntax.OpAnyChar:
		w.out.WriteByte(patternAlphabet[w.s.intn(len(patternAlphabet))])
	case syntax.OpConcat:
		for _, sub := range re.Sub {
			w.emit(sub)
		}
	case syntax.OpAlternate:
		w.emit(re.Sub[w.s.intn(len(re.Sub))])
	case syntax.OpCapture:
		w.emit(re.Sub[0])
	case syntax.OpStar, syntax.OpPlus, syntax.OpQuest, syntax.OpRepeat:
		lo, hi := repeatBounds(re)
		n := lo + w.s.intn(hi-lo+1)
		for i := 0; i < n; i++ {
			w.emit(re.Sub[0])
		}
	default:
		// Empty match and the zero width anchors write nothing. measurePattern
		// has already refused every other operator, so nothing reaches here
		// that the generator cannot write.
	}
}

// patternShape is what a subtree can produce: its shortest and longest
// output in bytes, and the entropy it draws. The entropy is a lower bound,
// so a uniqueness promise made from it holds for every choice the pattern
// allows.
type patternShape struct {
	minLen int
	maxLen int
	bits   float64
}

// measurePattern validates a subtree and measures it in one walk. It returns
// false for any operator the generator does not support, for a character
// class with no printable choice, and for a tree that runs past the node
// budget.
func measurePattern(re *syntax.Regexp, budget *int) (patternShape, bool) {
	*budget--
	if *budget < 0 {
		return patternShape{}, false
	}
	switch re.Op {
	case syntax.OpLiteral:
		return literalShape(re.Rune), true
	case syntax.OpCharClass:
		return classShape(re.Rune)
	case syntax.OpAnyCharNotNL, syntax.OpAnyChar:
		return patternShape{minLen: 1, maxLen: 1, bits: math.Log2(float64(len(patternAlphabet)))}, true
	case syntax.OpEmptyMatch, syntax.OpBeginLine, syntax.OpEndLine, syntax.OpBeginText, syntax.OpEndText:
		return patternShape{}, true
	case syntax.OpCapture:
		return measurePattern(re.Sub[0], budget)
	case syntax.OpConcat:
		return measureConcat(re.Sub, budget)
	case syntax.OpAlternate:
		return measureAlternate(re.Sub, budget)
	case syntax.OpStar, syntax.OpPlus, syntax.OpQuest, syntax.OpRepeat:
		return measureRepeat(re, budget)
	}
	return patternShape{}, false
}

func literalShape(runes []rune) patternShape {
	var n int
	for _, r := range runes {
		n += runeWidth(r)
	}
	return patternShape{minLen: clampLen(n), maxLen: clampLen(n)}
}

func classShape(ranges []rune) (patternShape, bool) {
	spans := allowedSpans(ranges)
	total := 0
	for _, sp := range spans {
		total += int(sp.hi-sp.lo) + 1
	}
	if total == 0 {
		return patternShape{}, false
	}
	lowest, highest := spans[0].lo, spans[0].hi
	for _, sp := range spans {
		if sp.lo < lowest {
			lowest = sp.lo
		}
		if sp.hi > highest {
			highest = sp.hi
		}
	}
	// Byte width is monotone in the rune value, so the narrowest and widest
	// choices are the lowest and highest allowed runes.
	return patternShape{
		minLen: runeWidth(lowest),
		maxLen: runeWidth(highest),
		bits:   math.Log2(float64(total)),
	}, true
}

func measureConcat(subs []*syntax.Regexp, budget *int) (patternShape, bool) {
	var out patternShape
	for _, sub := range subs {
		s, ok := measurePattern(sub, budget)
		if !ok {
			return patternShape{}, false
		}
		out.minLen = clampLen(out.minLen + s.minLen)
		out.maxLen = clampLen(out.maxLen + s.maxLen)
		out.bits += s.bits
	}
	return out, true
}

// measureAlternate counts the choice of branch, plus the least entropy any
// branch carries, so the bound holds whichever branch the draw lands on.
func measureAlternate(subs []*syntax.Regexp, budget *int) (patternShape, bool) {
	var out patternShape
	minBits := math.Inf(1)
	for i, sub := range subs {
		s, ok := measurePattern(sub, budget)
		if !ok {
			return patternShape{}, false
		}
		if i == 0 {
			out.minLen, out.maxLen = s.minLen, s.maxLen
		}
		if s.minLen < out.minLen {
			out.minLen = s.minLen
		}
		if s.maxLen > out.maxLen {
			out.maxLen = s.maxLen
		}
		minBits = math.Min(minBits, s.bits)
	}
	out.bits = math.Log2(float64(len(subs))) + minBits
	return out, true
}

func measureRepeat(re *syntax.Regexp, budget *int) (patternShape, bool) {
	child, ok := measurePattern(re.Sub[0], budget)
	if !ok {
		return patternShape{}, false
	}
	lo, hi := repeatBounds(re)
	return patternShape{
		minLen: clampLen(lo * child.minLen),
		maxLen: clampLen(hi * child.maxLen),
		// The count is a draw among hi-lo+1 values, and the elements carry at
		// least lo times their own entropy.
		bits: math.Log2(float64(hi-lo+1)) + float64(lo)*child.bits,
	}, true
}

// repeatBounds gives the counts a generated repeat may take. An unbounded
// repeat stops at its minimum plus patternRepeatExtra, which keeps output
// short and still exercises the repetition.
func repeatBounds(re *syntax.Regexp) (lo, hi int) {
	switch re.Op {
	case syntax.OpStar:
		return 0, patternRepeatExtra
	case syntax.OpPlus:
		return 1, 1 + patternRepeatExtra
	case syntax.OpQuest:
		return 0, 1
	}
	lo = re.Min
	hi = lo + patternRepeatExtra
	if re.Max >= 0 {
		if re.Max < hi {
			hi = re.Max
		}
	}
	return lo, hi
}

// clampLen keeps a length from growing past the limit. Anything over the limit
// is refused, so the exact figure above it does not matter, and clamping
// stops a deeply nested repeat from overflowing an int.
func clampLen(n int) int {
	if n > patternMaxLen {
		return patternMaxLen + 1
	}
	return n
}

func runeWidth(r rune) int {
	n := utf8.RuneLen(r)
	if n < 0 {
		// An invalid rune is written as the replacement character, three bytes.
		return 3
	}
	return n
}

// runeSpan is an inclusive range of runes.
type runeSpan struct {
	lo, hi rune
}

// allowedSpans returns the runes of a character class that the generator may
// write. Control characters and surrogates are left out: a control character
// is not something a form field should hold, and a surrogate is not valid
// UTF-8 at all, so writing one would produce a value that never matches.
func allowedSpans(ranges []rune) []runeSpan {
	var spans []runeSpan
	for i := 0; i+1 < len(ranges); i += 2 {
		spans = appendOutside(spans, runeSpan{ranges[i], ranges[i+1]}, runeSpan{0x00, 0x1f})
	}
	var out []runeSpan
	for _, sp := range spans {
		out = appendOutside(out, sp, runeSpan{0x7f, 0x7f})
	}
	var final []runeSpan
	for _, sp := range out {
		final = appendOutside(final, sp, runeSpan{0xd800, 0xdfff})
	}
	return final
}

// appendOutside appends the parts of sp that do not overlap ex.
func appendOutside(dst []runeSpan, sp, ex runeSpan) []runeSpan {
	if sp.hi < ex.lo || sp.lo > ex.hi {
		return append(dst, sp)
	}
	if sp.lo < ex.lo {
		dst = append(dst, runeSpan{sp.lo, ex.lo - 1})
	}
	if sp.hi > ex.hi {
		dst = append(dst, runeSpan{ex.hi + 1, sp.hi})
	}
	return dst
}

// pickRune draws a rune from the spans, each rune weighted equally, so a wide
// range is not favoured over a narrow one by its position in the class.
// measurePattern has already refused an empty class, so spans is not empty.
func pickRune(s *prfStream, spans []runeSpan) rune {
	total := 0
	for _, sp := range spans {
		total += int(sp.hi-sp.lo) + 1
	}
	n := s.intn(total)
	for _, sp := range spans {
		size := int(sp.hi-sp.lo) + 1
		if n < size {
			return sp.lo + rune(n)
		}
		n -= size
	}
	return spans[len(spans)-1].hi
}

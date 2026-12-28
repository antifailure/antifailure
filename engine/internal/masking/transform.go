package masking

import (
	"encoding/hex"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Transform rewrites one value.
//
// The contract every transform holds to:
//
//   - It is a pure function of the subkey, the column identity, and the input.
//     Two runs, two tables, and two refreshes all produce the same output for
//     the same input, which is what keeps foreign keys joinable.
//   - It preserves null. A null column stays null, because a not null
//     constraint that was satisfied must stay satisfied and an optional field
//     that was empty carries information the application may rely on.
//   - It preserves shape closely enough that the value still satisfies the
//     constraints the original did: length, format, and uniqueness.
type Transform interface {
	// Name is what the manifest calls it.
	Name() string
	// Apply rewrites a value. A nil input is null and must return nil.
	Apply(k *Key, c Column, in *string) (*string, error)
	// Describe is one sentence for the generated transform reference and for
	// af mask plan, so that a rule a reviewer does not recognise can be
	// understood without reading the code.
	Describe() string
	// PreservesUniqueness reports whether distinct inputs are guaranteed
	// distinct outputs. The planner refuses to put a transform without it on a
	// column carrying a unique constraint, which is a failure that would
	// otherwise surface as a constraint violation halfway through a masking
	// run over a large table.
	PreservesUniqueness() bool
}

// Registry holds the transforms a rules file may name.
var Registry = map[string]Transform{}

func register(t Transform) {
	if _, dup := Registry[t.Name()]; dup {
		panic("masking: two transforms are registered as " + t.Name())
	}
	Registry[t.Name()] = t
}

// Names returns every registered transform name, sorted. The reference
// generator and the rules validator both use it.
func Names() []string {
	out := make([]string, 0, len(Registry))
	for n := range Registry {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Lookup returns a transform by name.
//
// If the name has the prefix "each:", the remainder is looked up as an
// element transform and an arrayTransform wrapping it is returned. The
// inner transform must exist and must not itself be an each: transform.
func Lookup(name string) (Transform, bool) {
	if name == shapeRemap {
		return stringRemapTransform{shape: true}, true
	}
	if strings.HasPrefix(name, "each:") {
		innerName := strings.TrimPrefix(name, "each:")
		if innerName == "" || strings.HasPrefix(innerName, "each:") {
			return nil, false
		}
		inner, ok := Registry[innerName]
		if !ok {
			return nil, false
		}
		return arrayTransform{inner: inner}, true
	}
	if strings.HasPrefix(name, patternPrefix) {
		p, ok := newPatternTransform(strings.TrimPrefix(name, patternPrefix))
		if !ok {
			return nil, false
		}
		return p, true
	}
	t, ok := Registry[name]
	return t, ok
}

// arrayTransform applies an element transform to every element of a text array.
//
// It preserves the array's length and null elements. The inner transform is
// called with the same Column so that seeding matches the scalar case.
type arrayTransform struct {
	inner Transform
}

func (a arrayTransform) Name() string { return "each:" + a.inner.Name() }

func (a arrayTransform) Describe() string {
	return fmt.Sprintf("Applies %s to every element of a text array, keeping the array's length and its null elements.", a.inner.Name())
}

func (a arrayTransform) PreservesUniqueness() bool { return a.inner.PreservesUniqueness() }

func (a arrayTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	elements, err := parseArrayLiteral(*in)
	if err != nil {
		return nil, fmt.Errorf("masking: each:%s on %s received %s, which is not a one dimensional array value; nested arrays and arrays with explicit bounds are not supported", a.inner.Name(), c, describeValue(*in))
	}
	out := make([]*string, len(elements))
	for i, elem := range elements {
		if elem == nil {
			out[i] = nil
			continue
		}
		transformed, err := a.inner.Apply(k, c, elem)
		if err != nil {
			return nil, err
		}
		out[i] = transformed
	}
	return str(encodeArrayLiteral(out)), nil
}

// parseArrayLiteral parses a Postgres text array literal into a slice of
// string pointers. A nil pointer represents a SQL NULL element.
//
// The format handled is: {elem1,elem2,NULL,"quoted,elem"}
//   - Braces are required
//   - Elements are separated by commas
//   - Quoted elements support backslash escapes for backslash and double quote;
//     other backslash escapes are accepted by taking the next character literally
//   - Unquoted elements are trimmed of leading/trailing whitespace
//   - The unquoted word NULL (any case) is a null element; a quoted "NULL" is the string NULL
//   - Nested braces and explicit bounds like [0:1]={...} are rejected
//   - An unquoted empty element (e.g. {a,,b}) is invalid Postgres output and returns an error
func parseArrayLiteral(s string) ([]*string, error) {
	s = strings.TrimSpace(s)
	if s == "{}" {
		return []*string{}, nil
	}
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return nil, errNotOneDimensionalArray
	}
	content := s[1 : len(s)-1]
	var elements []*string
	var current strings.Builder
	inQuote := false
	escaped := false
	elementQuoted := false // tracks whether the current element started with a quote
	for i := 0; i < len(content); i++ {
		ch := content[i]
		if escaped {
			// Postgres only escapes backslash and double quote, but be tolerant
			// on read: accept any escaped character by taking it literally.
			current.WriteByte(ch)
			escaped = false
			continue
		}
		if inQuote {
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '"' {
				inQuote = false
				continue
			}
			current.WriteByte(ch)
			continue
		}
		if ch == '"' {
			inQuote = true
			elementQuoted = true
			continue
		}
		if ch == '{' {
			return nil, errNotOneDimensionalArray
		}
		// '[' inside an unquoted element (e.g. a[1]) is legal; explicit bounds
		// appear only before the opening brace, which the leading-brace check rejects.
		if ch == ',' {
			elem := current.String()
			if !elementQuoted {
				elem = strings.TrimSpace(elem)
			}
			if !elementQuoted && strings.EqualFold(elem, "NULL") {
				elements = append(elements, nil)
			} else if !elementQuoted && elem == "" {
				// Unquoted empty element between commas (e.g. {a,,b}) is not valid
				// Postgres output; return an error rather than inventing an empty element.
				return nil, errNotOneDimensionalArray
			} else {
				elements = append(elements, str(elem))
			}
			current.Reset()
			elementQuoted = false
			continue
		}
		current.WriteByte(ch)
	}
	if inQuote {
		return nil, errNotOneDimensionalArray
	}
	elem := current.String()
	if !elementQuoted {
		elem = strings.TrimSpace(elem)
	}
	if !elementQuoted && strings.EqualFold(elem, "NULL") {
		elements = append(elements, nil)
	} else if !elementQuoted && elem == "" {
		return nil, errNotOneDimensionalArray
	} else {
		elements = append(elements, str(elem))
	}
	return elements, nil
}

// describeValue says what a value a transform refused looks like, without the
// value. The value is production data and the error is not: it is printed,
// written into the failure event the control plane and the pull request
// comment read, and kept in CI logs, and redaction there removes credentials
// rather than a date of birth or a national id that a date_shift or int_fpe
// rule was given. credit_card already reports a digit count for the same
// reason. The length and the kinds of character are enough to find the row
// with a query on the source, which is where the value belongs.
func describeValue(s string) string {
	var digits, letters, other bool
	for _, r := range s {
		switch {
		case unicode.IsDigit(r):
			digits = true
		case unicode.IsLetter(r):
			letters = true
		default:
			other = true
		}
	}
	var kinds []string
	if digits {
		kinds = append(kinds, "digits")
	}
	if letters {
		kinds = append(kinds, "letters")
	}
	if other {
		kinds = append(kinds, "other characters")
	}
	if len(kinds) == 0 {
		return "an empty value"
	}
	return fmt.Sprintf("a value of %d characters (%s)", utf8.RuneCountInString(s), strings.Join(kinds, ", "))
}

// errNotOneDimensionalArray is a sentinel error returned by parseArrayLiteral.
// arrayTransform.Apply wraps it with the inner transform name, column, and input.
var errNotOneDimensionalArray = fmt.Errorf("not a one dimensional array value")

// encodeArrayLiteral encodes a slice of string pointers into a Postgres text
// array literal. A nil pointer becomes an unquoted NULL. Non-null elements are
// double quoted with backslash and double quote escaped by a backslash. An
// empty slice becomes "{}".
func encodeArrayLiteral(elements []*string) string {
	if len(elements) == 0 {
		return "{}"
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, elem := range elements {
		if i > 0 {
			b.WriteByte(',')
		}
		if elem == nil {
			b.WriteString("NULL")
			continue
		}
		b.WriteByte('"')
		for _, ch := range *elem {
			if ch == '\\' || ch == '"' {
				b.WriteByte('\\')
			}
			b.WriteRune(ch)
		}
		b.WriteByte('"')
	}
	b.WriteByte('}')
	return b.String()
}

func init() {
	register(emailTransform{})
	register(domainTransform{})
	register(nameTransform{})
	register(firstNameTransform{})
	register(lastNameTransform{})
	register(phoneTransform{})
	register(addressTransform{})
	register(cityTransform{})
	register(regionTransform{})
	register(postcodeTransform{})
	register(companyTransform{})
	register(uuidRemapTransform{})
	register(intFPETransform{})
	register(stringFPETransform{})
	register(dateShiftTransform{})
	register(numericNoiseTransform{})
	register(nullifyTransform{})
	register(emptyStringTransform{})
	register(emptyJSONTransform{})
	register(hashHexTransform{})
	register(freeTextTransform{})
	register(usernameTransform{})
	register(ipTransform{})
	register(urlTransform{})
	register(creditCardTransform{})
	register(preserveTransform{})
	register(prefixedIDTransform{})
	register(repositoryTransform{})
}

// pass returns the input unchanged, and is the shared null handling every
// transform starts with.
func nullOK(in *string) bool { return in == nil }

func str(s string) *string { return &s }

// emailTransform replaces an address while keeping it unique and routable to
// nowhere.
//
// Uniqueness is by construction rather than by luck: the local part is a
// 64 bit keyed hash of the input rendered in base32, so two distinct inputs
// collide only if the hash does. That matters because an email column almost
// always carries a unique index, and a transform that collides fails the
// masking run partway through a table rather than at planning time.
type emailTransform struct{}

func (emailTransform) Name() string { return "email" }

func (emailTransform) Describe() string {
	return "Replaces an address with a unique synthetic one at example.test, which is reserved and can never receive mail."
}

func (emailTransform) PreservesUniqueness() bool { return true }

func (emailTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	if *in == "" {
		// An empty string is not an address, and turning it into one would
		// create a value the application never had.
		return in, nil
	}
	sub := k.Sub(c)
	// The local part is derived from the address lowercased, so that two rows
	// differing only in case map to the same masked address, which is how the
	// real system treats them.
	normalized := strings.ToLower(strings.TrimSpace(*in))
	h := prf(sub, normalized)
	local := base32Encode(h, 13)

	// A plus tag in the original is kept as a distinct tag rather than
	// dropped, because plus addressing is often load bearing in a sign up
	// flow and losing it changes what the application does.
	//
	// From the same normalized address as the local part. It was derived from
	// the address as written, so `Person+Tag@` and `person+tag@` kept one local
	// part and got two tags, which is two mailboxes where there was one.
	if plus := strings.IndexByte(normalized, '+'); plus >= 0 && plus < strings.LastIndexByte(normalized, '@') {
		tag := base32Encode(prf(sub, "tag:"+normalized), 4)
		local += "+" + tag
	}
	return str(local + "@" + syntheticDomain), nil
}

// domainTransform replaces a domain name with a unique synthetic one under
// example.test, which is reserved and can never resolve. It keeps the shape a
// domain check expects: lower case, dotted, no leading or trailing hyphen.
type domainTransform struct{}

func (domainTransform) Name() string { return "domain" }

func (domainTransform) Describe() string {
	return "Replaces a domain name with a unique synthetic one under example.test, which is reserved and can never resolve. It keeps the shape a domain check expects: lower case, dotted, no leading or trailing hyphen."
}

func (domainTransform) PreservesUniqueness() bool { return true }

func (domainTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*in)
	if trimmed == "" {
		// An empty or all whitespace input is returned unchanged.
		return in, nil
	}
	// Normalize: lower case and trim so that two spellings of one domain map
	// to the same output. The real column is compared case insensitively and
	// the CHECK in the control plane requires lower case.
	normalized := strings.ToLower(trimmed)
	sub := k.Sub(c)
	h := prf(sub, normalized)
	label := base32Encode(h, 13)
	// The base32 alphabet is lower case and contains only a-z and 2-7.
	// The encoded label is already lower case, but defensively lower case it
	// and verify it matches ^[a-z0-9]+$.
	label = strings.ToLower(label)
	for _, r := range label {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			// Should never happen with Crockford's base32, but guard anyway.
			return nil, fmt.Errorf("masking: domain transform produced invalid label %q", label)
		}
	}
	// Return label + "." + syntheticDomain (example.test), which satisfies
	// ^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$.
	return str(label + "." + syntheticDomain), nil
}

func base32Encode(v uint64, n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		b.WriteByte(base32Alphabet[v&31])
		v >>= 5
		if v == 0 && i < n-1 {
			// Refill from a rotation so that short values still fill the
			// width, keeping every masked local part the same length.
			v = (uint64(i) + 1) * 0x9E3779B97F4A7C15
		}
	}
	return b.String()
}

// nameTransform replaces a full name.
type nameTransform struct{}

func (nameTransform) Name() string { return "name" }

func (nameTransform) Describe() string {
	return "Replaces a person's name with a synthetic one of a similar shape, keeping the number of parts."
}

func (nameTransform) PreservesUniqueness() bool { return false }

func (nameTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	if strings.TrimSpace(*in) == "" {
		return in, nil
	}
	s := newPRFStream(k.Sub(c), *in)
	// The number of parts is preserved, because a form that renders a first
	// and last name separately behaves differently for a one word name.
	parts := len(strings.Fields(*in))
	switch {
	case parts <= 1:
		return str(givenNames[s.intn(len(givenNames))]), nil
	case parts == 2:
		return str(givenNames[s.intn(len(givenNames))] + " " + familyNames[s.intn(len(familyNames))]), nil
	default:
		middle := string(rune('A' + s.intn(26)))
		return str(givenNames[s.intn(len(givenNames))] + " " + middle + ". " +
			familyNames[s.intn(len(familyNames))]), nil
	}
}

type firstNameTransform struct{}

func (firstNameTransform) Name() string { return "first_name" }
func (firstNameTransform) Describe() string {
	return "Replaces a given name with a synthetic one."
}
func (firstNameTransform) PreservesUniqueness() bool { return false }
func (firstNameTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	if strings.TrimSpace(*in) == "" {
		return in, nil
	}
	s := newPRFStream(k.Sub(c), *in)
	return str(givenNames[s.intn(len(givenNames))]), nil
}

type lastNameTransform struct{}

func (lastNameTransform) Name() string { return "last_name" }
func (lastNameTransform) Describe() string {
	return "Replaces a family name with a synthetic one."
}
func (lastNameTransform) PreservesUniqueness() bool { return false }
func (lastNameTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	if strings.TrimSpace(*in) == "" {
		return in, nil
	}
	s := newPRFStream(k.Sub(c), *in)
	return str(familyNames[s.intn(len(familyNames))]), nil
}

// phoneTransform replaces each number in a value with one that nobody can have.
//
// Rewriting every digit at random made numbers that somebody has, and the scan
// of the copy rightly refused each one written with a plus. So the first digits
// are fixed. After country code 1 comes an area code, and an area code starts
// with 2 to 9 (the NXX format of the North American Numbering Plan), so +1 000
// is nobody's number and cannot become one. A code that is only unassigned, such
// as +999, which the ITU reserves for a future service, does not promise that,
// and common phone libraries cannot even read it. The numbers for fiction, 555
// 0100 to 0199, are a hundred for each area code.
//
// People write more than a number into such a field: whose it is, or when to
// call. Those letters are replaced as well, one by one.
//
// internal/verify excuses exactly madeUpInternational behind a plus.
type phoneTransform struct{}

const (
	// madeUpInternational starts a number that carries its country code.
	madeUpInternational = "1000"
	// madeUpNational starts one that does not. No area is known by 000. A few
	// countries dial abroad with 000, and no country code starts with 0, so a
	// number long enough to be read that way gets a fourth 0.
	madeUpNational     = "000"
	madeUpNationalLong = "0000"
	// shortestWholeNumber is the fewest digits of a whole number: a few small
	// countries have no longer ones. Anything shorter is an extension or a part.
	shortestWholeNumber = 5
	// withCountryCode is how many digits a number without a plus needs to be read
	// as one with a country code. Supabase keeps numbers that way. A national
	// number that does not start with 0 has ten or fewer nearly everywhere.
	withCountryCode = 11
	// longestNumber is the most digits a number has in ITU-T E.164, and
	// longestWithoutPlus the most that people write without a plus, as in
	// 55 11 91234 5678. More of them are two numbers.
	longestNumber      = 15
	longestWithoutPlus = 13
	// partOfNumber is how many digits the first of two numbers has at least.
	partOfNumber = 7
)

func (phoneTransform) Name() string { return "phone" }

func (phoneTransform) Describe() string {
	return "Replaces the digits of each phone number in the value, keeping the length and the punctuation. A number with a country code becomes one that starts with 1000, any other one starts with 000, and nobody can have either. Fewer than five digits only become other digits. Words beside the number are replaced too, except the ones that say what it is: ext, extn, extension, x, tel, sms, whatsapp, fax, mobile, sip, rcs, client, messenger, unknown and anonymous."
}

func (phoneTransform) PreservesUniqueness() bool { return false }

func (phoneTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	if out, ok, err := inJSON(phoneTransform{}, k, c, *in); ok || err != nil {
		return out, err
	}
	runes := []rune(*in)
	letters := phoneLetters(runes)
	subkey := k.Sub(c)
	makeUpNumbers(subkey, runes)
	replaceWords(newPRFStream(subkey, *in), runes, letters)
	return str(string(runes)), nil
}

// makeUpNumbers replaces the digits of every number in a value.
func makeUpNumbers(subkey []byte, runes []rune) {
	for start := 0; start < len(runes); {
		end := endOfNumber(runes, start)
		makeUpNumber(subkey, runes[start:end])
		start = end
	}
}

// replaceWords replaces the marked letters. A word that comes out as one that says
// what a number is, such as x, is drawn again: it would make the digits behind it an
// extension.
func replaceWords(s *prfStream, runes []rune, letters []bool) {
	last := latinSmall
	for start := 0; start < len(runes); start++ {
		end := start
		for end < len(runes) && letters[end] {
			end++
		}
		if end == start {
			continue
		}
		was, before := slices.Clone(runes[start:end]), last
		for again := true; again; again = phoneWords[strings.ToLower(string(runes[start:end]))] {
			last = before
			for i, r := range was {
				runes[start+i], last = otherLetter(s, r, last)
			}
		}
		start = end
	}
}

// insideNumber reports whether r can stand between the digits of one number.
func insideNumber(r rune) bool {
	switch r {
	case '.', '(', ')', '/', ' ':
		return true
	}
	return unicode.In(r, unicode.Zs, unicode.Pd, unicode.Cf)
}

// endOfNumber returns where the number that starts at start ends. A plus starts
// the next one, and so does whatever cannot stand inside a number, such as a comma
// or a letter. A slash can be a part of a number, and stands between two when a
// whole one is before it. Two numbers of the same form are two with any separator.
func endOfNumber(runes []rune, start int) int {
	digits, end := 0, start
	for ; end < len(runes); end++ {
		r := runes[end]
		if unicode.IsDigit(r) {
			digits++
		} else if end > start && (!insideNumber(r) || r == '/' && digits >= partOfNumber) {
			break
		}
	}
	if digits < 2*partOfNumber {
		return end
	}
	least := partOfNumber
	if strings.HasPrefix(strings.TrimLeftFunc(string(runes[start:end]), notDigit), "00") {
		least += len("00")
	}
	before := 0
	for i := start; i < end; i++ {
		if unicode.IsDigit(runes[i]) {
			before++
		} else if before >= least && twoAlike(runes[start:i], runes[i:end]) {
			return i
		}
	}
	return end
}

// twoAlike reports whether next begins with another number of the same form as
// before, as in "555-0132 555-0199", which has too few digits to say so itself.
func twoAlike(before, next []rune) bool {
	first := strings.TrimFunc(string(before), notDigit)
	second := strings.TrimLeftFunc(string(next), notDigit)
	form, rest := formOf(first), formOf(second)
	return strings.HasPrefix(rest, form) && !strings.HasPrefix(rest[len(form):], "0")
}

func notDigit(r rune) bool { return !unicode.IsDigit(r) }

// formOf writes 0 for every digit.
func formOf(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsDigit(r) {
			return '0'
		}
		return r
	}, s)
}

// makeUpNumber replaces the digits of one number.
func makeUpNumber(subkey []byte, number []rune) {
	var digits []rune
	for _, r := range number {
		if unicode.IsDigit(r) {
			digits = append(digits, r)
		}
	}
	if len(digits) == 0 {
		return
	}
	plus := number[0] == '+'
	prefix, whole, longest := "", digits, longestWithoutPlus
	switch {
	case len(digits) < shortestWholeNumber:
		if plus {
			prefix = "1"
		} else if digits[0] == '0' {
			prefix = "0"
		}
	case plus, len(digits) >= withCountryCode && len(digits) <= longestWithoutPlus && digits[0] != '0':
		prefix = madeUpInternational
	case len(digits) >= withCountryCode && digits[0] == '0' && digits[1] == '0' && digits[2] != '0':
		// 00 is how most countries dial abroad, and stands for the plus.
		prefix, whole = "00"+madeUpInternational, digits[2:]
		longest = longestNumber + len("00")
	case len(digits) >= withCountryCode:
		prefix = madeUpNationalLong
	default:
		prefix = madeUpNational
	}
	if plus {
		longest = longestNumber
	}
	// Drawn from the digits alone, so the same number written in another way still
	// gets the same digits after the first ones.
	s := newPRFStream(subkey, string(whole))
	seen, zeros := 0, 0
	for i, r := range number {
		if !unicode.IsDigit(r) {
			// Two numbers of different forms, and nothing says where the second one
			// starts. So it starts with 000 wherever that is.
			if len(digits) > longest && seen >= shortestWholeNumber {
				zeros = len(madeUpNational)
			}
			continue
		}
		if seen < len(prefix) {
			number[i] = rune(prefix[seen])
		} else if zeros > 0 {
			number[i] = '0'
		} else {
			number[i] = rune('0' + s.intn(10))
		}
		seen++
		zeros--
	}
}

// addressTransform replaces a street address.
type addressTransform struct{}

func (addressTransform) Name() string { return "address" }

func (addressTransform) Describe() string {
	return "Replaces a street address with a synthetic one of a similar shape."
}

func (addressTransform) PreservesUniqueness() bool { return false }

func (addressTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	if strings.TrimSpace(*in) == "" {
		return in, nil
	}
	s := newPRFStream(k.Sub(c), *in)
	return str(fmt.Sprintf("%d %s %s",
		1+s.intn(999),
		streetNames[s.intn(len(streetNames))],
		streetTypes[s.intn(len(streetTypes))])), nil
}

type cityTransform struct{}

func (cityTransform) Name() string { return "city" }
func (cityTransform) Describe() string {
	return "Replaces a city with a synthetic one."
}
func (cityTransform) PreservesUniqueness() bool { return false }
func (cityTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	if strings.TrimSpace(*in) == "" {
		return in, nil
	}
	s := newPRFStream(k.Sub(c), *in)
	return str(cityNames[s.intn(len(cityNames))]), nil
}

// regionTransform replaces a subdivision code.
//
// Two letters out, whatever went in, because that is the shape an address form
// validates and the shape the lexicon holds. A column that stores the full
// name of a state is a different column and wants a different rule; the
// description says so, so nobody finds out from the data.
type regionTransform struct{}

func (regionTransform) Name() string { return "region" }
func (regionTransform) Describe() string {
	return "Replaces a state or subdivision code with a synthetic two letter one. " +
		"For a column holding the full name of a region, use city or nullify instead."
}
func (regionTransform) PreservesUniqueness() bool { return false }
func (regionTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	if strings.TrimSpace(*in) == "" {
		return in, nil
	}
	s := newPRFStream(k.Sub(c), *in)
	return str(regionCodes[s.intn(len(regionCodes))]), nil
}

// postcodeTransform rewrites a postal code in place, keeping letters as
// letters and digits as digits so that the format still validates in every
// country's shape.
type postcodeTransform struct{}

func (postcodeTransform) Name() string { return "postcode" }

func (postcodeTransform) Describe() string {
	return "Rewrites a postal code in place, keeping letters as letters and digits as digits so the country's format still validates."
}

func (postcodeTransform) PreservesUniqueness() bool { return false }

// A postal code is a string with a format, so this is stringFPE's rewrite and
// not a copy of it.
//
// It was a copy: twenty identical lines, differing only in the order of two
// mutually exclusive switch cases and in which of them carried the comment
// explaining the rule. dupl found it, and running both proved they return the
// same bytes for every input. That is the dangerous shape, because somebody
// teaching postcode about outward codes would improve one of two identical
// functions and leave the other behind with nothing to say so.
//
// The two names stay. They are what a manifest writes, they describe different
// intents, and collapsing them would break every rules file that says postcode.
func (postcodeTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	return stringFPETransform{}.Apply(k, c, in)
}

type companyTransform struct{}

func (companyTransform) Name() string { return "company" }
func (companyTransform) Describe() string {
	return "Replaces a company name with a synthetic one that reads as a company."
}
func (companyTransform) PreservesUniqueness() bool { return false }
func (companyTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	if strings.TrimSpace(*in) == "" {
		return in, nil
	}
	s := newPRFStream(k.Sub(c), *in)
	return str(companyPrefixes[s.intn(len(companyPrefixes))] + " " +
		companySuffixes[s.intn(len(companySuffixes))]), nil
}

// uuidRemapTransform maps a UUID to another valid UUID, deterministically.
//
// This is the transform that keeps a schema joinable. A UUID primary key and
// every foreign key pointing at it are given the same Link, so they map
// identically and the relationship survives. Without it, masking a key column
// breaks every join in the database.
type uuidRemapTransform struct{}

func (uuidRemapTransform) Name() string { return "uuid_remap" }

func (uuidRemapTransform) Describe() string {
	return "Maps a UUID to a different valid UUID. Columns that share a link map identically, so foreign keys still join."
}

func (uuidRemapTransform) PreservesUniqueness() bool { return true }

func (uuidRemapTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	s := strings.TrimSpace(*in)
	if s == "" {
		return in, nil
	}
	if !looksLikeUUID(s) {
		return nil, fmt.Errorf(
			"masking: uuid_remap on %s received a value that is not a UUID; use hash_hex or string_fpe for that column",
			c)
	}
	b := prfBytes(k.Sub(c), strings.ToLower(s), 16)
	// Version 4 and the RFC 4122 variant, so that a library which validates
	// the version still accepts the result.
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	out := h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32]
	// The original's case is preserved so that a column comparing text rather
	// than the uuid type behaves the same.
	if s == strings.ToUpper(s) && strings.ContainsAny(s, "ABCDEF") {
		out = strings.ToUpper(out)
	}
	return str(out), nil
}

func looksLikeUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		switch i {
		case 8, 13, 18, 23:
			if r != '-' {
				return false
			}
		default:
			isHex := (r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')
			if !isHex {
				return false
			}
		}
	}
	return true
}

// intFPETransform replaces an integer with another of the same digit count.
//
// Preserving the digit count is what keeps a check constraint on magnitude
// satisfied, and what keeps a column that a user interface right aligns from
// suddenly rendering at a different width.
type intFPETransform struct{}

func (intFPETransform) Name() string { return "int_fpe" }

func (intFPETransform) Describe() string {
	return "Replaces an integer with a different one of the same digit count and sign, so range checks and column widths still hold."
}

func (intFPETransform) PreservesUniqueness() bool { return false }

func (intFPETransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	s := strings.TrimSpace(*in)
	if s == "" {
		return in, nil
	}
	neg := strings.HasPrefix(s, "-")
	digits := strings.TrimPrefix(s, "-")
	n, err := strconv.ParseUint(digits, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("masking: int_fpe on %s received %s, which is not an integer", c, describeValue(*in))
	}
	width := len(digits)
	// Zero maps to zero. A count of zero, a balance of zero, and an identifier
	// of zero all mean something specific, and inventing a value for them
	// changes what the data says.
	if n == 0 {
		return in, nil
	}
	lo := uint64(1)
	for i := 1; i < width; i++ {
		lo *= 10
	}
	hi := lo * 10
	if width == 1 {
		lo = 1
		hi = 10
	}
	span := hi - lo
	out := lo + (prf(k.Sub(c), s) % span)
	text := strconv.FormatUint(out, 10)
	if neg {
		text = "-" + text
	}
	return str(text), nil
}

// stringFPETransform replaces a string with one of the same length and
// character classes.
//
// This is the general purpose transform for an identifier with a format:
// an order reference, a licence key, an account code. Class preservation means
// a regular expression check constraint on the column still matches.
type stringFPETransform struct{}

func (stringFPETransform) Name() string { return "string_fpe" }

func (stringFPETransform) Describe() string {
	return "Replaces a string with one of the same length, keeping digits as digits and letters as letters of the same alphabet so a format check still matches."
}

func (stringFPETransform) PreservesUniqueness() bool { return false }

func (stringFPETransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	if *in == "" {
		return in, nil
	}
	if out, ok, err := inJSON(stringFPETransform{}, k, c, *in); ok || err != nil {
		return out, err
	}
	s := newPRFStream(k.Sub(c), *in)
	runes := []rune(*in)
	last := latinSmall
	for i, r := range runes {
		switch {
		case unicode.IsDigit(r):
			runes[i] = rune('0' + s.intn(10))
		case r >= 'a' && r <= 'z':
			runes[i] = rune('a' + s.intn(26))
		case r >= 'A' && r <= 'Z':
			runes[i] = rune('A' + s.intn(26))
		default:
			runes[i], last = otherLetter(s, r, last)
		}
		// Everything else is punctuation or structure and is left alone, which
		// is what preserves the format.
	}
	return str(string(runes)), nil
}

// dateShiftTransform moves a timestamp by a per record offset.
//
// The offset is derived from the value itself, so the same instant always
// moves to the same instant, and ordering between two rows is preserved when
// they carry the same value. What it deliberately does not preserve is the
// exact interval between two different timestamps, since that interval is
// often the identifying detail: a signup and a first purchase four minutes
// apart is a fingerprint.
type dateShiftTransform struct{}

func (dateShiftTransform) Name() string { return "date_shift" }

func (dateShiftTransform) Describe() string {
	return "Moves a date or timestamp by a deterministic offset of up to a year, keeping its format and its time of day."
}

func (dateShiftTransform) PreservesUniqueness() bool { return false }

// dateLayouts are the spellings Postgres hands back for date and timestamp
// columns. The output keeps whichever layout the input used, because a text
// column holding a date is compared as text.
var dateLayouts = []string{
	"2006-01-02 15:04:05.999999-07",
	"2006-01-02 15:04:05.999999-07:00",
	"2006-01-02T15:04:05.999999Z07:00",
	"2006-01-02 15:04:05.999999",
	"2006-01-02T15:04:05Z07:00",
	"2006-01-02 15:04:05",
	"2006-01-02T15:04:05",
	"2006-01-02",
	"15:04:05",
}

func (dateShiftTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	s := strings.TrimSpace(*in)
	if s == "" {
		return in, nil
	}
	for _, layout := range dateLayouts {
		t, err := time.Parse(layout, s)
		if err != nil {
			continue
		}
		// Up to a year in either direction, in whole days, so that a date only
		// column stays a whole date and a weekday sensitive report still has
		// weekdays.
		days := int(prf(k.Sub(c), s)%730) - 365
		shifted := t.AddDate(0, 0, days)
		if layout == "15:04:05" {
			// A bare time has no date to shift, so the seconds move instead.
			shifted = t.Add(time.Duration(prf(k.Sub(c), s)%3600) * time.Second)
		}
		return str(shifted.Format(layout)), nil
	}
	return nil, fmt.Errorf("masking: date_shift on %s could not parse %s as a date or timestamp", c, describeValue(s))
}

// numericNoiseTransform perturbs a number by a bounded percentage.
//
// It exists for columns where the distribution matters and the exact value
// does not: an amount, a score, a duration. The perturbation is bounded so
// that a sum over the table stays the right order of magnitude, which keeps a
// dashboard built on that sum looking plausible.
type numericNoiseTransform struct{}

func (numericNoiseTransform) Name() string { return "numeric_noise" }

func (numericNoiseTransform) Describe() string {
	return "Moves a number by up to ten percent, keeping its sign, scale, and decimal places, so totals stay the right order of magnitude."
}

func (numericNoiseTransform) PreservesUniqueness() bool { return false }

func (numericNoiseTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	s := strings.TrimSpace(*in)
	if s == "" {
		return in, nil
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return nil, fmt.Errorf("masking: numeric_noise on %s received %s, which is not a number", c, describeValue(*in))
	}
	if v == 0 {
		// Zero is a statement, not a magnitude. Perturbing it would turn "no
		// balance" into "a small balance", which is a different fact.
		return in, nil
	}
	// The scale is preserved so that a numeric(10,2) column still holds two
	// decimal places and does not fail its own type.
	places := 0
	if dot := strings.IndexByte(s, '.'); dot >= 0 {
		places = len(s) - dot - 1
	}
	factor := 0.9 + float64(prf(k.Sub(c), s)%2001)/10000.0 // 0.9 to 1.1
	out := v * factor
	if math.IsInf(out, 0) || math.IsNaN(out) {
		return in, nil
	}
	return str(strconv.FormatFloat(out, 'f', places, 64)), nil
}

// nullifyTransform empties a column.
//
// It is the default for a text column with no rule, because a column nobody
// classified is a column nobody has confirmed is safe, and the safe answer for
// free text is to remove it. The planner lists every column it nullified so
// that a user can allowlist the ones that were fine.
type nullifyTransform struct{}

func (nullifyTransform) Name() string { return "nullify" }

func (nullifyTransform) Describe() string {
	return "Sets every row to NULL. Use this to empty a column that allows NULL."
}

func (nullifyTransform) PreservesUniqueness() bool { return false }

func (nullifyTransform) Apply(_ *Key, _ Column, _ *string) (*string, error) {
	return nil, nil
}

// emptyStringTransform writes an empty string, and keeps a null as null.
//
// A null stays null like every other transform, and a column that held one was
// already unreadable to the application in production. GoTrue
// scans auth.users.email_change, phone_change and six token columns into a Go
// string, so a null in any of them makes every lookup of that user fail with
// "Database error finding user" and the hosted user list answer 500 (fifth
// Posthouse proof). Supabase writes ” there for a user with nothing pending,
// so ” is the honest value for a copy, where nullify was the defect and a hash
// keeps a token-shaped value that was never needed.
type emptyStringTransform struct{}

func (emptyStringTransform) Name() string { return "empty_string" }

func (emptyStringTransform) Describe() string {
	return "Sets the column to an empty string. For a string column an application reads as never null, where nullify would break the reader and a hash would keep a value that is not needed."
}

func (emptyStringTransform) PreservesUniqueness() bool { return false }

func (emptyStringTransform) Apply(_ *Key, _ Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	return str(""), nil
}

// emptyJSONTransform empties a JSON column without removing it.
//
// It exists because `nullify` cannot do this job and the shape it cannot do it
// for is everywhere. `jsonb NOT NULL DEFAULT '{}'` is how most schemas hold a
// payload, a detail blob, or a set of attributes, and every one of those is
// free-form: whatever the code that wrote it decided to put there, which over a
// year is everything, including addresses. Nullify is refused on the column by
// the planner, correctly, because the constraint would fail partway through and
// leave the table half masked. So without this the only options were to copy
// the column verbatim or to make the whole plan unrunnable.
//
// What it writes is an empty value of the same kind, so a reader that indexes
// into an array still finds an array and one that reads a key still finds an
// object. A row's structure survives and its contents do not, which is exactly
// what emptying is supposed to mean.
type emptyJSONTransform struct{}

func (emptyJSONTransform) Name() string { return "empty_json" }

func (emptyJSONTransform) Describe() string {
	return "Replaces a JSON value with an empty one of the same kind, an object or an array. " +
		"A bare null stays. This is what empties a JSON column that cannot hold null, which nullify cannot do."
}

// Every row becomes the same two characters, so nothing is distinct afterwards.
func (emptyJSONTransform) PreservesUniqueness() bool { return false }

func (emptyJSONTransform) Apply(_ *Key, _ Column, in *string) (*string, error) {
	if nullOK(in) {
		return in, nil
	}
	if strings.TrimSpace(*in) == "null" {
		return in, nil // empty already, and an application tells it from an object
	}
	// The kind is decided by the first character that is not whitespace, which
	// is what Postgres itself renders: an array starts with `[` and everything
	// else is replaced by an object. A scalar becomes `{}` rather than staying
	// a scalar, because a scalar in a free-form column is a value somebody put
	// there and the point is to remove it.
	if strings.HasPrefix(strings.TrimSpace(*in), "[") {
		return str("[]"), nil
	}
	return str("{}"), nil
}

// hashHexTransform replaces a value with a keyed hash.
//
// It is the transform for a value whose only job is to be compared for
// equality: an external identifier, a device token, an opaque key. It
// preserves uniqueness and destroys everything else.
type hashHexTransform struct{}

func (hashHexTransform) Name() string { return "hash_hex" }

func (hashHexTransform) Describe() string {
	return "Replaces a value with a keyed hash of the same length. Equality is preserved and nothing else is."
}

func (hashHexTransform) PreservesUniqueness() bool { return true }

func (hashHexTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	if *in == "" {
		return in, nil
	}
	// The output is the same length as the input, so a column with a length
	// constraint or a fixed width type still fits.
	width := len([]rune(*in))
	if width > 128 {
		width = 128
	}
	b := prfBytes(k.Sub(c), *in, (width+1)/2)
	return str(hex.EncodeToString(b)[:width]), nil
}

// usernameTransform replaces a handle while keeping it unique.
type usernameTransform struct{}

func (usernameTransform) Name() string { return "username" }

func (usernameTransform) Describe() string {
	return "Replaces a handle with a unique synthetic one made of a word and a number."
}

func (usernameTransform) PreservesUniqueness() bool { return true }

func (usernameTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	if *in == "" {
		return in, nil
	}
	sub := k.Sub(c)
	h := prf(sub, strings.ToLower(*in))
	word := strings.ToLower(givenNames[h%uint64(len(givenNames))])
	return str(fmt.Sprintf("%s-%s", word, base32Encode(h, 8))), nil
}

// ipTransform replaces an address while keeping it in a documentation range.
type ipTransform struct{}

func (ipTransform) Name() string { return "ip" }

func (ipTransform) Describe() string {
	return "Replaces an IP address with one from a documentation range reserved by RFC 5737, which can never route anywhere."
}

func (ipTransform) PreservesUniqueness() bool { return false }

func (ipTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	s := strings.TrimSpace(*in)
	if s == "" {
		return in, nil
	}
	if strings.Contains(s, ":") {
		// IPv6 documentation prefix from RFC 3849. The first two groups are
		// fixed by the reservation; the remaining six are derived.
		b := prfBytes(k.Sub(c), s, 12)
		return str(fmt.Sprintf("2001:db8:%02x%02x:%02x%02x:%02x%02x:%02x%02x:%02x%02x:%02x%02x",
			b[0], b[1], b[2], b[3], b[4], b[5], b[6], b[7], b[8], b[9], b[10], b[11])), nil
	}
	b := prfBytes(k.Sub(c), s, 2)
	// 192.0.2.0/24 is reserved for documentation and is not routable.
	return str(fmt.Sprintf("192.0.2.%d", b[0])), nil
}

// urlTransform keeps a URL's structure and replaces its identifying parts.
type urlTransform struct{}

func (urlTransform) Name() string { return "url" }

func (urlTransform) Describe() string {
	return "Keeps a URL's scheme and path shape, replacing its host with a synthetic one at example.test."
}

func (urlTransform) PreservesUniqueness() bool { return false }

func (urlTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	s := strings.TrimSpace(*in)
	if s == "" {
		return in, nil
	}
	scheme := "https://"
	rest := s
	if i := strings.Index(s, "://"); i >= 0 {
		scheme, rest = s[:i+3], s[i+3:]
	}
	pathPart := ""
	if i := strings.IndexByte(rest, '/'); i >= 0 {
		pathPart = rest[i:]
	}
	stream := newPRFStream(k.Sub(c), s)
	host := strings.ToLower(companyPrefixes[stream.intn(len(companyPrefixes))]) + "." + syntheticDomain
	// The path is rewritten too, since a path routinely carries an identifier.
	if pathPart != "" {
		segments := strings.Split(pathPart, "/")
		for i, seg := range segments {
			if seg == "" {
				continue
			}
			b := prfBytes(k.Sub(c), s+"/"+strconv.Itoa(i), 4)
			segments[i] = hex.EncodeToString(b)[:min(len(seg), 8)]
		}
		pathPart = strings.Join(segments, "/")
	}
	return str(scheme + host + pathPart), nil
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// creditCardTransform replaces a card number with a Luhn valid test number.
//
// Luhn validity matters: a payment form validates the check digit client side,
// so a masked number that fails it makes a checkout flow untestable. The
// prefixes used are the ones every payment processor documents as test cards,
// so a number that escapes into a real system is rejected as a test card
// rather than charged.
type creditCardTransform struct{}

func (creditCardTransform) Name() string { return "credit_card" }

func (creditCardTransform) Describe() string {
	return "Replaces a card number with a Luhn valid test number, so a payment form still validates it and no real card is ever present."
}

func (creditCardTransform) PreservesUniqueness() bool { return false }

func (creditCardTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	s := strings.TrimSpace(*in)
	if s == "" {
		return in, nil
	}
	digits := 0
	for _, r := range s {
		if unicode.IsDigit(r) {
			digits++
		}
	}
	if digits < 12 || digits > 19 {
		return nil, fmt.Errorf(
			"masking: credit_card on %s received a value with %d digits, which is not a card number", c, digits)
	}
	// 4242... is the test prefix every processor documents.
	body := "4242"
	stream := newPRFStream(k.Sub(c), s)
	for len(body) < digits-1 {
		body += strconv.Itoa(stream.intn(10))
	}
	body += strconv.Itoa(luhnCheckDigit(body))

	// The separators of the original are restored, so a column that stored a
	// spaced number still holds a spaced number.
	var out strings.Builder
	pos := 0
	for _, r := range s {
		if unicode.IsDigit(r) {
			out.WriteByte(body[pos])
			pos++
			continue
		}
		out.WriteRune(r)
	}
	return str(out.String()), nil
}

// luhnCheckDigit returns the digit that makes a number pass the Luhn check.
func luhnCheckDigit(body string) int {
	sum, double := 0, true
	for i := len(body) - 1; i >= 0; i-- {
		d := int(body[i] - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		double = !double
		sum += d
	}
	return (10 - sum%10) % 10
}

// freeTextTransform replaces prose with prose of the same length.
//
// Keeping the length is the point. A column holding a review or a support note
// is rendered somewhere, and replacing three paragraphs with the word "text"
// means the layout that has to hold three paragraphs is never exercised.
type freeTextTransform struct{}

func (freeTextTransform) Name() string { return "free_text" }

func (freeTextTransform) Describe() string {
	return "Replaces prose with synthetic prose of the same length, so a layout built for three paragraphs still gets three paragraphs."
}

func (freeTextTransform) PreservesUniqueness() bool { return false }

func (freeTextTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	if *in == "" {
		return in, nil
	}
	target := len([]rune(*in))
	s := newPRFStream(k.Sub(c), *in)
	var b strings.Builder
	b.Grow(target + 16)
	for b.Len() < target {
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(sentenceWords[s.intn(len(sentenceWords))])
	}
	out := []rune(b.String())
	if len(out) > target {
		out = out[:target]
	}
	// A truncated last word is trimmed rather than left as a fragment, unless
	// trimming would empty the value.
	text := strings.TrimRight(string(out), " ")
	if i := strings.LastIndexByte(text, ' '); i > 0 && len(text) == target {
		text = text[:i] + strings.Repeat(".", target-i)
	}
	// The cut can land on the space between two words, and trimming that space
	// left the value one short: a four character value came back as three,
	// which CHECK (char_length(last4) = 4) refuses. Padded to the input's
	// length exactly, the same way a trimmed fragment is, which also covers a
	// value the trim emptied. The words are ASCII, so bytes count runes here.
	if len(text) < target {
		text += strings.Repeat(".", target-len(text))
	}
	return str(text), nil
}

// preserveTransform leaves a value alone.
//
// It exists so that "this column is fine" is something a rules file states
// explicitly rather than omits. An omission is indistinguishable from an
// oversight; a preserve rule is a decision someone made and a reviewer can
// question.
type preserveTransform struct{}

// PreserveTransform is the name of the transform that leaves a value alone.
//
// Named, because the plan treats it unlike every other transform: a preserved
// column is recorded as reviewed and nothing is written to it.
const PreserveTransform = "preserve"

func (preserveTransform) Name() string { return PreserveTransform }

func (preserveTransform) Describe() string {
	return "Leaves the value unchanged. Use it to record that a column was reviewed and found safe, rather than leaving it out."
}

func (preserveTransform) PreservesUniqueness() bool { return true }

func (preserveTransform) Apply(_ *Key, _ Column, in *string) (*string, error) {
	return in, nil
}

// prefixedIDTransform replaces a third party object identifier while keeping
// the prefix that says what kind of thing it is.
//
// A Stripe customer id is cus_ followed by fourteen base62 characters, a
// subscription is sub_ and twenty four, and the application never parses the
// body: it stores the id, compares it, and hands it back to Stripe. What it
// does look at is the prefix, and a value with the wrong one is a value the
// billing code refuses on sight. So the prefix survives, everything up to and
// including the last underscore, and the body is replaced by a keyed hash of
// the same length rendered as lowercase hex.
//
// Lowercase hex on purpose. A real identifier is random base62 and all but
// certainly carries a capital letter; the verification scan's provider
// identifier detector requires one, so a masked body never reads as a real
// one. That is the same arrangement the email transform has with its reserved
// domains: the shape says which side of the mask a value is on.
//
// Equality is preserved and nothing else is, which is what an identifier that
// is joined on across five tables and never displayed wants. Uniqueness is
// preserved by construction: the body is a hash of the whole value, so two
// distinct inputs collide only if the hash does.
type prefixedIDTransform struct{}

func (prefixedIDTransform) Name() string { return "prefixed_id" }

func (prefixedIDTransform) Describe() string {
	return "Replaces a third party identifier such as cus_ABC123 with one of the same length and prefix, the body being a keyed hash in lowercase hex. Equality and joins survive; the real account it pointed at does not."
}

func (prefixedIDTransform) PreservesUniqueness() bool { return true }

func (prefixedIDTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	if *in == "" {
		return in, nil
	}
	prefix, body := "", *in
	if i := strings.LastIndexByte(*in, '_'); i >= 0 {
		prefix, body = (*in)[:i+1], (*in)[i+1:]
	}
	// At least sixteen characters of body, so an identifier with a short one
	// still gets sixty four bits of hash behind it and cannot be found by
	// enumerating the space. A longer original keeps its own length.
	width := len([]rune(body))
	if width < 16 {
		width = 16
	}
	if width > 128 {
		width = 128
	}
	// The hash is over the whole value rather than the body, so cus_x and
	// sub_x, which are different things, do not share a body.
	b := prfBytes(k.Sub(c), *in, (width+1)/2)
	return str(prefix + hex.EncodeToString(b)[:width]), nil
}

// repositoryTransform replaces an owner/name the way GitHub spells it.
//
// It exists because of one column, repositories.full_name, and one argument
// about it. The column is the customer's real GitHub organization and
// repository, which names the customer as surely as their company name does,
// and the same rules file already replaces that customer's GitHub handle in
// two other tables with the username transform. Leaving the repository name
// alone put the handle back in a third. Hashing it would have kept the
// customer out and made the environment matrix, which is a list of these
// names, unreadable.
//
// So each half is replaced the way a handle is. The owner goes through the
// username transform under the column's own link, which is how it comes out
// as the SAME synthetic handle the organization's github_login gets when the
// two rules share a link; the name goes through it under a derived identity,
// so the two halves cannot be told to be one value. The result reads as a
// repository, sorts as one, and stays unique per owner because both halves
// are unique in their own right.
type repositoryTransform struct{}

func (repositoryTransform) Name() string { return "repository" }

func (repositoryTransform) Describe() string {
	return "Replaces an owner/name repository reference with synthetic handles for both halves, the owner masking identically to a username column that shares its link."
}

func (repositoryTransform) PreservesUniqueness() bool { return true }

func (repositoryTransform) Apply(k *Key, c Column, in *string) (*string, error) {
	if nullOK(in) {
		return nil, nil
	}
	if *in == "" {
		return in, nil
	}
	owner, name, found := strings.Cut(*in, "/")
	if !found {
		// Not owner/name, so there is no owner to keep in step with anything.
		// A handle is still the honest replacement.
		return usernameTransform{}.Apply(k, c, in)
	}
	maskedOwner, err := usernameTransform{}.Apply(k, c, &owner)
	if err != nil {
		return nil, err
	}
	nameCol := Column{Schema: c.Schema, Table: c.Table, Name: c.Name + "/name"}
	if c.Link != "" {
		nameCol = Column{Link: c.Link + "/name"}
	}
	maskedName, err := usernameTransform{}.Apply(k, nameCol, &name)
	if err != nil {
		return nil, err
	}
	return str(*maskedOwner + "/" + *maskedName), nil
}

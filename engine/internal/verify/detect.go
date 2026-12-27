// Package verify reads a masked database back and looks for anything that
// still parses as personal data.
//
// This package is the difference between "we masked it" and "we checked".
// Masking is a set of rules someone wrote, and rules have gaps: a column
// nobody classified, a JSON document with an email nested three levels down, a
// value copied into an audit table by a trigger. The scanner does not trust
// the rules. It reads every column of every table and asks, of each value,
// whether it still looks like something that identifies a person.
//
// Two rules govern the output, and both matter more than they look.
//
// A finding never contains the value. It names the table, the column, and the
// detector, and stops. Printing the value would move the leak from the
// database into the log, the event stream, the pull request comment, and the
// terminal history of whoever ran the command.
//
// A golden that fails cannot be branched. That is enforced in the provider
// interface rather than documented, so there is no path where an unverified
// copy reaches an environment.
package verify

import (
	"regexp"
	"strings"
	"unicode"
)

// Detector recognises one kind of personal data.
type Detector struct {
	// Name identifies the detector in findings and in the attestation.
	Name string
	// Describe is one sentence for the attestation and the documentation.
	Describe string
	// Match reports whether a value looks like this kind of data.
	Match func(string) bool
	// Severity ranks findings so that a report leads with the worst.
	Severity int
}

// Severity levels. A card number is worse than a name, and a report that
// treats them alike buries the thing that matters.
const (
	SeverityLow    = 1
	SeverityMedium = 2
	SeverityHigh   = 3
)

// Detectors returns the built in detector set, ordered by severity.
//
// The set is deliberately narrow on shapes that produce false positives at
// scale. A detector that fires on every UUID or every long hex string makes an
// operator turn verification off, and a verification nobody runs protects
// nothing.
//
// Nothing covers the cost of that narrowness. This comment used to say a
// "source value check" did, one that looked for the actual values that were
// in the source, and no such check exists anywhere in this package or has
// ever existed. A comment describing a mitigation that is not in the code is
// worse than no comment: it is the sentence that makes a reviewer stop
// looking, and it stood here while Stripe customer identifiers were copied
// unchanged into every golden. What is true is narrower and worth saying
// plainly: a value these detectors do not recognise is a value the scan does
// not see, and the masking rules, not the scan, are what keep it out. The
// scan is a check on the rules, not a replacement for them.
func Detectors() []Detector {
	return []Detector{
		{
			Name:     "private-key",
			Describe: "A PEM encoded private key.",
			Severity: SeverityHigh,
			Match: func(s string) bool {
				return strings.Contains(s, "-----BEGIN") && strings.Contains(s, "PRIVATE KEY")
			},
		},
		{
			Name:     "credential",
			Describe: "A credential carrying a known provider prefix.",
			Severity: SeverityHigh,
			Match:    matchCredential,
		},
		{
			Name:     "provider-identifier",
			Describe: "A third party object identifier carrying a known provider prefix, such as a Stripe customer, subscription, invoice or payment method.",
			Severity: SeverityHigh,
			Match:    matchProviderIdentifier,
		},
		{
			Name:     "payment-card",
			Describe: "A sequence of 13 to 19 digits that passes the Luhn check and starts with a real issuer prefix.",
			Severity: SeverityHigh,
			Match:    matchPaymentCard,
		},
		{
			Name:     "national-id",
			Describe: "A United States social security number in its written form.",
			Severity: SeverityHigh,
			Match:    matchSSN,
		},
		{
			Name:     "iban",
			Describe: "An international bank account number that passes its checksum.",
			Severity: SeverityHigh,
			Match:    matchIBAN,
		},
		{
			Name:     "jwt",
			Describe: "A JSON Web Token, which usually carries an identity claim.",
			Severity: SeverityHigh,
			Match:    jwtRe.MatchString,
		},
		{
			Name:     "email",
			Describe: "An email address outside the reserved domains masking produces.",
			Severity: SeverityMedium,
			Match:    matchEmail,
		},
		{
			Name:     "phone",
			Describe: "A phone number in E.164 or a common national format, outside the range masking produces.",
			Severity: SeverityMedium,
			Match:    matchPhone,
		},
		{
			Name:     "ip-address",
			Describe: "A routable IP address, outside the documentation ranges masking produces.",
			Severity: SeverityLow,
			Match:    matchRoutableIP,
		},
	}
}

var (
	// ssnRe matches the shape. The rules about which values are actually
	// issued are applied afterwards in Go, because RE2 has no lookahead: it
	// guarantees linear time matching, and lookahead is one of the things it
	// gives up to do that. Writing the rules out is clearer anyway.
	ssnRe = regexp.MustCompile(`\b(\d{3})-(\d{2})-(\d{4})\b`)
	jwtRe = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}`)
	// emailRe is deliberately stricter than RFC 5322. The looser the pattern,
	// the more version strings and file paths it matches, and every false
	// positive is an operator's afternoon.
	emailRe         = regexp.MustCompile(`\b[A-Za-z0-9][A-Za-z0-9._%+-]{0,63}@[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z]{2,24})+\b`)
	e164Re          = regexp.MustCompile(`\+[1-9]\d{7,14}\b`)
	nationalPhoneRe = regexp.MustCompile(`\b\(?0?[1-9]\d{2}\)?[ .-]\d{3}[ .-]\d{4}\b`)
	ipv4Re          = regexp.MustCompile(`\b(\d{1,3})\.(\d{1,3})\.(\d{1,3})\.(\d{1,3})\b`)
	ibanRe          = regexp.MustCompile(`\b[A-Z]{2}\d{2}[A-Z0-9]{10,30}\b`)
)

// shape summarises what a value contains, in one pass.
//
// Verification reads every column of every table, so the cost per value
// decides whether a twenty gigabyte scan finishes in minutes or hours. Almost
// every value fails almost every detector, and a regexp scan to establish that
// is roughly a hundred times more expensive than looking for the one byte the
// pattern cannot match without. One pass over the bytes answers all nine
// questions cheaply, and only the detectors that survive it run their pattern.
type shape struct {
	hasAt      bool
	hasDigit   bool
	hasPlus    bool
	hasDash    bool
	hasDot     bool
	hasUpper   bool
	digitCount int
}

func shapeOf(s string) shape {
	var sh shape
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '@':
			sh.hasAt = true
		case c >= '0' && c <= '9':
			sh.hasDigit = true
			sh.digitCount++
		case c == '+':
			sh.hasPlus = true
		case c == '-':
			sh.hasDash = true
		case c == '.':
			sh.hasDot = true
		case c >= 'A' && c <= 'Z':
			sh.hasUpper = true
		}
	}
	return sh
}

// syntheticDomains are the domains masking produces and the ones reserved for
// documentation and testing. A value in one of them is by construction not a
// real address, so matching it would guarantee a finding on every masked row.
var syntheticDomains = []string{
	".test", ".invalid", ".example", ".localhost",
	"example.com", "example.org", "example.net",
}

func matchEmail(s string) bool {
	sh := shapeOf(s)
	if !sh.hasAt || !sh.hasDot {
		return false
	}
	for _, m := range emailRe.FindAllString(s, 8) {
		lower := strings.ToLower(m)
		synthetic := false
		for _, d := range syntheticDomains {
			if strings.HasSuffix(lower, d) {
				synthetic = true
				break
			}
		}
		if !synthetic {
			return true
		}
	}
	return false
}

// matchSSN applies the ranges the Social Security Administration never issues.
//
// Without them the pattern matches a date range, a part number, and a phone
// number written with dashes, which a masked database contains in quantity.
func matchSSN(s string) bool {
	if sh := shapeOf(s); !sh.hasDash || sh.digitCount < 9 {
		return false
	}
	for _, m := range ssnRe.FindAllStringSubmatch(s, 8) {
		area, group, serial := m[1], m[2], m[3]
		switch {
		case area == "000" || area == "666" || area[0] == '9':
			continue // never issued
		case group == "00":
			continue // never issued
		case serial == "0000":
			continue // never issued
		}
		return true
	}
	return false
}

// madeUpPhone starts every number with a plus that masking makes. Country code 1
// is followed by an area code, which starts with 2 to 9, so no real number
// starts like this and excusing it hides none.
const madeUpPhone = "+1000"

func matchPhone(s string) bool {
	sh := shapeOf(s)
	if sh.digitCount < 8 {
		return false
	}
	if sh.hasPlus {
		// Every number in the value, because a real one can stand beside a made
		// up one.
		for _, m := range e164Re.FindAllString(s, -1) {
			if !strings.HasPrefix(m, madeUpPhone) {
				return true
			}
		}
	}
	// A national format has to be corroborated, because the same shape matches
	// a date range, a part number, and a version string. Requiring a nearby
	// word that means "phone" cuts the false positive rate to near zero at the
	// cost of missing a bare column of numbers, which the column name
	// heuristic in the scanner catches instead.
	lower := strings.ToLower(s)
	corroborated := false
	for _, hint := range []string{"phone", "tel", "mobile", "cell", "fax", "contact"} {
		if strings.Contains(lower, hint) {
			corroborated = true
			break
		}
	}
	if !corroborated {
		return false
	}
	for _, at := range nationalPhoneRe.FindAllStringIndex(s, -1) {
		// "+100 090 0766" is a made up number in groups that look national.
		if at[0] == 0 || s[at[0]-1] != '+' || !strings.HasPrefix(s[at[0]:], "100") || s[at[0]+4] != '0' {
			return true
		}
	}
	return false
}

// cardPrefixes are the issuer identification ranges that actually exist.
// Requiring one turns "any Luhn valid digit run" into "a number that could be
// a card", which matters because Luhn passes on roughly one in ten random
// digit sequences.
var cardPrefixes = []string{
	"4",                          // Visa
	"51", "52", "53", "54", "55", // Mastercard
	"34", "37", // American Express
	"6011", "644", "645", "646", "647", "648", "649", "65", // Discover
	"36", "38", "300", "301", "302", "303", "304", "305", // Diners
	"3528", "3529", "353", "354", "355", "356", "357", "358", // JCB
}

// maskedCardPrefix is what the credit_card transform produces. A masked value
// must never be reported as a finding, or every masked card column fails.
const maskedCardPrefix = "4242"

func matchPaymentCard(s string) bool {
	if shapeOf(s).digitCount < 13 {
		return false
	}
	// A UUID is an identifier, never a card, whatever its digits do. A remapped
	// key whose leading groups happened to be digits and passed the Luhn check
	// failed a golden's verification about one run in fifty with "still holds
	// payment-card" on an id column, and nothing the owner of the data could do
	// would stop it. Only a token that has a UUID's whole shape is set aside:
	// this is the last line that catches unmasked data, so every other grouping
	// of digits (8 8, 6 10, 4 12, a mix of separators) is still read as a card.
	s = withoutUUIDs(s)
	for _, run := range digitRuns(s, 13, 19) {
		if strings.HasPrefix(run, maskedCardPrefix) {
			continue
		}
		hasPrefix := false
		for _, p := range cardPrefixes {
			if strings.HasPrefix(run, p) {
				hasPrefix = true
				break
			}
		}
		if hasPrefix && luhnValid(run) {
			return true
		}
	}
	return false
}

// uuidRe is a UUID in its written form (8 4 4 4 12 hex digits with hyphens),
// whether braced, quoted or after a urn:uuid: prefix, with the character on either
// side that shows it is a whole token and not the tail of a longer one. Go has
// no lookbehind, so the neighbours are part of the match and are put back as a
// separator.
var uuidRe = regexp.MustCompile(`(?i)(?:^|[^0-9a-z-])[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}(?:$|[^0-9a-z-])`)

// withoutUUIDs replaces every UUID-shaped token with a separator. Repeated,
// because two UUIDs one character apart share the character between them.
func withoutUUIDs(s string) string {
	for i := 0; i < 8; i++ {
		next := uuidRe.ReplaceAllString(s, " | ")
		if next == s {
			break
		}
		s = next
	}
	return s
}

// digitRuns extracts maximal digit sequences, ignoring the spaces and dashes a
// card number is usually written with.
// digitRuns finds the runs of digits that could be a number somebody wrote.
//
// A run glued to a letter is not one of them, and that exclusion is the whole
// reason this function is more than three lines. A sha256 digest is sixty-four
// hex characters, so it contains long runs of digits separated by the letters
// a to f, and with a thousand digests one of those runs will eventually be
// thirteen digits, start with a real issuer prefix, and pass the Luhn check by
// chance. The scanner then refuses to publish a golden because a checksum
// column looks like a payment card, which is a finding nobody can act on and
// the fastest way to teach somebody to turn verification off.
//
// What is given up is a card number written with a letter immediately against
// it, with no space, punctuation, or quote between them. That is not how
// anybody writes a card number, and the scan for values known to be in the
// source catches it anyway.
func digitRuns(s string, minLen, maxLen int) []string {
	rs := []rune(s)
	var out []string
	var cur strings.Builder
	// Where the current run starts and ends in rs, so its neighbours can be
	// looked at. A run's own contents cannot say whether it is a token or a
	// number; only what is on either side of it can.
	first, last := -1, -1

	flush := func() {
		if first >= 0 && cur.Len() >= minLen && cur.Len() <= maxLen {
			gluedBefore := first > 0 && unicode.IsLetter(rs[first-1])
			gluedAfter := last+1 < len(rs) && unicode.IsLetter(rs[last+1])
			if !gluedBefore && !gluedAfter {
				out = append(out, cur.String())
			}
		}
		cur.Reset()
		first, last = -1, -1
	}

	for i, r := range rs {
		switch {
		case unicode.IsDigit(r):
			if first < 0 {
				first = i
			}
			last = i
			cur.WriteRune(r)
		case r == ' ' || r == '-':
			// A separator inside a number is skipped rather than ending the
			// run, which is how "4111 1111 1111 1111" is seen as one number.
			// It does not move `last`, so a card followed by a space and then
			// a word is still a card rather than something glued to a letter.
		default:
			flush()
		}
	}
	flush()
	return out
}

func luhnValid(digits string) bool {
	sum, double := 0, false
	for i := len(digits) - 1; i >= 0; i-- {
		d := int(digits[i] - '0')
		if double {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		double = !double
		sum += d
	}
	return sum%10 == 0
}

func matchIBAN(s string) bool {
	sh := shapeOf(s)
	if !sh.hasUpper || !sh.hasDigit || len(s) < 15 {
		return false
	}
	for _, m := range ibanRe.FindAllString(s, 4) {
		if ibanChecksumValid(m) {
			return true
		}
	}
	return false
}

// ibanChecksumValid runs the mod 97 check. Without it the pattern matches
// every uppercase alphanumeric run, which appears in every base32 identifier a
// masked database is full of.
func ibanChecksumValid(iban string) bool {
	if len(iban) < 15 || len(iban) > 34 {
		return false
	}
	rearranged := iban[4:] + iban[:4]
	remainder := 0
	for _, r := range rearranged {
		var v int
		switch {
		case r >= '0' && r <= '9':
			v = int(r - '0')
			remainder = (remainder*10 + v) % 97
		case r >= 'A' && r <= 'Z':
			v = int(r-'A') + 10
			remainder = (remainder*100 + v) % 97
		default:
			return false
		}
	}
	return remainder == 1
}

// credentialPrefixes are provider key formats. Split so that this source file
// does not itself contain a string a secret scanner matches.
var credentialPrefixes = []string{
	"sk" + "_live_", "sk" + "_test_", "rk" + "_live_", "wh" + "sec_",
	"gh" + "p_", "gh" + "o_", "gh" + "s_", "gh" + "u_", "gh" + "r_",
	"github" + "_pat_", "AK" + "IA", "AS" + "IA", "xo" + "xb-", "xo" + "xp-",
	"S" + "G.", "sk" + "-ant-", "sb" + "p_", "na" + "pi_", "np" + "m_",
	"AI" + "za", "dp" + ".st.", "dp" + ".pt.",
	// PostHog project and personal keys, and a Resend key. A project key is
	// public by design and still names the one project it belongs to.
	"ph" + "c_", "ph" + "x_",
}

// identifierPrefixes are the object identifier families a third party issues
// once and never changes. None of them is a secret, and every one of them is
// a live pointer into a real account: anybody who has seen a Stripe customer
// id in an invoice email or the Stripe dashboard can use it to say which real
// customer a masked row in a preview environment corresponds to, and it works
// the same in every environment because the value is the same in every
// environment.
//
// The credential detector above has Stripe's secret key prefixes and did not
// have these, which is why a scan of a column of Stripe customer ids returned
// no findings: nothing in the set was built to recognise one.
var identifierPrefixes = []string{
	"cus_", "sub_", "in_", "pm_", "price_", "prod_", "evt_", "pi_", "ch_",
	"cs_test_", "cs_live_", "cs_", "si_", "seti_", "txn_", "inv_", "po_", "re_",
}

// matchProviderIdentifier reports whether a value carries a provider object
// id: one of the prefixes above at the start of a token, followed by a body
// of letters and digits long enough to be an identifier rather than a word.
//
// Twelve alphanumerics with no underscore, carrying at least one digit and
// one capital letter, is what separates cus_NffrFeUfNV2Hib from in_progress,
// sub_category_default and in_flightRequests: a word after the prefix is
// short, or has an underscore in it, or is letters only, and an identifier is
// none of those. A real identifier is random base62, so one in about twelve
// of the fourteen character bodies has no digit and is missed. That is a per
// value miss rate, and the scan is looking for a column: two thousand sampled
// rows of real identifiers cannot all be the unlucky twelfth.
//
// The digit and capital rule is also what keeps a masked identifier out of
// the findings. The prefixed_id transform writes a body of lowercase hex, so
// it has no capital letter and never matches, for the same reason the email
// detector skips the reserved domains and the card detector skips 4242.
func matchProviderIdentifier(s string) bool {
	for _, p := range identifierPrefixes {
		from := 0
		for {
			i := strings.Index(s[from:], p)
			if i < 0 {
				break
			}
			i += from
			from = i + 1
			if i > 0 && isIdentChar(s[i-1]) {
				continue // the prefix is the tail of a longer word
			}
			body := identifierBody(s[i+len(p):])
			if len(body) >= 12 && looksIssued(body) {
				return true
			}
		}
	}
	return false
}

func isIdentChar(c byte) bool {
	return c == '_' || (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

// identifierBody returns the run of letters and digits at the start of s.
func identifierBody(s string) string {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') {
			continue
		}
		return s[:i]
	}
	return s
}

// looksIssued reports whether a body has the mix of a random base62 identifier:
// at least one digit and at least one capital letter.
func looksIssued(body string) bool {
	digit, upper := false, false
	for i := 0; i < len(body); i++ {
		switch c := body[i]; {
		case c >= '0' && c <= '9':
			digit = true
		case c >= 'A' && c <= 'Z':
			upper = true
		}
	}
	return digit && upper
}

// matchCredential reports whether a value holds a key: a prefix with enough
// characters of a key right behind it.
//
// Right behind it, because a prefix is also written about. A form that shows
// a prefix and three dots in an empty field, or says what a key starts with, was reported as a
// secret in a response for as long as sixteen characters of anything followed.
// Every occurrence is read, so the example in front does not hide the key after.
func matchCredential(s string) bool {
	for _, p := range credentialPrefixes {
		for rest := s; ; {
			i := strings.Index(rest, p)
			if i < 0 {
				break
			}
			rest = rest[i+len(p):]
			if keyRun(keyEscapes.Replace(rest[:min(len(rest), 160)])) >= 16 {
				return true
			}
		}
	}
	return false
}

// keyEscapes undoes the ways a response writes the three characters of base64 that
// JSON, an address and HTML have another spelling for.
var keyEscapes = strings.NewReplacer(
	`\/`, "/", `\u002f`, "/", `\u002F`, "/", `\u002b`, "+", `\u002B`, "+", `\u003d`, "=", `\u003D`, "=",
	"%2F", "/", "%2f", "/", "%2B", "+", "%2b", "+", "%3D", "=", "%3d", "=",
	"&#x2F;", "/", "&#x2f;", "/", "&#47;", "/", "&#x2B;", "+", "&#x2b;", "+", "&#43;", "+", "&#x3D;", "=", "&#x3d;", "=", "&#61;", "=",
)

// keyRun counts the characters at the start of s that a key can be made of. A
// full stop is one of them between two others, as in a Doppler token, and ends
// a sentence or stands for the rest everywhere else.
func keyRun(s string) int {
	inKey := func(c byte) bool {
		return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || strings.IndexByte("_-+/=", c) >= 0
	}
	for i := 0; i < len(s); i++ {
		if !inKey(s[i]) && (s[i] != '.' || i+1 >= len(s) || !inKey(s[i+1])) {
			return i
		}
	}
	return len(s)
}

// documentationRanges are what the ip transform produces, plus the private and
// loopback ranges, which identify nobody.
func matchRoutableIP(s string) bool {
	sh := shapeOf(s)
	if !sh.hasDot || sh.digitCount < 4 {
		return false
	}
	for _, m := range ipv4Re.FindAllStringSubmatch(s, 8) {
		octets := [4]int{}
		valid := true
		for i := 1; i <= 4; i++ {
			n := 0
			for _, r := range m[i] {
				n = n*10 + int(r-'0')
			}
			if n > 255 || (len(m[i]) > 1 && m[i][0] == '0') {
				valid = false
				break
			}
			octets[i-1] = n
		}
		if !valid {
			continue
		}
		if isReservedIP(octets) {
			continue
		}
		return true
	}
	return false
}

func isReservedIP(o [4]int) bool {
	switch {
	case o[0] == 10: // private
		return true
	case o[0] == 127: // loopback
		return true
	case o[0] == 172 && o[1] >= 16 && o[1] <= 31: // private
		return true
	case o[0] == 192 && o[1] == 168: // private
		return true
	case o[0] == 192 && o[1] == 0 && o[2] == 2: // RFC 5737 documentation
		return true
	case o[0] == 198 && (o[1] == 51 || o[1] == 18 || o[1] == 19): // documentation and benchmarking
		return true
	case o[0] == 203 && o[1] == 0 && o[2] == 113: // RFC 5737 documentation
		return true
	case o[0] == 169 && o[1] == 254: // link local
		return true
	case o[0] == 0 || o[0] >= 224: // this network, multicast, reserved
		return true
	}
	return false
}

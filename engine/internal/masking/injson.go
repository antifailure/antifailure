package masking

import (
	"cmp"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/antifailure/antifailure/engine/internal/verify"
)

// phone, string_fpe and postcode change letters and digits where they stand. In a text
// column that holds JSON, {"home": "+14155550132", "fax": null}, that changed the names
// of the fields and the word null as well, and the application could not read the value.

// inJSON applies a rule to what a JSON object or array holds and leaves its structure,
// spaces, null, true and false alone. It returns false for any other value. A string
// inside gets the replacement it has in a column of its own, so joins on it still hold.
// Only a phone number does not with string_fpe and postcode: beside the key "phone" the
// scan takes random digits for a real one, so it gets the digits of the phone rule.
func inJSON(t Transform, k *Key, c Column, value string) (*string, bool, error) {
	inside := c
	inside.json = false // a string inside is an ordinary value
	rule := func(s string) (string, error) {
		// JSON inside a text of JSON is handled whole by the inner call.
		if out, ok, err := inJSON(t, k, inside, s); ok || err != nil {
			return *cmp.Or(out, &s), err
		}
		out, err := t.Apply(k, inside, &s)
		if err != nil {
			return "", err
		}
		if !looksLikePhone.MatchString(s) {
			return *out, nil
		}
		made, digits := []rune(*out), []rune(s)
		if len(made) != len(digits) {
			return *out, nil
		}
		makeUpNumbers(k.Sub(c), digits)
		for i, r := range digits {
			if unicode.IsDigit(r) {
				made[i] = r
			}
		}
		// Digits before a number can move its area code, which has to be 000.
		text := []byte(string(made))
		for _, group := range nationalNumber.FindAllIndex(text, -1) {
			copy(text[group[0]:], "000")
		}
		return string(text), nil
	}
	trimmed := strings.TrimLeft(value, " \t\r\n")
	if trimmed == "" || !c.json && trimmed[0] != '{' && trimmed[0] != '[' || !json.Valid([]byte(value)) {
		return nil, false, nil
	}
	var out strings.Builder
	for i := 0; i < len(value); {
		end := i + 1
		switch b := value[i]; {
		case b == '"':
			for value[end] != '"' {
				if value[end] == '\\' {
					end++
				}
				end++
			}
			end++
			var s string
			if err := json.Unmarshal([]byte(value[i:end]), &s); err != nil {
				return nil, false, err
			}
			isKey := strings.HasPrefix(strings.TrimLeft(value[end:], " \t\r\n"), ":")
			if s == "" || isKey && (c.keepKeys || isFieldName(s)) {
				out.WriteString(value[i:end])
				break
			}
			made, err := rule(s)
			if err != nil {
				return nil, false, err
			}
			if isKey && made != s {
				c.keys.add(s)
			}
			quoteJSON(&out, made, escaped(value[i:end]))
		case b == '-' || b >= '0' && b <= '9':
			for end < len(value) && strings.IndexByte("0123456789+-.eE", value[end]) >= 0 {
				end++
			}
			number, err := numberInJSON(value[i:end], rule)
			if err != nil {
				return nil, false, err
			}
			out.WriteString(number)
		default:
			out.WriteByte(b)
		}
		i = end
	}
	return str(out.String()), true, nil
}

// numberInJSON replaces the digits of a number and keeps its sign, point and exponent.
// A longer number may not begin with 0.
func numberInJSON(number string, rule func(string) (string, error)) (string, error) {
	mantissa, exponent := number, ""
	if i := strings.IndexAny(number, "eE"); i >= 0 {
		// Another exponent could be a number that nothing can hold.
		mantissa, exponent = number[:i], number[i:]
	}
	digits, err := rule(strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, mantissa))
	if err != nil {
		return "", err
	}
	out, next := []byte(mantissa), 0
	for i, c := range out {
		if c < '0' || c > '9' {
			continue
		}
		if next >= len(digits) || digits[next] < '0' || digits[next] > '9' {
			return "", fmt.Errorf("a number inside JSON has no replacement of the same length")
		}
		out[i] = digits[next]
		next++
	}
	whole := strings.TrimPrefix(string(out), "-")
	if len(whole) > 1 && whole[0] == '0' && whole[1] != '.' {
		out[len(out)-len(whole)] = '1'
	}
	return string(out) + exponent, nil
}

// looksLikePhone is every form in which the scan sees a phone number. In a national one an
// area code of 000 tells it that the number is made up.
var (
	looksLikePhone = regexp.MustCompile(`\+\d{8}|` + nationalNumber.String())
	nationalNumber = regexp.MustCompile(`\d{3}\)?[ .-]\d{3}[ .-]\d{4}`)
)

// escaped says for each character of a quoted string whether it is written as \u and
// is not a plain ASCII one.
func escaped(quoted string) []bool {
	var out []bool
	for i := 1; i < len(quoted)-1; {
		size := 2
		if quoted[i] != '\\' {
			_, size = utf8.DecodeRuneInString(quoted[i:])
		}
		u := size == 2 && quoted[i:i+2] == `\u`
		if u {
			size = 6
			if rest := quoted[i+6:]; strings.HasPrefix(rest, `\u`) && utf16.DecodeRune(hexRune(quoted[i+2:]), hexRune(rest[2:])) != utf8.RuneError {
				size = 12 // one character in two halves
			}
		}
		out = append(out, u && hexRune(quoted[i+2:]) > unicode.MaxASCII)
		i += size
	}
	return out
}

func hexRune(s string) rune {
	n, _ := strconv.ParseUint(s[:4], 16, 16)
	return rune(n)
}

// quoteJSON writes a string without the escapes that JSON does not ask for, which
// could make it longer than the column. A character stays escaped where the value had
// one, because the encoding of the column may have no other way to hold it.
func quoteJSON(out *strings.Builder, s string, escaped []bool) {
	out.WriteByte('"')
	runes := []rune(s)
	if len(runes) != len(escaped) { // the inner text was JSON and was written again
		escaped = slices.Repeat([]bool{slices.Contains(escaped, true)}, len(runes))
	}
	for i, r := range runes {
		switch {
		case r > unicode.MaxASCII && escaped[i]:
			for _, half := range utf16.Encode([]rune{r}) {
				fmt.Fprintf(out, `\u%04x`, half)
			}
		case r == '"' || r == '\\':
			out.WriteByte('\\')
			out.WriteRune(r)
		case r == '\n':
			out.WriteString(`\n`)
		case r == '\r':
			out.WriteString(`\r`)
		case r == '\t':
			out.WriteString(`\t`)
		case r == '\b':
			out.WriteString(`\b`)
		case r == '\f':
			out.WriteString(`\f`)
		case r < ' ':
			fmt.Fprintf(out, `\u%04x`, r)
		default:
			out.WriteRune(r)
		}
	}
	out.WriteByte('"')
}

// isFieldName tells the name of a field, which the application reads, from a key that is
// data. It is one only when every part of it is a general word that fields are named
// with. Any other key can be the name of a person, however it is written: {"tilda": 1}.
func isFieldName(key string) bool {
	parts := keyParts.FindAllString(key, -1)
	if strings.Join(parts, "") != strings.Map(func(r rune) rune {
		if r == '_' || r == '-' || r == '$' {
			return -1
		}
		return r
	}, key) {
		return false
	}
	words, digits := 0, 0
	for _, p := range parts {
		switch {
		case p[0] >= '0' && p[0] <= '9':
			digits += len(p)
		case p == "max" || nameToo[strings.ToLower(p)]:
			// Not enough alone.
		case fieldWords[strings.ToLower(p)]:
			words++
		default:
			return false
		}
	}
	// line2 is a field. More digits are a house, an account or a number.
	return words > 0 && digits <= 1
}

// Keys counts the keys that one run replaced inside JSON, for each column.
type Keys struct {
	mu   sync.Mutex
	seen map[string]*replacedKeys
}

// replacedKeys holds the keys themselves only to count each once. They can be names, so
// nothing prints them.
type replacedKeys struct {
	mu   sync.Mutex
	keys map[string]bool
	keep string
}

// maxKeys is where counting ends. So many are not the names of fields.
const maxKeys = 1000

// Column is what a transform is told about a column of a plan.
func (k *Keys) Column(t Table, a Assignment) Column {
	c := Column{Schema: t.Schema, Table: t.Name, Name: a.Column.Name, Link: a.Link,
		codePrefix: a.codePrefix, shortForm: a.checkWidth, keepKeys: a.KeepKeys, json: holdsJSON(a.Column)}
	if k == nil || a.KeepKeys || !inPlace(a.Transform) {
		return c
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	name := t.String() + "." + a.Column.Name
	if k.seen == nil {
		k.seen = map[string]*replacedKeys{}
	}
	if k.seen[name] == nil {
		k.seen[name] = &replacedKeys{keys: map[string]bool{}, keep: a.keepLine()}
	}
	c.keys = k.seen[name]
	return c
}

func (r *replacedKeys) add(key string) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.keys) < maxKeys {
		r.keys[key] = true
	}
}

// Replaced says for each column how many different keys were replaced, and what keeps them.
func (k *Keys) Replaced() []verify.ReplacedKeys {
	k.mu.Lock()
	defer k.mu.Unlock()
	var out []verify.ReplacedKeys
	for name, r := range k.seen {
		if len(r.keys) > 0 {
			out = append(out, verify.ReplacedKeys{Column: name, Keys: len(r.keys), More: len(r.keys) == maxKeys, Keep: r.keep})
		}
	}
	slices.SortFunc(out, func(a, b verify.ReplacedKeys) int { return strings.Compare(a.Column, b.Column) })
	return out
}

// holdsJSON tells a column of the type json or jsonb, or of a domain of one.
func holdsJSON(c ColumnInfo) bool {
	return strings.EqualFold(c.Type, "json") || strings.EqualFold(c.Type, "jsonb")
}

// inPlace names the rules that change a value where it stands, and so look into JSON.
func inPlace(transform string) bool {
	switch strings.TrimPrefix(transform, "each:") {
	case "phone", "string_fpe", "postcode":
		return true
	}
	return false
}

// keepLine is what a person adds to the rules file. A column that a built in rule decides
// has no rule there yet.
func (a Assignment) keepLine() string {
	if !a.FromDefault {
		return "keep_keys: true"
	}
	link := ""
	if a.Link != "" {
		link = ", link: " + yamlString(a.Link)
	}
	return fmt.Sprintf("- {%s, transform: %q%s, keep_keys: true}", a.ruleHead(), a.Transform, link)
}

// ruleHead is how a rule for exactly this column begins. As the first rule it wins against
// the one that decides now.
func (a Assignment) ruleHead() string {
	head := "table: " + yamlString(a.ruleTable()) + ", column: " + yamlString(a.Column.Name)
	if a.ruleType != "" {
		head += ", type: " + yamlString(a.ruleType)
	}
	return head
}

// ruleTable is the name a rule finds this table by at the next refresh too. A ClickHouse
// copy is a database with a new name each time.
func (a Assignment) ruleTable() string {
	if a.Table.Engine == "clickhouse" {
		return a.Table.Name
	}
	return a.Table.String()
}

var keyParts = regexp.MustCompile(`[A-Z]+[a-z]*|[a-z]+|[0-9]+`)

// nameToo are the field words that many people are called, as a surname or a first name.
var nameToo = func() map[string]bool {
	words := map[string]bool{}
	for _, w := range strings.Fields(`button can card counts day edge field fields hash in ip job jobs key keys kind lang link list main
	min new no on or page parent per person price root rule salt sessions stock street to true`) {
		words[w] = true
	}
	return words
}()

// fieldWords holds no first name. max is one, and like the words of nameToo it is a
// part of a field only beside another word. What is missing here costs a line in the rules
// file, and what is wrong here leaves a name in the copy.
var fieldWords = func() map[string]bool {
	words := map[string]bool{}
	for _, w := range strings.Fields(`
	access account accounts action actions active address addresses admin age agent all allow
	allowed alternate amount and answer answers any api app application area array at attempt
	attempts attribute attributes auth author avatar average avg background balance begin billing
	bio birth birthday blocked board body bottom browser button by callback can card categories
	category cell channel channels child children city class client code codes color colour column
	columns comment comments company component components condition conditions config configuration
	contact contacts content contents cost count country counts county coupon created credential
	credentials csrf css csv currency current customer dashboard data date dates day days default
	delay deleted deny depth desc description detail details device directory disabled discount
	display district domain down duration edge edges email emails emergency enabled encoding end
	entries entry error errors event events expired expires expiry ext extension external extra
	false family fax field fields file filename files filter filters finish first folder font for
	form format forms from full gender given group groups guid has hash header headers height
	hidden home host hostname hour hours href html icon id ids image images in inactive index info
	input integration integrations internal interval invoice ip is item items job jobs json key
	keys kind label labels landline lang language last lat latitude layout left length level levels
	limit line link links list lists lng local locale location log login logo logs lon longitude
	mail main match member members menu message messages meta metadata method mfa middle min minute
	minutes mobile mode model modified month name names new next nickname no node nodes none not
	note notes notification notifications notify num number numbers oauth object objects of office
	offset old on only operator option optional options or order org organisation organization
	original os other output owner page pages panel param parameter parameters params parent
	password path paths payload payment payments pdf people per percent period permission
	permissions person phone phones photo picture plan plans platform port position postal
	postalcode postcode preferences prefs prev previous price primary priority private product
	products profile project projects properties property props provider providers province public
	push quantity query question questions queue rank rate ratio reason record records redirect ref
	reference references referrer refresh refs region relation relations remote request required
	response result results retries retry right role roles root row rows rule rules run runs salt
	saml schedule scope scopes score search second secondary seconds secret section sections server
	service session sessions setting settings shipping shortcut sidebar signature since size sizes
	sku sms social sort source src sso start state states status step steps stock street style
	subject subscription success sum summary tab table tables tabs tag tags target task tasks tax
	team teams tel telephone tenant term text theme time timeout times timestamp timezone title to
	token tokens top topic total totals totp true type types unit units until up updated uri url
	urls user users uuid valid value values variant verified version versions view views visible
	warning warnings webhook webhooks website week weight widget widgets width with work workspace
	xml year yes zip`) {
		words[w] = true
	}
	return words
}()

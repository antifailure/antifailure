package review

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

// The forms below are ways to give a secret to its name that need more than a sign between
// the two, and ways to look one up, which give nothing away.

// typed is what stands between a name and its value where a type stands behind the name
// without a colon, a place in a list or a field in brackets, and the signs that give a value
// only when there is none.
const typed = "[ \\t]+[*&]?(?:\\[\\w*\\])?[*&]?[a-z][\\w.<>\\[\\]]{0,40}[ \\t]*=|" +
	"[\"'`\\])]*(?:\\[[^\\]\\n]{0,60}\\]{1,2}){1,3}[ \\t]*(?:\\|\\||\\?\\?|&&|[+?:])?=|[ \\t]*(?:\\|\\|=|\\?\\?=|&&=|\\?=|::=|\\+=)"

// numberBehind is a number that counts when a lookup finds nothing, up to its end.
const numberBehind = "[^\\n;]{0,200}?(?:env|config|header|get|fetch)[^\\n;]{0,200}?(?:\\|\\||\\?\\?|\\bor\\b)[ \\t]*(\\d{4,})\\b"

// index and ofType are what can stand between a name and the = or the : that gives it
// something: [0] and quotes, and a type. A type ends at a semicolon, because the statement
// does. ofSign has what else can stand there, the rest of a sign such as ||= and +=.
const (
	index  = "(?:[\"'`\\])?!]|\\[[^\\]\\n]{0,40}\\])*"
	ofType = "(?:[ \\t]*:[^=,;(){}\\n]{1,40}(?:,[^=;(){}\\n>]{1,60}>)?|[ \\t]+[\\w.*\\[\\]]+)?"
	ofSign = " \t:+|?&!"
)

// aPath is a place that a command reads: words of letters with a / between them.
const aPath = `(?:[A-Za-z._-]{0,20}/)+[A-Za-z._-]{1,20}`

// plainWord is a quoted text of letters only.
const plainWord = "(?:\"[A-Za-z]+\"|'[A-Za-z]+'|`[A-Za-z]+`)"

// nothingElse is the end of a call that is given a name and at most an empty default.
const nothingElse = "\\s*(?:,\\s*(?:\"\"|''|None|nil|null|undefined)\\s*)?\\)"

var (
	// defined is a name that a C compiler puts a text in the place of.
	defined = regexp.MustCompile("(?i)#[ \\t]*define[ \\t]+\\w*?" + secretWords + "([\\w.-]*)[ \\t]+\\(?" + text)
	// orElse is the text that counts when what stands before it is missing.
	orElse = regexp.MustCompile("(?i)" + secretWords + "([\\w.-]*)[\"'`\\])]*(?:\\s*(?::[ \\t]*[\\w.<>|&\\[\\]? ]{1,40}=|:=|=|:)|" + typed + ")\\s*" +
		"(?:[^=\\s\"'`;,{}]|'[^'\\n]*'|\"[^\"\\n]*\")(?:[^\\n\"'`;,{}]|'[^'\\n]*'|\"[^\"\\n]*\"){0,200}?\\s*(?:\\|\\||\\?\\?|\\bor\\b)\\s*" + text)
	// orNumber is the same with a number that counts when a lookup finds nothing, and
	// lasting is a name of a time or an amount, which has such a number too. isMeant is the
	// name of a secret, or one that says that a value is meant for what stands around it.
	orNumber = regexp.MustCompile("(?i)" + secretWords + "([\\w.-]*)[\"'`\\])]*(?:\\s*(?::[ \\t]*[\\w.<>|&\\[\\]? ]{1,40}=|:=|=|:)|" + typed + ")" + numberBehind)
	lasting  = regexp.MustCompile("(?i)(?:ttl|timeout|lifetime|expiry|expiration|seconds|interval|limit|size|rounds|max_?tokens|(?-i:Age|_age|_AGE))" + index + "[ \\t]*(?::[ \\t]*(?:number|int|integer|long|float)[ \\t]*)?$")
	isMeant  = regexp.MustCompile("(?i)(?:" + secretWords + "[\\w.-]*|\\b(?:default|fallback|value))" + index + ofType + "$")
	// nextNumber is one more such number on the line. secretName is the name of a secret in
	// front of the sign that gives it something, and amount is a word of a name that has an
	// ordinary number. ofCode is what a block of code has in front of its bracket.
	nextNumber = regexp.MustCompile("(?i)^" + numberBehind)
	secretName = regexp.MustCompile("(?i)" + secretWords + "([\\w.-]*)" + index + ofType + "$")
	amount     = regexp.MustCompile(`(?i)^(?:port|ttl|timeout|limit|size|interval|second|minute|hour|day|ms|millis|millisecond|round|age|expiry|retry|retrie|attempt|delay|duration|capacity|rate|refill|window|burst|iteration|cost|memory|parallelism|byte|bit|width|height|depth|version|offset|page|pool|concurrency|worker|thread|status|level|keylen)s?$`)
	ofCode     = regexp.MustCompile(`[)>\w][ \t]*$`)
	// setter is a function that has the name of a secret, and setNamed one that is given it
	// in front of the value. namedField is the same in two fields: name: "x", value: "y".
	setter     = regexp.MustCompile("(?i)\\bset_?\\w*?" + secretWords + "([\\w-]*)\\(\\s*" + text)
	setNamed   = regexp.MustCompile("(?i)\\w\\(\\s*[\"'`][\\w.-]*?" + secretWords + "([\\w.-]*)[\"'`]\\s*,\\s*" + text)
	namedField = regexp.MustCompile("(?i)\\b(?:name|key)[\"'`]?\\s*[:=]\\s*[\"'`][\\w.-]*?" + secretWords + "([\\w.-]*)[\"'`]\\s*,\\s*[\"'`]?value[\"'`]?\\s*[:=]\\s*" + text)
	// compared and comparedBy are such a header in a comparison, on either side of the sign.
	compared   = regexp.MustCompile("(?i)[!=]==?\\s*[\"'`]bearer\\s+((?:\\$\\{[^}\\n]*\\}|[^\\s\"'`,;])+)")
	comparedBy = regexp.MustCompile("(?i)[\"'`]bearer\\s+((?:\\$\\{[^}\\n]*\\}|[^\\s\"'`,;])+)[\"'`]\\s*[!=]==?")
	// bearers, noUser and ofMySQL are a header that carries a secret, a password in an
	// address without a user, and one in an address of MySQL in Go. filledIn is what a
	// program puts a value in the place of.
	bearers  = regexp.MustCompile("(?i)\\bauthorization[\"'`\\])]*\\s*[:=,]\\s*[\"'`](?:bearer|basic|token|digest)\\s+((?:\\$\\{[^}\\n]*\\}|[^\\s\"'`,;])+)")
	noUser   = regexp.MustCompile("\\b[a-zA-Z][a-zA-Z0-9+.-]*://:((?:\\$\\{[^}\\n]*\\}|[^\\s\"'`/@])+)@")
	ofMySQL  = regexp.MustCompile("[\\w.-]+:((?:\\$\\{[^}\\n]*\\}|[^\\s\"'`])+)@(?:tcp|unix)\\(")
	filledIn = regexp.MustCompile(`\$\{[^}]*\}|\{\{[^}]*\}\}|#?\{\$?[\w.>-]*\}|\$[A-Z_][A-Z0-9_]*|%[a-z]`)
	// inText is a name with its value in a text in a text: "{\"password\": \"x\"}".
	inText = regexp.MustCompile("(?i)" + secretWords + "([\\w.-]*)\\\\+[\"']\\s*:\\s*\\\\+[\"']((?:[^\"'\\\\\\n]|\\\\+[^\"'\\\\\\n])+)")

	// pairBelow is one whose value stands on the lines below that.
	pairBelow = regexp.MustCompile("(?im)^[ \\t]*(?:-[ \\t]+)?name[ \\t]*:[ \\t]*[\"']?[\\w.-]*?" + secretWords + "([\\w.-]*)[\"']?[ \\t]*(?:#.*)?\\r?\\n[ \\t]*value[ \\t]*:[ \\t]*[|>][-+0-9]*[ \\t]*(?:#.*)?\\r?$")
	yaml      = regexp.MustCompile(`(?i)\.ya?ml$`)
	makefile  = regexp.MustCompile(`(?i)(?:(?:^|/)(?:gnu)?makefile[^/]*|\.mk)$`)
	// yamlBlock is a name in YAML whose value stands on the lines below it.
	yamlBlock = regexp.MustCompile("(?im)^[ \\t]*(?:-[ \\t]+)?[\"']?[\\w.-]*?" + secretWords + "([\\w.-]*)[\"']?[ \\t]*:[ \\t]*(?:[!&]\\S*[ \\t]+)*[|>][-+0-9]*[ \\t]*(?:#.*)?\\r?$")
	// pair is a name in YAML that has its value in a field of its own.
	pair = regexp.MustCompile("(?im)^[ \\t]*(?:-[ \\t]+)?name[ \\t]*:[ \\t]*[\"']?[\\w.-]*?" + secretWords + "([\\w.-]*)[\"']?[ \\t]*(?:#.*)?\\r?\\n[ \\t]*value[ \\t]*:[ \\t]*(\\S[^\\r\\n]*)")
	// made is a value without quotes in a file of make.
	made = regexp.MustCompile("(?im)^[ \\t]*(?:(?:export|override)[ \\t]+)*([\\w.-]*?" + secretWords + "([\\w.-]*))[ \\t]*(?:\\?|::?|\\+|!)?=[ \\t]*([^\\s=:>~\"'`]\\S*)")
	// list is a line that gives several names a value each.
	list = regexp.MustCompile(`(?m)^[ \t]*(?:(?:var|let|const|local|my)[ \t]+)?\(?([\w.$]+(?:[ \t]*,[ \t]*[\w.$]+)+)\)?(?:[ \t]+\*?[\w.]+)?[ \t]*:?=[ \t]*([^=\s].*)$`)
	// nameOf is a name with a word of a secret in it.
	nameOf = regexp.MustCompile("(?i)" + secretWords + "([\\w.-]*)$")

	// reference is a value in Terraform that stands somewhere else.
	reference = regexp.MustCompile(`^(?:(?:var|local|module|data|each|self)(?:\.[\w-]+|\[[\w."*]+\])+|[a-z]+_[a-z0-9_]+(?:\[[\w."*]+\])?(?:\.[\w-]+(?:\[[\w."*]+\])?){2,})$`)
	// printed is a command that prints a secret and is given only the place where it
	// stands. The list is closed: whatever else a command is given can be the secret.
	printed = regexp.MustCompile("^[ \\t]*(?:gh auth token|openssl rand -(?:hex|base64) \\d{1,3}|" +
		"cat " + aPath + "|op read [\"']?op:/" + aPath + "[\"']?|vault (?:kv get|read) -field=[a-z_]+ " + aPath + "|" +
		"aws secretsmanager get-secret-value --secret-id " + aPath + "(?: --(?:query SecretString|output text))*)[ \\t]*$")

	// lookup is a call or a list that gets a value by its name and is given nothing else.
	// The list is closed and has whole names: whatever is not on it can be given the secret
	// itself. The first name is one of the environment, the second one of a header.
	lookup = regexp.MustCompile("(^|[^\\w.$])(?:" +
		"(?:(?:os\\.(?:Getenv|LookupEnv|getenv|environ\\.get)|ENV\\.fetch|Deno\\.env\\.get|System\\.getenv|env|config)\\(\\s*[\"']([^\"'\\n]*)[\"']" + nothingElse +
		"|(?:os\\.environ|process\\.env|ENV)\\[\\s*[\"']([^\"'\\n]*)[\"']\\s*\\])" +
		"|(?:r\\.Header\\.Get|req\\.get|(?:\\w+\\.){1,3}header|(?:\\w+\\.){0,3}(?:headers\\.get|getHeader))\\(\\s*[\"']([^\"'\\n]*)[\"']" + nothingElse + ")")
	// ofEnvironment and ofHeader are what such a name looks like: words of capitals with an
	// underscore between them, and a header that programs know.
	ofEnvironment = regexp.MustCompile(`^[A-Z]{1,20}(?:_(?:[A-Z]{1,20}|\d{1,4}))+$`)
	ofHeader      = regexp.MustCompile(`(?i)^(?:(?:Proxy-)?Authorization|Cookie|X-(?:Auth|Access|Session|Refresh|CSRF|XSRF|Gitlab)-Token|X-Token|CSRF-Token|(?:X-)?Api-Key)$`)
	// isGiven is a sign that gives something to what stands before it.
	isGiven = regexp.MustCompile(`\x00\s*(?:\|\||\?\?|&&|[-+])?=(?:[^=>]|$)`)
	// ofList is a place in a list of secrets that goes by the secrets themselves.
	ofList = regexp.MustCompile("(?i)" + secretWords + "[\\w-]*\\[\\s*[\"'`]([^\"'`\\n]*\\d[^\"'`\\n]*)[\"'`]\\s*\\]")
	// quotedKey is the name of a field in quotes.
	quotedKey = regexp.MustCompile("^\\s*[\"'][\\w.-]+[\"']\\s*(?::|=>)")
	// goesOn is what stands behind a lookup when something else can give the value.
	goesOn = regexp.MustCompile("[\"'`]|\\x00\\s*(?:\\{|do\\b)|(?:\\|\\||\\?\\?|\\bor|[+\\\\?:(])\\s*$")
	// isValue is a value without quotes, up to the end of it.
	isValue = regexp.MustCompile(`^[^\s,;]*`)
	// inQuotes is a value in quotes, with nothing or a comment behind it, and behindValue
	// starts a comment behind one without quotes.
	inQuotes    = regexp.MustCompile("^(?:\"([^\"]*)\"|'([^']*)'|`([^`]*)`)[ \\t]*[;,]?[ \\t]*(?:(?:#|//).*)?$")
	behindValue = regexp.MustCompile(`[ \t]+(?:#|//)`)
	// message is a text of nothing but words. What tells one that people read from words
	// that somebody chose for a password is a word for what is wrong or needed, tells,
	// together with one for what it is about, saysAbout, or a number of characters, counts.
	// A small word such as "is" can stand in both. A statement in SQL is no message.
	message   = regexp.MustCompile(`^(?:\pL+(?:['’-]\pL+)*|\d{1,3})[.,:;!?]*(?: +(?:\pL+(?:['’-]\pL+)*|\d{1,3})[.,:;!?]*)+ ?$`)
	tells     = regexp.MustCompile(`(?i)\b(?:must|required|invalid|incorrect|wrong|missing|expired|failed|do(?:es)?(?:n['’]t| not) match)\b`)
	saysAbout = regexp.MustCompile(`(?i)\b(?:password|passwd|passphrase|token|key|secret|credential)s?\b`)
	counts    = regexp.MustCompile(`(?i)\b\d{1,3} (?:or more )?characters\b`)
	// oneWord is a message of one word.
	oneWord = regexp.MustCompile(`^(?:Required|Invalid|Missing|Incorrect|Wrong)[.!]?$`)
	// sends is what a browser takes for the word credentials, and nothing else.
	sends  = regexp.MustCompile("(?i)\\bcredentials[\"']?\\s*(?::|=)\\s*[\"'`](include|omit|same-origin)[\"'`]|(?i)[\"'`](include|omit|same-origin)[\"'`]\\s*===?\\s*[\\w.]*credentials\\b|(?i)credentials\\s*===?\\s*[\"'`](include|omit|same-origin)[\"'`]")
	isName = regexp.MustCompile(`^[\w./:-]*$`)
	// wordList is a list of three texts or more on one line, each of letters only.
	wordList = regexp.MustCompile("[\\[{]\\s*" + plainWord + "(?:\\s*,\\s*" + plainWord + "){2,}\\s*,?\\s*[\\]}]")
	// camelWord is one word of a name such as accessToken.
	camelWord = regexp.MustCompile(`[A-Z]?[a-z]+`)
	// ofThisMachine is the address of a database on the machine that asks for it, with a
	// password of letters only and at the end of its line. No other host can be in it: none
	// behind a comma, in a setting, or from a variable or a text that is put behind it.
	ofThisMachine = regexp.MustCompile(`\b(?:(?:postgres(?:ql)?|mysql|mariadb)(?:\+\w+)?|mongodb|rediss?|sqlserver)://[\w.-]*:([A-Za-z]+)@` +
		`(?:localhost|127\.0\.0\.1|\[::1\])(?::\d{1,5})?(?:/[\w./-]*)?(?:\?sslmode=[\w-]+)?["'\x60]?[\s,;)\]}]*$`)
	// onlyCloses, nextKey and nextStatement are what may stand behind such an address, and
	// givesKey is a line that gives a key its value.
	onlyCloses    = regexp.MustCompile(`^[)\]}]+[,;]?$`)
	givesKey      = regexp.MustCompile(`^\s*["']?[\w.-]+["']?\s*:\s*["'\x60]?\w+(?:\+\w+)?://`)
	nextKey       = regexp.MustCompile(`^(?:[A-Za-z_][\w.-]*|"[\w./-]+"|'[\w./-]+')\s*:(?:\s|$)`)
	nextStatement = regexp.MustCompile(`^(?:(?:export|const|let|var|func|function|def|class|import|return)\s+[\w({*]|` +
		`[A-Za-z_][\w.]*\s*:?=(?:[^=~>]|$)|[A-Za-z_][\w.-]*\s*:(?:\s|$))`)
	notOfWord   = regexp.MustCompile(`\W+`)
	ofSubmodule = regexp.MustCompile(`^Subproject commit [0-9a-f]{40,64}$`)
	statement   = regexp.MustCompile(`(?i)\b(?:delete +from|insert +into|truncate|drop +(?:table|database|schema|role|user|index|view|owned)|` +
		`alter +(?:table|role|user|system|database|default)|update +\w+ +set|(?:grant|revoke) +\w+(?:,? +\w+)* +(?:to|from) +\w+;?$)(?:\W|$)`)
)

// signs are texts that a form cannot be without: one from each of its lists. Where one is
// missing the form is not looked for, because a line can be very long.
var signs = map[*regexp.Regexp][][]string{
	assigned:   {quotes},
	granted:    {{`"`, "'"}, {"word ", "word\t", "word\n", "word\r", "word\f", "by ", "by\t", "by\n", "by\r", "by\f"}},
	passed:     {quotes, {"word(", "wd(", "phrase(", "pass(", "secret(", quoteComma}},
	defined:    {quotes, {"define"}},
	orElse:     {quotes, otherwise},
	setter:     {quotes, {"("}, {"set"}},
	setNamed:   {quotes, {"("}, {","}},
	namedField: {quotes, {","}, {"value"}},
	orNumber:   {otherwise, {"env", "config", "header", "get", "fetch"}},
	inText:     {{`\`}},
	bearers:    {{"authorization"}}, compared: {{"bearer"}}, comparedBy: {{"bearer"}},
	noUser: {{"://:"}}, ofMySQL: {{"@tcp(", "@unix("}}, ofList: {{"["}, quotes},
	right: {{"(", "`"}}, object: {{"{", "["}, quotes}, list: {{"="}, {","}}, connection: {{"="}},
	pair: {{"value"}}, pairBelow: {{"value"}}, yamlBlock: {{"|", ">"}},
}

var (
	quotes    = []string{`"`, "'", "`"}
	otherwise = []string{"||", "??", orWord}
)

// orWord is the word or, and quoteComma is a quote with a comma behind it. Between the two
// there can be space.
const orWord, quoteComma = "or", `",`

// canStand says that a text has all the signs of a form.
func canStand(re *regexp.Regexp, s string) bool {
	has := signsIn(s)
	return !slices.ContainsFunc(signs[re], func(oneOf []string) bool { return !slices.ContainsFunc(oneOf, has) })
}

// signsIn returns a function that says whether a sign stands in a text.
func signsIn(s string) func(sign string) bool {
	// A form takes this letter for an s, and ToLower leaves it.
	low := strings.ReplaceAll(strings.ToLower(s), "\u017f", "s")
	return func(sign string) bool {
		switch sign {
		case orWord:
			return hasOr(s)
		case quoteComma:
			return hasQuoteComma(s)
		}
		return strings.Contains(low, sign)
	}
}

// hasOr says that the word or stands in a text.
func hasOr(s string) bool {
	letter := func(i int) bool { return i >= 0 && i < len(s) && (s[i] == '_' || isLetter(s[i])) }
	for i := range len(s) - 1 {
		if s[i]|0x20 == 'o' && s[i+1]|0x20 == 'r' && !letter(i-1) && !letter(i+2) {
			return true
		}
	}
	return false
}

// hasQuoteComma says that a comma stands behind a quote in a text.
func hasQuoteComma(s string) bool {
	for i := range len(s) {
		if s[i] == ',' {
			if before := strings.TrimRight(s[:i], " \t\n\r\f"); before != "" && strings.IndexByte("\"'`", before[len(before)-1]) >= 0 {
				return true
			}
		}
	}
	return false
}

func isLetter(c byte) bool {
	return c >= '0' && c <= '9' || c|0x20 >= 'a' && c|0x20 <= 'z'
}

// isSending says that a value on a line tells a browser when to send its credentials.
func isSending(line, value string) bool {
	return (value == "include" || value == "omit" || value == "same-origin") && slices.ContainsFunc(sends.FindAllStringSubmatch(line, -1), func(m []string) bool { return slices.Contains(m[1:], value) })
}

// isListed says that a value names a kind of value in a list of words, and is nothing else on
// its line. Any other word can be a password: one line does not say what its list is for.
func isListed(line, value string) bool {
	rest := wordList.ReplaceAllString(line, " ")
	return isKind(value) && isWordIn(strings.Join(wordList.FindAllString(line, -1), " "), value) && !isWordIn(rest, value) && !secretWord.MatchString(ofPass(rest))
}

// kinds are the words that name a kind of value, and whose are the ones that only say which
// one it is. Those can be a password by themselves, as "public" is one of many a device.
var (
	kinds = strings.Fields("token secret password passwd key number code hash digest salt pin id name email phone session cookie card address")
	whose = strings.Fields("api access refresh private public client user")
)

// isKind says that a value is such a name, alone or of several words as in accessToken.
func isKind(value string) bool {
	words := camelWord.FindAllString(value, -1)
	for i, w := range words {
		w = strings.ToLower(w)
		if !slices.Contains(kinds, w) && (i == len(words)-1 || !slices.Contains(whose, w)) {
			return false
		}
	}
	return len(words) > 0 && strings.Join(words, "") == value
}

// isOfThisMachine says that a value is the password in the address of a database on this
// machine, and stands nowhere else on the line.
func isOfThisMachine(line, value string) bool {
	m := ofThisMachine.FindStringSubmatchIndex(line)
	return m != nil && line[m[2]:m[3]] == value && !isWordIn(line[:m[0]], value)
}

// mayFollow is how many lines behind an address are read to see that it ends.
const mayFollow = 20

// endsThere says that a text at the end of a line does not go on in the next ones: ".prod.test"
// can be put behind localhost there. It goes by what may follow, which is brackets that only
// close, a new key and a new statement. Whatever else follows, or nothing that is known, can
// go on with it.
func endsThere(line string, behind []string) bool {
	listed := strings.HasSuffix(strings.TrimSpace(line), ",")
	for _, l := range behind {
		l = strings.TrimSpace(l)
		switch {
		case l == "":
		case onlyCloses.MatchString(l):
			listed = strings.HasSuffix(l, ",")
		case listed:
			// Behind a comma "b" can be joined to it, and host="b" can be asked instead of it.
			return givesKey.MatchString(line) && nextKey.MatchString(l)
		default:
			return nextStatement.MatchString(l)
		}
	}
	return false
}

// isWordIn says that a word stands in a text, and not only as a part of another one.
func isWordIn(text, word string) bool {
	return slices.Contains(notOfWord.Split(text, -1), word)
}

// isLookup says that a value on a line is only the name under which the code looks for the
// secret. Three things have to hold: what it is given to is on the list, it looks like such
// a name, and it has not the shape of a key nor is it a secret that the run knows. The line
// must have no other text on it, and not go on: that can be the secret for when the lookup
// finds nothing. In doubt it is none.
func (h *hider) isLookup(line, value string) bool {
	if h.seen.line != line {
		h.seen = lookupsOn(line)
	}
	return h.seen.names[value] && h.seen.alone && !h.isShaped(value)
}

// lookups are the names that are looked up on a line, and alone says that the line has no
// other text and does not go on.
type lookups struct {
	line  string
	names map[string]bool
	alone bool
}

// lookupsOn reads them from a line.
func lookupsOn(line string) lookups {
	names := map[string]bool{}
	rest := lookup.ReplaceAllStringFunc(line, func(call string) string {
		m := lookup.FindStringSubmatch(call)
		for _, name := range m[2:4] {
			names[name] = names[name] || ofEnvironment.MatchString(name)
		}
		names[m[4]] = names[m[4]] || ofHeader.MatchString(m[4])
		return m[1] + "\x00"
	})
	rest = strings.NewReplacer(`""`, "", `''`, "").Replace(quotedKey.ReplaceAllString(rest, ""))
	return lookups{line, names, !goesOn.MatchString(rest) && !isGiven.MatchString(rest)}
}

// isShaped says that a text is a key by its shape, or a secret that the run knows.
func (h *hider) isShaped(value string) bool {
	return h.known.Mark(value, func(_, whole string, from, to int) string { return "\x00" + whole[from:to] }) != value
}

// carried hides a secret that has no name but stands where only a secret stands.
func carried(s string, hide hiding) string {
	for _, re := range []*regexp.Regexp{bearers, compared, comparedBy, noUser, ofMySQL, ofList} {
		if !canStand(re, s) {
			continue
		}
		var b strings.Builder
		last := 0
		for _, m := range re.FindAllStringSubmatchIndex(s, -1) {
			from, to := m[len(m)-2], m[len(m)-1]
			value := s[from:to]
			if re == ofList && len(value) < 8 {
				continue
			}
			if left := filledIn.ReplaceAllString(value, ""); ordinary.MatchString(left) || !hasText(left) || marks.MatchString(value) {
				continue
			}
			b.WriteString(s[last:from] + hide(s, from, to))
			last = to
		}
		s = b.String() + s[last:]
	}
	return s
}

// escaped hides a value in a text in a text.
func escaped(s string, hide hiding) string {
	return replace(s, inText, 6, func(from, to int) string {
		if ordinary.MatchString(s[from:to]) || insertion.MatchString(s[from:to]) || !hasText(s[from:to]) {
			return s[from:to]
		}
		return hide(s, from, to)
	})
}

// instead hides a number that is the secret when a lookup finds nothing. Of the numbers that
// follow on the line it hides those that are given to a secret, as in an object with several.
func instead(s string, hide hiding) string {
	if !canStand(orNumber, s) {
		return s
	}
	var b strings.Builder
	last := 0
	owns := func(from int) owner { return ownerOf(s[max(0, from-600):from]) }
	write := func(from, to int) {
		b.WriteString(s[last:from] + hide(s, from, to))
		last = to
	}
	names := ofPass(s)
	all := orNumber.FindAllStringSubmatchIndex(names, -1)
	for i, m := range all {
		_, is := holds(names[m[2]:m[3]], names[m[4]:m[5]])
		if who := owns(m[6]); who == aSecret || is && who != another {
			write(m[6], m[7])
		}
		end := len(s)
		if i+1 < len(all) {
			end = all[i+1][0]
		}
		for at := m[7]; at < end; {
			next := nextNumber.FindStringSubmatchIndex(names[at:min(len(s), at+600)])
			if next == nil || at+next[2] >= end {
				break
			}
			if owns(at+next[2]) == aSecret {
				write(at+next[2], at+next[3])
			}
			at += next[3]
		}
	}
	return b.String() + s[last:]
}

// owner is to whom a number belongs.
type owner int

const (
	nobody owner = iota
	another
	aSecret
)

// ownerOf says to whom belongs what stands behind a text. That is the last name in it that is
// given something, apart from what is in brackets that are closed and what a comma separates
// from the place. When that name says nothing, as prod does in password = { prod: 1234 },
// the name around it counts. A name of a time or an amount is another's wherever it stands.
func ownerOf(before string) owner {
	const most, deep = 200, 8
	before = before[strings.LastIndexByte(before, '\n')+1:]
	closed, beside := 0, false
	// start is where the name begins that was found last, by is the sign behind it, and
	// open says that a bracket is around it.
	found, start, by, open := 0, 0, byte(0), false
	end := nobody
	for i := len(before) - 1; i >= 0; i-- {
		c := before[i]
		arrow := found > 0 && c == '=' && strings.HasPrefix(before[i+1:], ">")
		switch {
		case strings.IndexByte(")]}", c) >= 0 && (found == 0 || i < start):
			closed++
		case found > 0 && i >= start:
		case strings.IndexByte("([{", c) >= 0 && closed > 0:
			closed--
		case strings.IndexByte("([{", c) >= 0:
			if c == '{' && by == '=' && ofCode.MatchString(before[:i]) {
				return end
			}
			beside, open = false, true
		case closed > 0 || beside:
		case c == ',':
			beside = true
		case c == ';' && found > 0:
			return end
		case arrow || isSetting(before, i):
			name := before[max(0, i-most):i]
			if !strings.Contains(name, ">") {
				// Only a type has a comma in it. Without this a long line takes long.
				name = name[strings.LastIndexByte(name, ',')+1:]
			}
			if found == 0 {
				bare := strings.TrimRight(name, ofSign)
				if lasting.MatchString(bare) {
					return another
				}
				end = another
				if isMeant.MatchString(bare) {
					end = nobody
				}
			} else if !open && strings.Trim(before[i+1:start], "> \t") != "" {
				return end
			}
			who, length := nameIn(name)
			if who == aSecret {
				return who
			}
			if who == another {
				return end
			}
			if found++; found > deep {
				return nobody
			}
			start, by, open = i-length, c, false
		}
	}
	return end
}

// nameIn says whether the name at the end of a text is one of a secret or of another thing,
// such as an amount, and how long it is with what stands behind it.
func nameIn(s string) (owner, int) {
	rest := strings.TrimRight(s, ofSign)
	for strings.HasSuffix(rest, "]") && strings.Contains(rest, "[") {
		rest = rest[:strings.LastIndexByte(rest, '[')]
	}
	rest = strings.TrimRight(rest, "\"'`)]!?")
	from := len(strings.TrimRightFunc(rest, func(r rune) bool {
		return strings.ContainsRune("_-.$@", r) || unicode.IsLetter(r) || unicode.IsDigit(r)
	}))
	name, length := rest[from:], len(s)-len(strings.TrimRight(rest[:from], "\"'`"))
	// The name right before the sign counts first. What reads as a name with a type can be
	// the label of a case and a statement: case tokenLimit: secrets = 1.
	if m := nameOf.FindStringSubmatch(ofPass(name)); m != nil {
		if _, is := holds(m[1], m[2]); is && !isAmount(m[2]) {
			return aSecret, length
		}
	}
	if m := secretName.FindStringSubmatch(ofPass(strings.TrimRight(s, ofSign))); m != nil {
		if _, is := holds(m[1], m[2]); is && !isAmount(m[2]) {
			return aSecret, length
		}
		return another, length
	}
	if isAmount(name) {
		return another, length
	}
	return nobody, length
}

// isAmount says that a name ends with a word for an amount or for what is no secret.
func isAmount(name string) bool {
	words := part.FindAllString(name, -1)
	return len(words) > 0 && (amount.MatchString(words[len(words)-1]) || about.MatchString(words[len(words)-1]))
}

// isSetting says that the sign at i gives something to the name before it: an = that compares
// nothing, or a : behind a field and not in a condition.
func isSetting(s string, i int) bool {
	next := s[i+1:]
	switch s[i] {
	case '=':
		return !strings.HasPrefix(next, "=") && !strings.HasPrefix(next, ">") && (i == 0 || strings.IndexByte("=!<>", s[i-1]) < 0)
	case ':':
		name := strings.TrimRight(s[:i], " \t\"'`")
		name = strings.TrimRightFunc(name, func(r rune) bool { return r == '_' || r == '-' || unicode.IsLetter(r) || unicode.IsDigit(r) })
		name = strings.TrimRight(name, " \t\"'`")
		return name == "" || strings.IndexByte("{(,;", name[len(name)-1]) >= 0
	}
	return false
}

// replace writes one group of each match anew, when its name is one of a secret. The name
// is in the first two groups.
func replace(s string, re *regexp.Regexp, group int, with func(from, to int) string) string {
	if !canStand(re, s) {
		return s
	}
	var b strings.Builder
	last := 0
	names := ofPass(s)
	for _, m := range re.FindAllStringSubmatchIndex(names, -1) {
		if _, is := holds(names[m[2]:m[3]], names[m[4]:m[5]]); !is || m[group] < last {
			continue
		}
		b.WriteString(s[last:m[group]] + with(m[group], m[group+1]))
		last = m[group+1]
	}
	return b.String() + s[last:]
}

// blocks hides the values in YAML that stand on the lines below their names.
func blocks(s string, re *regexp.Regexp, hide hiding) string {
	if !canStand(re, s) {
		return s
	}
	var b strings.Builder
	last := 0
	names := ofPass(s)
	for _, m := range re.FindAllStringSubmatchIndex(names, -1) {
		if _, is := holds(names[m[2]:m[3]], names[m[4]:m[5]]); !is || m[0] < last {
			continue
		}
		if from, to := below(s, m[1], m[1]); from < to {
			b.WriteString(s[last:from] + hide(s, from, to))
			last = to
		}
	}
	return b.String() + s[last:]
}

// named hides the values in YAML that stand in a field below the one with their name.
func named(s string, hide hiding) string {
	return replace(s, pair, 6, func(from, to int) string {
		value := s[from:to]
		if scalar.MatchString(strings.TrimSpace(value)) || value[0] == '#' {
			return value
		}
		bare := strings.Trim(value, "\"' \t")
		if ordinary.MatchString(bare) || comesFrom("a.yml", bare) || isMark.MatchString(bare) {
			return value
		}
		return hide(s, from, to)
	})
}

// tuples hides the value of each name of a secret where one line gives several names a value
// each: user, password := "a", "b".
func tuples(s string, judge *codeReader, hide hiding) string {
	if !canStand(list, s) {
		return s
	}
	var b strings.Builder
	last := 0
	for _, m := range list.FindAllStringSubmatchIndex(s, -1) {
		at := m[4]
		if m[0] < last {
			continue
		}
		for i, name := range strings.Split(s[m[2]:m[3]], ",") {
			end := at + valueEnd(s[at:m[5]], isRaw(judge.name))
			name = strings.TrimSpace(name)
			if w := nameOf.FindStringSubmatch(ofPass(name)); w != nil {
				if _, is := holds(w[1], w[2]); is {
					b.WriteString(s[last:at])
					if end == m[5] && slices.ContainsFunc([]string{"`", `"""`, "'''"}, func(q string) bool { return strings.Count(s[at:end], q)%2 == 1 }) {
						// A text goes on below.
						end = max(end, judge.statement(s, at))
					}
					last = judge.literals(&b, s, at, end, hide)
				}
			}
			if last > end && last < m[5] {
				// A command takes what stands right behind it, which can be the comma.
				if end = last - 1; s[end] != ',' {
					end = last + valueEnd(s[last:m[5]], isRaw(judge.name))
				}
			}
			if max(end, last) >= m[5] || i > 20 {
				break
			}
			at = end + 1
		}
	}
	return b.String() + s[last:]
}

// isOfList says that a text is one of the values that := gives to several names, each of
// which was judged with the value that is its own. A text deeper in such a value is none:
// it can have a name there.
func isOfList(s string, at int, raw bool) bool {
	// A longer line is judged by what stands behind each name, which hides more.
	const most = 5000
	from := max(0, at-most)
	from += strings.LastIndexByte(s[from:at], '\n') + 1
	line, _, _ := strings.Cut(s[from:min(len(s), from+2*most)], "\n")
	if len(line) > most {
		return false
	}
	m := list.FindStringSubmatchIndex(line)
	if m == nil || from+m[4] > at || !strings.HasSuffix(strings.TrimSpace(line[:m[4]]), ":=") {
		return false
	}
	values, starts := 1, false
	for start := m[4]; ; values++ {
		end := start + valueEnd(line[start:m[5]], raw)
		if in := at - from; in >= start && in < end {
			starts = strings.TrimSpace(line[start:in]) == ""
		}
		if end == m[5] {
			break
		}
		start = end + 1
	}
	return starts && values == strings.Count(line[m[2]:m[3]], ",")+1
}

// valueEnd is where the first of several values on a line ends. One in backticks or in three
// quotes that goes on below ends nowhere on the line.
func valueEnd(s string, raw bool) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"', '\'', '`':
			if s[i] == '`' {
				end := tick(s, i+1, raw)
				if end < 0 {
					return len(s)
				}
				i = end
			} else if isLong(s, i) {
				end, ok := longEnd(s, i)
				if !ok {
					return len(s)
				}
				i = end - 1
			} else if m := literal.FindStringIndex(s[i:]); m != nil && m[0] == 0 && m[1] > 1 {
				i += m[1] - 1
			}
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ',':
			if depth == 0 {
				return i
			}
		}
	}
	return len(s)
}

// learn keeps the values that were hidden on a line and have to be hidden wherever they
// stand again. The name of a variable is none. One on several lines never stands on a line
// again, and it can be most of the file, so it is not looked at for each line of it.
func (h *hider) learn(before, after string) {
	done := map[string]bool{}
	for found := marks.FindAllString(after, -1); len(found) > 0; found = found[1:] {
		m := found[0]
		value := h.valueOf(m)
		if done[m] || value == "" {
			continue
		}
		done[m] = true
		// What was hidden can have another hidden value in it.
		found = append(found, marks.FindAllString(value, -1)...)
		if strings.Contains(value, "\n") {
			h.long = true
		} else if !isVariable(before, value) && !h.isLookup(before, value) {
			h.keep(value)
		}
	}
}

var (
	digit   = regexp.MustCompile(`\d`)
	oneLine = regexp.MustCompile(`^(\+ |  )(\d+): `)
	isWord  = regexp.MustCompile(`^[\pL\pN_]$`)
)

// canRepeat says that a hidden value is looked for elsewhere. Only one of eight characters
// or more with a digit in it is, or half of the code would be gone with it.
func canRepeat(value string) bool {
	return len(value) >= 8 && !strings.Contains(value, "\n") && digit.MatchString(value) && !marks.MatchString(value)
}

// canRepeatInQuotes says it of a longer one without a digit, such as "rosebud orchard". It
// can be words, so it is looked for only as a whole text in quotes, and not at all when it
// can be a name in the code, such as pull_request.
func canRepeatInQuotes(value string) bool {
	return len(value) >= 12 && !isName.MatchString(value) && !strings.Contains(value, "\n") && !canRepeat(value) && !marks.MatchString(value)
}

// standsInQuotes says that a part of a line is a whole text in quotes.
func standsInQuotes(line string, from, to int) bool {
	if from == 0 || strings.IndexByte("\"'`", line[from-1]) < 0 {
		return false
	}
	return strings.HasPrefix(strings.TrimPrefix(line[to:], `\`), line[from-1:from])
}

// repeated hides in a text every value that was hidden somewhere else, where it stands as a
// whole word.
func (h *hider) repeated(text string) string { return h.without(text, h.standing(text)) }

// standing are the hidden values that stand in a text, longest first.
func (h *hider) standing(text string) []string {
	var values []string
	for value := range h.repeats {
		if strings.Contains(text, value) && (canRepeat(value) || canRepeatInQuotes(value)) {
			values = append(values, value)
		}
	}
	slices.SortFunc(values, func(a, b string) int { return cmp.Or(len(b)-len(a), cmp.Compare(a, b)) })
	return values
}

// without is one line without the values.
func (h *hider) without(line string, values []string) string {
	for _, value := range values {
		v, inQuotes := value, !canRepeat(value)
		var b strings.Builder
		last := 0
		taken := marks.FindAllStringIndex(line, -1)
		for at := 0; ; {
			i := strings.Index(line[at:], v)
			if i < 0 {
				break
			}
			from, to := at+i, at+i+len(v)
			at = from + 1
			if from < last || !isWhole(line, from, to) || inQuotes && !standsInQuotes(line, from, to) || slices.ContainsFunc(taken, func(m []int) bool { return from < m[1] && to > m[0] }) {
				continue
			}
			b.WriteString(line[last:from] + h.markOf(value))
			last, at = to, to
		}
		line = b.String() + line[last:]
	}
	return line
}

// isWhole says that a part of a line is no part of a longer word. An escape in front of it,
// such as \n, is none.
func isWhole(line string, from, to int) bool {
	runes := func(s string) []rune { return []rune(s) }
	edge := func(outer, inner []rune, last bool) bool {
		if len(outer) == 0 || len(inner) == 0 {
			return true
		}
		o, i := outer[0], inner[len(inner)-1]
		if last {
			o, i = outer[len(outer)-1], inner[0]
		}
		return !isWord.MatchString(string(o)) || !isWord.MatchString(string(i))
	}
	return (redact.EndsInEscape(line[:from]) || edge(runes(line[:from]), runes(line[from:to]), true)) && edge(runes(line[to:]), runes(line[from:to]), false)
}

// again hides in all files, as they are about to be sent, what was hidden in one of them. A
// line on which it stood is named, and it holds the change when the change wrote it. A
// file is called by its clean name from then on.
func (h *hider) again(text string, added map[string]map[int]bool) string {
	lines := strings.Split(text, "\n")
	name := ""
	// All of them are looked for once, and not again for each line.
	values := h.standing(text)
	for i, line := range lines {
		m := oneLine.FindStringSubmatch(line)
		if m == nil {
			clean := h.without(line, values)
			if strings.HasPrefix(line, "- ") {
				clean = h.againLost(name, line, values)
			}
			if strings.HasPrefix(line, "FILE: ") {
				name = fileOf(line, added)
				if to := h.without(name, values); to != name {
					added[to] = added[name]
					delete(added, name)
				}
				name = h.without(name, values)
			}
			lines[i] = clean
			continue
		}
		clean := m[0] + h.without(line[len(m[0]):], values)
		if clean == line {
			continue
		}
		lines[i] = clean
		n, _ := strconv.Atoi(m[2])
		at := fmt.Sprintf("%s:%d", name, n)
		held := m[1] == "+ " && slices.ContainsFunc(marks.FindAllString(clean, -1), func(m string) bool {
			return strings.Count(clean, m) > strings.Count(line, m)
		})
		if !slices.ContainsFunc(h.places, func(p place) bool { return h.without(p.at, values) == at && (p.held || !held) }) {
			h.places = append(h.places, place{at: at, first: n, last: n, marks: marks.FindAllString(clean, -1), held: held})
		}
	}
	return strings.Join(lines, "\n")
}

// againLost does it for a line that the change takes away. It is named as such, and it
// holds the change only when nothing is left of it.
func (h *hider) againLost(name, line string, values []string) string {
	at := 0
	if of := h.lost[name]; len(of) > 0 {
		at, h.lost[name] = of[0], of[1:]
	}
	clean := "- " + h.without(line[2:], values)
	if clean == line {
		return line
	}
	p := place{at: fmt.Sprintf("%s:%d (removed)", h.without(name, values), at), marks: marks.FindAllString(clean, -1), held: hidesAll(line[2:], clean[2:])}
	if !slices.ContainsFunc(h.places, func(q place) bool { return h.without(q.at, values) == p.at && (q.held || !p.held) }) {
		h.places = append(h.places, p)
	}
	return clean
}

// fileOf is the name of the file that a line begins. What stands behind it in brackets can
// have the old name of the file in it, with brackets of its own.
func fileOf(line string, files map[string]map[int]bool) string {
	line = strings.TrimPrefix(line, "FILE: ")
	name := line[:max(strings.LastIndex(line, " ("), 0)]
	found := ""
	for file := range files {
		if len(file) > len(found) && strings.HasPrefix(line, file+" (") {
			found = file
		}
	}
	return cmp.Or(found, name)
}

// isTerraform says that a file is one of Terraform, in which a value without quotes is code.
func isTerraform(name string) bool { return strings.EqualFold(path.Ext(name), ".tf") }

// learnFrom keeps the hidden values of the other files of the change, so that they are
// hidden in the ones that are sent. It leaves no mark and no place in the report. Of a file
// that cannot be cleaned every value counts, and of a very long one only what the change
// wrote. The old contents count too, also of a file that is sent, because the change can
// move a secret out of it and into another.
//
// It returns the files made to hold secrets in which it found none, now or before. Their
// secrets are written in a way that no rule reads, so one of them can stand in a file that
// is sent.
func (h *hider) learnFrom(ctx context.Context, reader FileReader, files []change.File, shown map[string]bool) (silent, unclean, cut []change.File) {
	const most = 1 << 20
	renamed := map[string]bool{}
	for _, f := range files {
		if f.Status == change.StatusRenamed {
			renamed[f.OldPath] = true
		}
	}
	// A side is a file as it is, or as it was.
	type side struct {
		change.File
		of            int
		gone          bool
		kept, unknown bool
		// unclean says that nobody could search it, and cut that at most its
		// new lines were.
		unclean, cut bool
		own          *hider
	}
	var sides []*side
	for i, f := range files {
		kept := keepsSecrets(f.Path) && !f.Script && !f.WasScript
		if f.Status != change.StatusDeleted && !shown[f.Path] && (kept || !f.Binary) {
			sides = append(sides, &side{File: f, of: i, kept: kept})
		}
		// The list has the old name of a renamed file as one that is gone. It is read once.
		name := cmp.Or(f.OldPath, f.Path)
		if f.Status == change.StatusAdded || f.Status == change.StatusDeleted && renamed[f.Path] || f.Binary && !keepsSecrets(name) {
			continue
		}
		sides = append(sides, &side{File: change.File{Path: name}, of: i, gone: true, kept: keepsSecrets(name) && !f.WasScript})
	}
	var all sync.WaitGroup
	room := make(chan struct{}, runtime.GOMAXPROCS(0))
	for _, s := range sides {
		all.Add(1)
		room <- struct{}{}
		go func() {
			defer func() { <-room; all.Done() }()
			var text string
			var whole, ok, failed bool
			if s.gone {
				text, whole, failed = contentBefore(ctx, reader, s.Path)
			} else {
				text, whole, _ = fetchContent(ctx, reader, s.File, s.Path)
				// The change wrote it, so it is there. A submodule is no file.
				failed = !whole && reader != nil && !isSubmodule(s.File)
			}
			s.cut = whole && len(text) > most
			whole = whole && !s.cut
			s.own = newHider(h.known)
			s.own.real = s.Path
			if whole {
				_, ok = s.own.file(ctx, s.Path, text, nil)
			} else {
				text = addedText(s.File)
				_, ok = s.own.added(ctx, s.File, text)
			}
			if !ok {
				for value := range s.own.marks {
					s.own.keep(value)
				}
			}
			s.unclean = !ok || failed
			// Nobody knows what a script was given either when it cannot be read.
			missing := s.gone && !whole && keepsSecrets(s.Path)
			// A secret that is not looked for elsewhere counts as one that was not found.
			found := false
			for value := range s.own.repeats {
				found = found || canRepeat(value)
			}
			s.unknown = !found && !s.own.long && (missing || s.kept && (len(s.own.repeats) > 0 || isUnread(s.File, text, whole, ok)))
		}()
	}
	all.Wait()
	// A file is named once, for the worse of its two sides. The first two hold the change.
	const isUnknown, isUnclean, isCut = 3, 2, 1
	worst := make([]int, len(files))
	for _, s := range sides {
		for value, written := range s.own.repeats {
			// One of a file that is sent has its mark already.
			if _, ok := h.repeats[value]; !ok && (canRepeat(value) || canRepeatInQuotes(value)) {
				h.repeats[value] = written
			}
		}
		switch {
		case s.unknown:
			worst[s.of] = max(worst[s.of], isUnknown)
		case s.unclean:
			worst[s.of] = max(worst[s.of], isUnclean)
		case s.cut:
			worst[s.of] = max(worst[s.of], isCut)
		}
	}
	for i, f := range files {
		switch worst[i] {
		case isUnknown:
			silent = append(silent, f)
		case isUnclean:
			unclean = append(unclean, f)
		case isCut:
			cut = append(cut, f)
		}
	}
	return silent, unclean, cut
}

// contentBefore is what was in a file before the change, or false when that cannot be read.
func contentBefore(ctx context.Context, reader FileReader, name string) (text string, ok, failed bool) {
	old, is := reader.(OldFileReader)
	if !is {
		return "", false, false
	}
	text, ok, err := old.OldFile(ctx, name)
	if wide, is := change.TextOf(name, []byte(text)); is {
		text = wide
	}
	// A new file was not there before, and a link or a submodule has no text.
	return text, ok && err == nil, err != nil && !errors.Is(err, change.ErrNotAFile)
}

// isSubmodule says that a change wrote nothing but the commit of a submodule.
func isSubmodule(f change.File) bool {
	return len(f.AddedLines) == 1 && !f.LinesTruncated && ofSubmodule.MatchString(f.AddedLines[0].Text)
}

// isUnread says of a file made to hold secrets, in which none was found, that there can be
// one. A .env is read line by line, so one that was read whole has none. Of a file that was
// not read whole the rest can have one, also when nothing of it is known.
func isUnread(f change.File, text string, whole, ok bool) bool {
	if !whole && (f.Binary || f.LinesTruncated || len(f.AddedLines) == 0) {
		return true
	}
	if whole && ok && isEnv(f.Path) {
		return false
	}
	return slices.ContainsFunc(splitLines(text), func(l string) bool { return !remark.MatchString(l) })
}

// keep remembers a hidden value as it is written without its quotes and without the
// comment behind it, because it can stand again without them, or with others. So can the
// password in an address or behind a user.
func (h *hider) keep(value string) {
	bare := bareValue(value)
	h.repeats[bare] = value
	for _, part := range redact.PasswordsIn(bare) {
		h.repeats[part] = part
	}
	if m := ofUser.FindStringSubmatch(bare); m != nil && !ofImage.MatchString(m[1]) {
		h.repeats[m[1]] = m[1]
	}
	// So can a text that is put into it, as in `${x ?? `a`}`. What stands between two quotes
	// can also be code, and that does no harm: it hardly stands anywhere else.
	if strings.Contains(value, "${") {
		texts := strings.FieldsFunc(value, func(r rune) bool { return strings.ContainsRune("\"'`", r) })
		for _, text := range texts[min(1, len(texts)):] {
			if canRepeat(text) && !ofEnvironment.MatchString(text) {
				h.repeats[text] = text
			}
		}
	}
}

var (
	// ofUser is a password behind a user, and ofImage what stands there when it is the
	// version of an image: postgres:17-alpine.
	ofUser  = regexp.MustCompile(`^[\w.@+-]+:([^\s:/]+)$`)
	ofImage = regexp.MustCompile(`^v?\d+(?:[.-][a-z\d]+)+$`)
)

// bareValue is a value without quotes around it and without a comment behind it.
func bareValue(value string) string {
	value = strings.TrimSpace(value)
	if m := inQuotes.FindStringSubmatch(value); m != nil {
		return strings.TrimSpace(m[1] + m[2] + m[3])
	}
	if at := behindValue.FindStringIndex(value); at != nil && at[0] > 0 {
		value = value[:at[0]]
	}
	return strings.TrimSpace(value)
}

// markOf is the mark of a value that stands again: the one it was hidden with.
func (h *hider) markOf(value string) string {
	if _, ok := h.marks[value]; !ok {
		if m, ok := h.marks[h.repeats[value]]; ok && isMark.MatchString(m) {
			return m
		}
	}
	return h.mark(value)
}

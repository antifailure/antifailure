package review

import (
	"regexp"
	"slices"
	"strings"
)

var (
	// object is a name of a secret that is given an object, and inBrackets the last name in
	// brackets behind one, as in token["type"].
	object = regexp.MustCompile("(?i)" + secretWords + "([\\w.-]*)(?:[\"'`\\])]*\\s*(?::[ \\t]*[\\w.<>|&\\[\\]?, ]{1,60}=|=>|:=|=|:)|" + typed + ")\\s*" +
		"(?:map\\[[^\\]\\n]*\\][\\w.*]*)?([{\\[])")
	inBrackets = regexp.MustCompile("\\[\\s*(?::([\\w-]+)|[\"'`]([\\w -]+)[\"'`])\\s*\\][^\\[\\]]*$")
	// field is a name in an object with the sign behind it, and noSecret is the last word of
	// one that stands beside a secret and is none.
	field    = regexp.MustCompile("^(?:([A-Za-z_$][\\w$-]*)|[\"'`:]([^\"'`\\n]{1,80}?)[\"'`]?)\\s*(?:=>|:|=)")
	noSecret = regexp.MustCompile(`(?i)^(?:user|username|login|email|host|hostname|region|scope|role|kind|method|mode|provider|algorithm|alg|format|pattern|encoding|` +
		`description|title|text|message|note|comment|help|button|icon|color|class|style|variant|example|prefix|suffix|header|issuer|audience|account|project|` +
		`service|namespace|bucket|database|driver|schema|component|import|from|source|in)s?$`)
)

// isAside says that the last name in brackets behind the name of a secret is about it and
// holds none, as in token["type"].
func isAside(behind string) bool {
	m := inBrackets.FindStringSubmatch(behind)
	return m != nil && isBeside(m[1]+m[2])
}

// isBeside says that a field of a secret has no secret in it.
func isBeside(name string) bool {
	words := part.FindAllString(name, -1)
	return isAmount(name) || slices.ContainsFunc(words, about.MatchString) || len(words) > 0 && noSecret.MatchString(words[len(words)-1])
}

// inObject is a place in an object: hides says that its fields have secrets, given that a
// name stands before the place, and secret that this name has one.
type inObject struct{ hides, given, secret bool }

// fields hides the texts in an object that is given to the name of a secret, on one line or
// on several: secrets = { db: "a" }. A field that says it is something else keeps its text,
// and so do the fields below it, up to one that has the name of a secret.
func fields(s string, judge *codeReader, hide hiding) string {
	// An object that goes on for longer is read up to here.
	const most = 20_000
	if !canStand(object, s) {
		return s
	}
	var b strings.Builder
	last, done := 0, 0
	names := ofPass(s)
	for _, m := range object.FindAllStringSubmatchIndex(names, -1) {
		if _, is := holds(names[m[2]:m[3]], names[m[4]:m[5]]); !is || m[6] < done || isAside(s[m[5]:m[6]]) || isRead(judge.name) && judge.inText(s, m[6]) {
			continue
		}
		at, i := inObject{hides: true}, m[7]
		var outer []inObject
		for end := min(len(s), i+most); i < end; {
			if f := field.FindStringSubmatchIndex(s[i:min(len(s), i+200)]); !at.given && f != nil && !strings.HasPrefix(s[i+f[1]:], "=") && !strings.HasPrefix(s[i+f[1]:], ":") {
				name := s[i+max(f[2], f[4]) : i+max(f[3], f[5])]
				who, _ := nameIn(name)
				at.given, at.secret = true, who == aSecret || at.hides && !isBeside(name)
				i += f[1]
				continue
			}
			switch c := s[i]; {
			case strings.IndexByte("\"'`", c) >= 0:
				_, _, behind := judge.inside(s, i)
				if at.given && at.secret {
					b.WriteString(s[last:i])
					behind = max(judge.literals(&b, s, i, behind, hide), behind)
					last = behind
				}
				i = behind
			case strings.IndexByte("{[(", c) >= 0:
				// What a call is given and what is in a list is judged elsewhere.
				outer = append(outer, at)
				at = inObject{hides: at.given && at.secret && c == '{'}
				i++
			case strings.IndexByte("}])", c) >= 0:
				i++
				if len(outer) == 0 {
					end = i
					break
				}
				at, outer = outer[len(outer)-1], outer[:len(outer)-1]
			case c == ',' || c == ';' || c == '\n' && field.MatchString(strings.TrimSpace(s[i:min(len(s), i+200)])):
				at.given = false
				i++
			case isLetter(c) || c == '_' || c == '$':
				// The rest of a word is no field.
				for i < len(s) && (isLetter(s[i]) || s[i] == '_' || s[i] == '$') {
					i++
				}
			default:
				i++
			}
		}
		done = i
	}
	return b.String() + s[last:]
}

var (
	// makesPattern is a call that makes a regular expression.
	makesPattern = regexp.MustCompile(`^(?:new\s+)?(?:regexp\.(?:Must)?Compile(?:POSIX)?|re\.compile|RegExp|(?:Regexp?|Pattern)(?:\.new|::new|\.compile)?)\($`)
	// verb is the first word of a statement of SQL.
	verb = regexp.MustCompile(`^\s*(?:ABORT|ALTER|ANALYZE|ATTACH|BACKUP|BEGIN|CALL|CHECKPOINT|CLOSE|CLUSTER|COMMENT|COMMIT|COPY|CREATE|DEALLOCATE|DECLARE|DELETE|DENY|DETACH|` +
		`DISCARD|DO|DROP|END|EXEC|EXECUTE|EXPLAIN|FETCH|FLUSH|GRANT|HANDLER|IMPORT|INSERT|KILL|LISTEN|LOAD|LOCK|MERGE|MOVE|NOTIFY|OPTIMIZE|PRAGMA|PREPARE|PURGE|` +
		`REASSIGN|REFRESH|REINDEX|RELEASE|RENAME|REPLACE|RESET|RESTORE|REVOKE|ROLLBACK|SAVEPOINT|SECURITY|SELECT|SET|SHOW|SHUTDOWN|START|TABLE|TRUNCATE|UNLISTEN|` +
		`UPDATE|UPSERT|USE|VACUUM|VALUES|WITH)\b`)
	threeWords = regexp.MustCompile(`^\s*\S+\s+\S+\s+\S`)
	// givesPassword is a statement that gives an account its password, and textInSQL what
	// begins a text in one. $1 is a place.
	givesPassword = regexp.MustCompile(`(?i)\b(?:identified|(?:role|user|login)\b[^;]*\b(?:password|pwd))\b`)
	textInSQL     = regexp.MustCompile(`\$(?:\D|$)`)
	// aWord is a run of letters and digits, and aNumber one that can be a secret by itself.
	aWord   = regexp.MustCompile(`\w{8,}`)
	aNumber = regexp.MustCompile(`\d{4}`)
	// wordInQuotes is a plain text in quotes in a pattern, which can be a secret.
	wordInQuotes = regexp.MustCompile("[\"'`][\\w .!@#%-]{3,}\\\\?[\"'`]")
	// label is made of nothing but the words for secrets, such as "Private key". One word
	// alone can be a bad password.
	label = regexp.MustCompile(`^(?:API|Private|Public|Secret|Access|Refresh|Client|Signing|Encryption)(?: (?:API|private|public|secret|access|refresh|client|signing|encryption))*(?: (?:key|token|password|passphrase|credential)s?)$`)
)

// isOpenCode says that code of the program under the name of a secret has nothing in it that
// can be one, so that it is shown: nothing hidden before, no long number and no long word with
// a digit. All other code there is hidden and holds the change, because nobody has read it.
func isOpenCode(code string) bool {
	return !marks.MatchString(code) && !aNumber.MatchString(code) &&
		!slices.ContainsFunc(aWord.FindAllString(code, -1), digit.MatchString)
}

// isOpenSQL says it of a statement.
func isOpenSQL(code string) bool {
	return verb.MatchString(code) && threeWords.MatchString(code) && isOpenCode(code) && !strings.ContainsAny(code, "\"'`") && !textInSQL.MatchString(code) && !givesPassword.MatchString(code)
}

// isNotice says that a text is words for people about what is wrong or needed, such as
// "Password is required". It is shown. A text that only names the secret, or only says that
// something is wrong, can be a password, and what a call runs or loads can do something, so all
// of them are hidden and hold the change.
func isNotice(s string, from, to int) bool {
	value := s[from:to]
	says := counts.MatchString(value) || tells.MatchString(value) && saysAbout.MatchString(value)
	if !oneWord.MatchString(value) && (!message.MatchString(value) || !says || statement.MatchString(value) || verb.MatchString(value)) {
		return false
	}
	// A call that starts further away is not looked for.
	before := strings.TrimRight(s[max(0, from-600):from], "\"'`")
	if runs.MatchString(before) {
		return false
	}
	closed := 0
	for i := len(before) - 1; i >= 0; i-- {
		switch before[i] {
		case ')', '}':
			closed++
		case '(', '{':
			if closed > 0 {
				closed--
				continue
			}
			ahead := strings.TrimRight(before[:i], " \t")
			if before[i] == '{' && (strings.HasSuffix(ahead, ")") || strings.HasSuffix(ahead, "=>")) {
				// The body of a function is given to nobody.
				return true
			}
			if before[i] == '(' && runs.MatchString(ahead) {
				return false
			}
		}
	}
	return true
}

// runs is the name of a call that runs or loads what it is given, right before the place.
var runs = regexp.MustCompile(`(?i)(?:(?:exec|spawn|system|popen|eval|shell|import|include|load|dlopen|passthru)\w*|` +
	`(?:^|[^\w])(?:sh|bash|zsh|cmd|command\w*|call|run\w*|require(?:_once|_relative|Actual)?|check_output|check_call|proc_open|fork|compile|` +
	`function|source|start|launch|invoke\w*|query\w*|setTimeout|setInterval)|\$)[ \t]*$`)

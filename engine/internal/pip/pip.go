// Package pip reads the lines of a requirements file the way pip does.
//
// Two checks need them: the supply chain check, which asks where a package comes
// from, and the vulnerability check, which asks which version it is. A line one
// of them does not see is a package nobody looked at, so there is one reader,
// and it follows pip's own order of joining lines and dropping comments.
package pip

import (
	"errors"
	"iter"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// coding is how a file names its own encoding, in one of its first two lines.
var coding = regexp.MustCompile(`coding[:=]` + space + `*([-\w.]+)`)

// Text is the text of a requirements file, or an error when pip would read it in
// another encoding than UTF-8. The same bytes are other lines there.
func Text(raw string) (string, error) {
	if text, marked := strings.CutPrefix(raw, "\ufeff"); marked {
		// pip looks for no other sign after this one.
		raw = text
	} else {
		for i, line := range strings.SplitN(raw, "\n", 3) {
			if i == 2 || !strings.HasPrefix(line, "#") {
				continue
			}
			if m := coding.FindStringSubmatch(line); m != nil {
				switch strings.ReplaceAll(strings.ToLower(m[1]), "_", "-") {
				case "utf-8", "utf8", "ascii", "us-ascii":
				default:
					return "", errors.New("it names another encoding than UTF-8")
				}
				break
			}
		}
	}
	if !utf8.ValidString(raw) || strings.ContainsRune(raw, 0) {
		return "", errors.New("it is not UTF-8 text")
	}
	return raw, nil
}

// lineEnds are what Python's splitlines ends a line at. pip uses it, so a form
// feed after a comment starts a line that is installed.
const lineEnds = "\n\v\f\r\x1c\x1d\x1e\u0085\u2028\u2029"

// space is what Python's \s matches. Go's knows six of these, and a line that
// ends in one of the others would be read in another way than pip does.
const space = `[\t-\r\x1c-\x20\x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}]`

func isSpace(r rune) bool {
	return r >= '\t' && r <= '\r' || r >= 0x1c && r <= ' ' || r == 0x85 || r == 0xa0 || r == 0x1680 ||
		r >= 0x2000 && r <= 0x200a || r == 0x2028 || r == 0x2029 || r == 0x202f || r == 0x205f || r == 0x3000
}

var comment = regexp.MustCompile(`(^|` + space + `+)#.*$`)

// comments are lines that hold nothing else.
var commentLine = regexp.MustCompile(`^` + space + `*#`)

// Lines joins continued lines and drops comments, in pip's order: a line that is
// a comment is never continued, and a comment can end a continued line.
func Lines(body string) []string { return slices.Collect(EachLine(body)) }

// EachLine yields the same logical lines without keeping a slice per file.
func EachLine(body string) iter.Seq[string] {
	return func(yield func(string) bool) {
		var open strings.Builder
		flush := func(line string) bool {
			if strings.Contains(line, "#") {
				line = comment.ReplaceAllString(line, "")
			}
			if line := strings.TrimFunc(line, isSpace); line != "" {
				return yield(line)
			}
			return true
		}
		s := strings.TrimPrefix(body, "\ufeff")
		for s != "" {
			line := s
			if i := strings.IndexAny(s, lineEnds); i >= 0 {
				line = s[:i]
				c, size := utf8.DecodeRuneInString(s[i:])
				s = s[i+size:]
				if c == '\r' {
					s = strings.TrimPrefix(s, "\n")
				}
			} else {
				s = ""
			}
			isComment := strings.Contains(line, "#") && commentLine.MatchString(line)
			if strings.HasSuffix(line, "\\") && !isComment {
				open.WriteString(strings.Trim(line, "\\"))
				continue
			}
			if open.Len() > 0 {
				if isComment {
					open.WriteByte(' ')
				}
				open.WriteString(line)
				line = open.String()
				open.Reset()
			}
			if !flush(line) {
				return
			}
		}
		if open.Len() > 0 {
			flush(open.String())
		}
	}
}

// Option is one option of a line. Name is the long form.
type Option struct{ Name, Value string }

// options are the options of a requirements file. The value says whether the
// option takes one. pip accepts any beginning of a long name that fits only one
// of them.
var options = map[string]bool{
	"--index-url": true, "--pypi-url": true, "--extra-index-url": true, "--no-index": false,
	"--constraint": true, "--requirement": true, "--editable": true, "--find-links": true,
	"--no-binary": true, "--only-binary": true, "--prefer-binary": false, "--require-hashes": false,
	"--no-require-hashes": false, "--all-releases": true, "--only-final": true,
	"--pre": false, "--trusted-host": true, "--use-feature": true,
	"--global-option": true, "--hash": true, "--config-settings": true,
}

var short = map[byte]string{
	'i': "--index-url", 'c': "--constraint", 'r': "--requirement", 'e': "--editable", 'f': "--find-links", 'C': "--config-settings",
}

func long(name string) string {
	if _, ok := options[name]; ok {
		return name
	}
	match := ""
	for full := range options {
		if strings.HasPrefix(full, name) {
			if match != "" {
				return ""
			}
			match = full
		}
	}
	return match
}

// Split splits a line into the requirement and its options. As in pip, the
// options start at the first word that begins with a dash.
func Split(line string) (requirement string, opts []Option, err error) {
	words := strings.Split(line, " ")
	at := len(words)
	for i, w := range words {
		if strings.HasPrefix(w, "-") {
			at = i
			break
		}
	}
	requirement = strings.Join(words[:at], " ")
	tokens, err := shellWords(strings.Join(words[at:], " "))
	if err != nil {
		return requirement, nil, err
	}
	for i := 0; i < len(tokens); i++ {
		t := tokens[i]
		var name, value string
		has := false
		switch {
		case strings.HasPrefix(t, "--"):
			name, value, has = strings.Cut(t, "=")
			name = long(name)
		case len(t) > 1 && t[0] == '-':
			name, value = short[t[1]], t[2:]
			has = value != ""
		}
		if name == "" {
			return requirement, nil, errors.New("it has an option pip does not know")
		}
		if options[name] && !has && i+1 < len(tokens) {
			i++
			value = tokens[i]
		}
		if options[name] && strings.TrimSpace(value) == "" {
			return requirement, nil, errors.New("an option has no value")
		}
		opts = append(opts, Option{name, value})
	}
	return requirement, opts, nil
}

// shellWords splits as Python's shlex does.
func shellWords(s string) ([]string, error) {
	var out []string
	var word strings.Builder
	inWord := false
	quote := rune(0)
	escaped := false
	for _, c := range s {
		switch {
		case escaped:
			if quote == '"' && c != '"' && c != '\\' {
				word.WriteRune('\\')
			}
			word.WriteRune(c)
			escaped = false
		case c == '\\' && quote != '\'':
			escaped, inWord = true, true
		case quote != 0:
			if c == quote {
				quote = 0
			} else {
				word.WriteRune(c)
			}
		case c == '"' || c == '\'':
			quote, inWord = c, true
		case strings.ContainsRune(" \t\r\n", c):
			if inWord {
				out = append(out, word.String())
				word.Reset()
				inWord = false
			}
		default:
			word.WriteRune(c)
			inWord = true
		}
	}
	if quote != 0 || escaped {
		return nil, errors.New("a quote is left open")
	}
	if inWord {
		out = append(out, word.String())
	}
	return out, nil
}

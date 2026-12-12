package coverage

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// The Markdown rendering is posted as a pull request comment, so every value it
// shows that came from the repository or the run (paths, route patterns,
// workflow names, unmatched requests and notes) is untrusted. A path can hold a
// newline, a link, raw HTML or a mention, and each of those would change the
// comment. These helpers keep each value to one line and show it as literal
// text.

const (
	codeMaxRunes = 160
	textMaxRunes = 300
	ellipsis     = "…"
	zeroWidth    = "\u200b"
)

// mdTextMeta is every character that Markdown can read as syntax in running
// text. A backslash before each one makes it show as itself.
const mdTextMeta = "\\`*_{}[]()<>#+-!|~&"

// collapseControls turns each run of control characters and line separators
// into one space, so a value can never start a new line or a new block.
func collapseControls(s string) string {
	var b strings.Builder
	inRun := false
	for _, r := range s {
		if unicode.IsControl(r) || r == ' ' || r == ' ' {
			if !inRun {
				b.WriteByte(' ')
				inRun = true
			}
			continue
		}
		inRun = false
		b.WriteRune(r)
	}
	return b.String()
}

// capRunes keeps at most max runes of s, ending a cut value with an ellipsis so
// the reader can see that it was shortened. The ellipsis counts toward max.
func capRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	runes := []rune(s)
	return string(runes[:max-1]) + ellipsis
}

// mdCode shows s as an inline code span. The span is fenced with one more
// backtick than the longest run inside s, so no backtick in s can close it, and
// s is padded with a space when it starts or ends with a backtick. Inside a code
// span Markdown shows the text as written, so a link, a tag or a newline in s
// stays inert. Each @ gets a zero width space after it so a mention in a path
// cannot notify anyone.
func mdCode(s string) string {
	s = capRunes(collapseControls(s), codeMaxRunes)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "@", "@"+zeroWidth)
	fence := strings.Repeat("`", longestBacktickRun(s)+1)
	pad := ""
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		pad = " "
	}
	return fence + pad + s + pad + fence
}

// mdText shows free text, such as a note, as running text. Control characters
// become spaces, the text is capped, every Markdown metacharacter is escaped
// with a backslash, and each @ is followed by a zero width space so it cannot
// notify anyone.
func mdText(s string) string {
	s = capRunes(collapseControls(s), textMaxRunes)
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '@':
			b.WriteString("@" + zeroWidth)
		case strings.ContainsRune(mdTextMeta, r):
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

// longestBacktickRun is the length of the longest unbroken run of backticks in s.
func longestBacktickRun(s string) int {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
			continue
		}
		run = 0
	}
	return longest
}

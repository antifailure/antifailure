package redact

import (
	"regexp"
	"strings"
)

// LeftOut stands where the rest of a log was left out.
const LeftOut = "The rest is left out here because it may hold data. Run the same command on your computer to see it."

var (
	// Where a database starts to quote a value. What stands before it, such as the name
	// of the constraint, helps to repair the command. A value can hold any words, so
	// nothing here looks for its end. The database is a masked copy, so this is a second
	// layer: a form it does not know stays, and so do the ordinary reasons of a failure.
	quotesValue = regexp.MustCompile(`(?i)Key \([^\n]*?\)=|Failing row contains|` +
		`(?-i:(?:DETAIL|CONTEXT|STATEMENT|LINE \d+):)|invalid input (?:syntax|value) for|value out of range:|` +
		`value "|malformed [\w ]*literal:|\[SQL:|\bparam(?:eter)?s:|dup key:|` +
		`Duplicate entry|Incorrect [\w ]*value:|Data truncated|Truncated incorrect`)
	address = regexp.MustCompile(`[\p{L}\p{N}._%+'-]+@[\p{L}\p{N}-]+(?:\.[\p{L}\p{N}-]+)+`)
)

// PlainText is Plain for text of more than one line.
func PlainText(s string) string {
	lines := strings.Split(s, "\n")
	for i := range lines {
		lines[i] = Plain(lines[i])
	}
	return strings.Join(lines, "\n")
}

// Log leaves out of the log of a command what may be somebody's data. Give it that log
// and nothing else, because it drops everything after the first value. Take the secrets
// out first: half a secret looks like none.
func Log(s string) string {
	s = PlainText(s)
	if at := quotesValue.FindStringIndex(s); at != nil {
		s = s[:at[1]] + " " + LeftOut
	}
	return address.ReplaceAllString(s, Marker)
}

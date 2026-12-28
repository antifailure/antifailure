package report

import (
	"regexp"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

// Share only the server's sentence. The prefix can include a query and
// bindings. Even the token after "syntax error" can be a literal.
const (
	EmailCaseNote = "Two addresses that differ only in capital letters count as equal in the copy."
	objectName    = `(?:"[^"\r\n]{1,63}"|[a-zA-Z_][a-zA-Z_0-9$]*)(?:\.(?:"[^"\r\n]{1,63}"|[a-zA-Z_][a-zA-Z_0-9$]*))*`
	typeName      = `(?:character varying|double precision|timestamp (?:with|without) time zone|` + objectName + `)(?:\([0-9]+(?:,[0-9]+)?\))?(?:\[\])?`
	signature     = `(?:\((?:` + typeName + `(?:, ` + typeName + `)*)?\))?`
	schemaMessage = `(?:relation|table|column|constraint|type|function|schema|index) ` + objectName + signature +
		`(?: (?:of|for|on) (?:relation|table) ` + objectName + `)? (?:already exists|does not exist)|` +
		`syntax error|column ` + objectName + ` is of type ` + typeName + ` but expression is of type ` + typeName + `|` +
		`column ` + objectName + ` cannot be cast automatically to type ` + typeName + `|` +
		`cannot drop (?:table|view|relation|column|constraint|type|function|schema|index) ` + objectName + signature +
		`(?: (?:of|on) (?:table|relation) ` + objectName + `)? because other objects depend on it|` +
		`permission denied for (?:table|relation|view) ` + objectName
	conversionMessage = `(?:invalid input syntax for type |value is out of range for type )` + typeName
	sizeMessage       = `value too long for type (?:character varying|character|varchar|char)\([0-9]+\)|numeric field overflow`
)

var (
	constraintMessage = strings.ReplaceAll(`null value in column N of relation N violates not-null constraint|`+
		`column N of relation N contains null values|duplicate key value violates unique constraint N|could not create unique index N|`+
		`(?:insert or update|update or delete) on table N violates foreign key constraint N(?: on table N)?|`+
		`new row for relation N violates check constraint N|check constraint N of relation N is violated by some row`, "N", `"[^"\r\n]{1,63}"`)
	brokenConstraint = regexp.MustCompile(`^ERROR: (?:` + constraintMessage + `)(?: \(SQLSTATE 23[0-9A-Z]{3}\))?$`)
	startSentence    = regexp.MustCompile(`\b(?:` + constraintMessage + `|` + schemaMessage + `|` + sizeMessage + `|` + conversionMessage + `)`)
)

var (
	valueStart  = regexp.MustCompile(`\b(?:invalid input syntax for type |value ")`)
	invalidType = regexp.MustCompile(`^(invalid input syntax for type ` + typeName + `)(?:: "|$)`)
	rangeType   = regexp.MustCompile(`(?s)^value ".*" is out of range for type (` + typeName + `)(?: \(SQLSTATE 22003\))?\s*$`)
)

// MigrationLog cuts before the first value. For a range error the type follows
// the value, so only trust a complete suffix at the end of the log.
func MigrationLog(log string) string {
	at := valueStart.FindStringIndex(log)
	if at == nil {
		return redact.Log(log)
	}
	before := redact.Log(log[:at[0]])
	if strings.Contains(before, redact.LeftOut) {
		return before
	}
	rest := log[at[0]:]
	if m := invalidType.FindStringSubmatch(rest); m != nil {
		return before + m[1]
	}
	if m := rangeType.FindStringSubmatch(rest); m != nil {
		return before + "value is out of range for type " + m[1]
	}
	return redact.Log(log)
}

// MigrationSentences returns the safe parts of one error line, without the tool's words.
func MigrationSentences(line string) []string {
	return startSentence.FindAllString(MigrationLog(line), -1)
}

func safeStartMessage(s string) bool {
	message, ok := strings.CutPrefix(s, "ERROR: ")
	if !ok {
		return false
	}
	if before, note := strings.CutSuffix(message, ". "+EmailCaseNote); note {
		return brokenConstraint.MatchString("ERROR: "+before) &&
			(strings.HasPrefix(before, "duplicate key ") || strings.HasPrefix(before, "could not create unique index "))
	}
	return brokenConstraint.MatchString(s) || startSentence.FindString(message) == message && message != ""
}

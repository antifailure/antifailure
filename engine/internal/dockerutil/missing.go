package dockerutil

import (
	"regexp"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

// A shell can report a missing executable during install or at startup.
// Only quote the program, never the line or its arguments.
var shellMissing = regexp.MustCompile(`(?m)^(?:#\d+\s+[\d.]+\s+)?(?:npm (?:error|ERR!) )?(?:/[^:\s]+/)?(?:ba|da|a|z)?sh: (?:(?:line )?\d+: )?([A-Za-z0-9_][\w.+-]{0,63}): (?:command )?not found\s*$`)

// MissingProgram reads the shell diagnostic from an already redacted log.
func MissingProgram(log string) string {
	if m := shellMissing.FindStringSubmatch(redact.Log(log)); m != nil {
		return m[1]
	}
	return ""
}

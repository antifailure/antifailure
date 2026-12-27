package mcp

import (
	"fmt"
	"regexp"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// codeAtStart finds the code of an engine error that was stored as text. Only the
// start counts: what follows can quote a command, and that can hold a code too.
var codeAtStart = regexp.MustCompile(`^(?:[a-z][a-z ]{0,40}: )?(AF-[A-Z]{2,4}-[0-9]{3}): `)

// storedError says what a stored error text means, without its words. command is
// where a person can read them.
func storedError(text, command string) string {
	if text == "" {
		return ""
	}
	if m := codeAtStart.FindStringSubmatch(text); m != nil {
		for _, e := range aferrors.All() {
			if string(e.Code) == m[1] {
				return fmt.Sprintf("%s: %s Next: %s The words in braces are left out. Run "+
					"'%s' in a terminal to read them.",
					e.Code, e.Message, e.NextStep, command)
			}
		}
	}
	return "It failed for a reason that has no error code. Run '" + command + "' in a terminal to read it."
}

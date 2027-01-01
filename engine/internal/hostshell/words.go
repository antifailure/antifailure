package hostshell

import (
	"regexp"
	"strings"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// ImageCommand leaves the program name alone so the image supplies PATH.
func ImageCommand(line string) []string {
	if words := plainWords(line); words != nil {
		return words
	}
	return []string{"/bin/sh", "-c", line}
}

var assignment = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z_0-9]*\+?=`)

func plainWords(line string) []string {
	if strings.ContainsAny(line, "\r\n\\\"'`$;&|<>(){}*?[]~#") {
		return nil
	}
	// Only blanks separate words in sh. A nonbreaking space belongs to the argument.
	words := strings.FieldsFunc(line, func(r rune) bool { return r == ' ' || r == '\t' })
	if len(words) == 0 || assignment.MatchString(words[0]) {
		return nil
	}
	// A builtin can have the same name as a program on PATH.
	switch words[0] {
	case "!", ".", ":", "break", "case", "continue", "do", "done", "elif", "else", "esac",
		"eval", "exec", "exit", "export", "fi", "for", "if", "in", "readonly", "return",
		"set", "shift", "then", "times", "trap", "unset", "until", "while",
		"alias", "bg", "cd", "command", "echo", "false", "fc", "fg", "getopts", "hash",
		"jobs", "kill", "local", "printf", "pwd", "read", "test", "true", "type", "ulimit",
		"umask", "unalias", "wait", "builtin", "declare", "dirs", "disown", "enable",
		"function", "help", "history", "let", "popd", "pushd", "select", "source",
		"time", "typeset", "readarray", "mapfile", "shopt", "suspend":
		return nil
	}
	return words
}

// MissingShell is safe to repeat even when the command contains a secret.
const MissingShell = "This image has no shell, so write the command as plain words or use an image with a shell."

// Match a failure to start the shell itself. A program missing inside a
// running shell has a different fix.
var shellAbsent = regexp.MustCompile(`(?i)(?:stat |exec:? ["']?)(?:/bin/)?sh["']?: (?:stat /bin/sh: )?(?:no such file or directory|executable file not found|not found)`)

// ShellError keeps the command and the daemon's log out of the report.
func ShellError(detail string) error {
	if !shellAbsent.MatchString(detail) {
		return nil
	}
	e := aferrors.Coded(aferrors.AFRUN040, "detail", MissingShell)
	e.Entry.Message = "{detail}"
	e.Entry.NextStep = ""
	return e
}

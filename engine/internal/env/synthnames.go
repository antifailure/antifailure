package env

import (
	"fmt"
	"slices"
	"strings"
	"unicode"

	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

// noteSkippedNames says which files of the project gave no names to what a model
// may be told. An answer that was made up without them can be a poorer one, and
// nobody would know why.
func (o *Orchestrator) noteSkippedNames(report *TestReport, decisions []local.Decision) {
	if !slices.ContainsFunc(decisions, func(d local.Decision) bool { return d.Synthesized }) {
		return
	}
	skipped := o.codeWords(nil).Skipped
	if len(skipped) == 0 {
		return
	}
	report.Notes = append(report.Notes, fmt.Sprintf(
		"the names in %s were hidden from the model that made up answers, because a file that is generated or "+
			"has more than about 1,000 names can be a list of people", oneOrMany(skipped)))
}

func oneOrMany(files []string) string {
	if len(files) == 1 {
		return files[0]
	}
	return fmt.Sprintf("%s and %d more files", files[0], len(files)-1)
}

// everybody are words of a persona's name that name nobody. Most codes have fields
// with these names, and without them a made up answer has nothing to go by.
var everybody = map[string]bool{
	"user": true, "admin": true, "owner": true, "member": true, "customer": true, "guest": true, "visitor": true,
	"account": true, "team": true, "org": true, "new": true, "free": true, "paid": true,
}

// formsOf are the ways in which code or data can write a name of several words, and
// each of the words.
func formsOf(name string) []string {
	words := strings.FieldsFunc(name, func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	out := []string{name, strings.Join(words, "_"), strings.Join(words, "-"), strings.Join(words, "."), strings.Join(words, "")}
	for _, w := range words {
		if !everybody[strings.ToLower(w)] {
			out = append(out, w)
		}
	}
	return out
}

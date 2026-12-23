package env

import (
	"fmt"
	"slices"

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

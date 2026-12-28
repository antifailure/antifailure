package insights

import (
	"fmt"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/volume"
)

// The words for a wait, which the report of a pull request and af insights share.

// Matters reports whether the wait is long enough for a word.
func (w Wait) Matters() bool { return w.MS >= LongWait }

// Title says who has to wait, for what and how long.
func (w Wait) Title() string {
	what := map[Stops]string{
		StopsAll:    "Nobody can read or change %s for at least %s while this change runs",
		StopsWrites: "Nobody can change %s for at least %s while this change runs",
		StopsRows:   "Nobody can change the same rows in %s for at least %s while this change runs",
	}[w.Stops]
	return fmt.Sprintf(what, w.Table, duration(w.MS)) + "."
}

// At is the file and the line, or nothing.
func (w Wait) At() string {
	if w.Path == "" {
		return ""
	}
	if w.Line == 0 {
		return shownPath(w.Path)
	}
	return fmt.Sprintf("%s, line %d", shownPath(w.Path), w.Line)
}

// Detail says which line did it and why it took so long.
func (w Wait) Detail() string {
	at, during, behind := w.At(), "", ""
	if w.During != "" {
		during = ", and this ran meanwhile: " + w.During
	}
	if w.Behind != "" {
		behind = ". It waited for: " + w.Behind
	}
	var out []string
	for _, s := range []struct {
		when bool
		say  string
	}{
		{at == "" && len(w.Ran) > 0, "We could not find the line. These migrations ran: " + strings.Join(w.Ran, ", ")},
		{at == "" && len(w.Ran) == 0 && w.Migration != "", "We could not find the line. It is in the migration " + shownPath(w.Migration)},
		{at == "" && len(w.Ran) == 0 && w.Migration == "", "We could not find the line in your project"},
		{at == "" && w.Statement != "", "The statement is: " + w.Statement},
		{at != "" && w.Statement != "", at + ": " + w.Statement},
		{w.Statement == "" && w.During != "", "The lock was held while this ran: " + w.During},
		{len(w.Also) > 0, "The same goes for " + strings.Join(w.Also, ", ")},
		{w.Kept, "It was quick, but its lock stays until the migration ends" + during},
		{w.QueuedMS >= LongWait/2, "For " + duration(w.QueuedMS) + " of that time it was waiting for its turn itself, " +
			"and everybody who came after it had to wait behind it" + behind},
		{w.AllMS >= LongWait, "For " + duration(w.AllMS) + " of that time nobody could read it either"},
		{w.Rows > 0, "This was measured on the safe database copy, with about " + volume.Rows(w.Rows) + " in this table"},
	} {
		if s.when {
			out = append(out, s.say+".")
		}
	}
	return strings.Join(out, " ")
}

// WaitsText is the part of af insights about them.
func WaitsText(all []Wait) string {
	var b strings.Builder
	for _, w := range all {
		if !w.Matters() {
			continue
		}
		if b.Len() == 0 {
			b.WriteString("Who has to wait while the database changes:\n")
		}
		// A statement or a name can hold what a terminal would obey.
		fmt.Fprintf(&b, "  %s\n    %s\n", coverage.Flatten(w.Title()), coverage.Flatten(w.Detail()))
		if w.Fix != "" {
			fmt.Fprintf(&b, "    Instead: %s\n", coverage.Flatten(w.Fix))
		}
	}
	if b.Len() > 0 {
		b.WriteString("\n")
	}
	return b.String()
}

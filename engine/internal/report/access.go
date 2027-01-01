package report

import "strings"

// AccessNotTested says that this run did not open what belongs to one user as
// another user, and what to write in antifailure.yaml so that it is
// checked. It carries only what the manifest already says and example values.
type AccessNotTested struct {
	// Persona is the lines to add to the personas list. Empty when two accounts
	// can already sign in.
	Persona string `json:"persona,omitempty"`
	// Block is the lines to add at the top level. Empty when the manifest
	// already names an object.
	Block string `json:"block,omitempty"`
	// Reason is why a run that tried this could not tell, in sentences. Empty when no
	// run tried.
	Reason string `json:"reason,omitempty"`
}

// line is the sentence and the lines to add, as one item of a list. The lines
// are fenced and indented under the item, so they can be copied as they are. A
// drafted manifest is in no file, so there is nothing to add the lines to yet.
func (a AccessNotTested) line(drafted bool) string {
	var b strings.Builder
	if a.Reason != "" {
		b.WriteString(prose(a.Reason))
		a.Block = ""
	} else {
		b.WriteString("This run did not open one user's data as another user.")
	}
	if drafted {
		b.WriteString(" The check is set up in antifailure.yaml, and this project has none yet. `af init` writes one.")
		return b.String()
	}
	fenced := func(intro, lines string) {
		if lines == "" {
			return
		}
		fence := strings.Repeat("`", max(3, longestBacktickRun(lines)+1))
		b.WriteString(" " + intro + "\n\n  " + fence + "yaml\n")
		for _, l := range strings.Split(strings.TrimRight(lines, "\n"), "\n") {
			b.WriteString("  " + l + "\n")
		}
		b.WriteString("  " + fence + "\n\n ")
	}
	fenced("The check needs a second account. Add a test user to the `personas` list in antifailure.yaml:", a.Persona)
	fenced("The check needs one object that belongs to one account, with a text that is nowhere else. "+
		"Add this to antifailure.yaml and put in the values of a real object from your test data:", a.Block)
	return strings.TrimRight(b.String(), " \n")
}

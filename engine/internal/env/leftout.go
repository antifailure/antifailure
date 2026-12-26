package env

import (
	"context"
	"errors"
	"fmt"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// maxUnread is how many files get a line of their own that says why they were not
// read. The rest are counted, and the change is held either way.
const maxUnread = 100

// Unfinished says of files that ReadChange could not read that no check has seen
// them. A change that nobody read is not ready to merge. clean takes secrets out
// of a name, which anybody can choose.
func Unfinished(clean func(string) string, files []UnreadFile) []report.Unfinished {
	var out []report.Unfinished
	for _, f := range files[:min(len(files), maxUnread)] {
		out = append(out, report.Unfinished{
			Check:  "What this change does in " + clean(f.Path) + " was not read by any check",
			Reason: clean(f.Why),
		})
	}
	if more := len(files) - maxUnread; more > 0 {
		out = append(out, report.Unfinished{Check: fmt.Sprintf("What this change does in %d more files was not read by any check", more)})
	}
	return out
}

// LeftOutNotes say what no check has read on purpose, on one line for each
// reason. None of them keeps a change from being ready while it names every file.
// Nobody has to find out by themselves. ReadChange comes first.
func (o *Orchestrator) LeftOutNotes() []string {
	if o.change == nil {
		return nil
	}
	var out []string
	for _, l := range []struct {
		why   string
		files []string
	}{
		{"not read by the code review, because the name says test", o.change.leftOut},
		{"links to files that the checks read when they change", o.change.links},
		{"not read, because change.rules on the base branch accepts it as it comes", o.change.accepted},
	} {
		if len(l.files) == 0 {
			continue
		}
		// Each by itself. A secret can begin in one name and end in another, and
		// the names between them would be gone.
		names := make([]string, len(l.files))
		for i, name := range l.files {
			names[i] = o.opts.Redactor.String(name)
		}
		out = append(out, change.NamesNote(l.why, names))
	}
	return out
}

// NotReadNotes are both of the above as lines, for a review without a report. A
// change that could not be read is an error, since no line would say so.
func (o *Orchestrator) NotReadNotes(ctx context.Context, head string) ([]string, error) {
	files := o.ReadChange(ctx, head, false)
	if o.change.unread != "" {
		return nil, errors.New("the change could not be read: " + o.change.unread)
	}
	var out []string
	for _, u := range Unfinished(o.opts.Redactor.String, files) {
		note := u.Check
		if u.Reason != "" {
			note += ": " + u.Reason
		}
		out = append(out, note)
	}
	return append(out, o.LeftOutNotes()...), nil
}

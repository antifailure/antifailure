package uiinspect

import (
	"fmt"
	"slices"
	"strings"
)

// withheld is why a finding has no answer, or nothing when it has one.
//
// The runner names a host on a finding only when the finding may come from what that
// host did not deliver: an error that names what its script provides, a picture it
// serves, a control without code of its own beside a script that never came. When no
// rule mentions the host, that is a gap in the setup and says nothing about the change,
// so the finding is listed as not checked, and the report cannot say ready. A host
// blocked by name is different: the page is meant to work without it, and is judged as
// it is. Nothing else is touched, because one refused tracker must not take the errors
// of a whole application with it.
//
// An answer that says somebody else did not answer has none either while the log of
// refused calls is unread: the application may be right, and only the log can tell.
func withheld(r *Report, f Finding) string {
	if r.RefusedUnread && f.Kind == "server_error" && handled(f) {
		return " It could not be told whether this is the application's: the answer says somebody else did not answer, " +
			"and the log of the calls this app copy refused could not be read."
	}
	without, _ := f.Measured["without"].(string)
	var hosts []string
	for _, h := range strings.Split(without, ", ") {
		if h != "" && slices.Contains(r.Unruled, h) {
			hosts = append(hosts, h)
		}
	}
	if len(hosts) == 0 {
		return ""
	}
	return " It could not be told whether this is the application's: no rule for outside calls mentions " + strings.Join(hosts, ", ") +
		", so the page did not get what it asked for there. Add a rule with mode allow, or with mode block if the page has to work without it."
}

// alike finds the questions that are one question: the same words about the same
// control, with the same reason for having no answer, on several pages. An image that every page loads from somewhere
// else filled the report with twenty of them. The first one is kept and says where else
// it was seen, and the others are repeats. A finding that has an answer is never one,
// because each of those is a place to repair.
func alike(r *Report, findings []Finding) (also map[int]string, repeats map[int]bool) {
	const named = 5
	also, repeats = map[int]string{}, map[int]bool{}
	first, pages := map[string]int{}, map[int][]string{}
	for i, f := range findings {
		why := withheld(r, f)
		if why == "" || f.Same != "" {
			continue
		}
		key := strings.Join([]string{f.Kind, f.Control, f.Detail, refusedJustBefore(r.Refused, f), why}, "\n")
		at, seen := first[key]
		if !seen {
			at, first[key] = i, i
		}
		repeats[i] = seen
		if page := words(f.URL); !slices.Contains(pages[at], page) {
			pages[at] = append(pages[at], page)
		}
	}
	for at, list := range pages {
		switch others := list[1:]; {
		case len(others) == 0:
		case len(others) <= named:
			also[at] = " The same on " + strings.Join(others, ", ") + "."
		default:
			also[at] = fmt.Sprintf(" The same on %s and %d more pages.", strings.Join(others[:named], ", "), len(others)-named)
		}
	}
	return also, repeats
}

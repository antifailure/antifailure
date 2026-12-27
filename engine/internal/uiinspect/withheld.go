package uiinspect

import (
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

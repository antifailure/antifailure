package egress

import (
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

// Beside is what the version before the change tried to reach.
type Beside struct {
	// Base is every decision about the base, and All every one about the change.
	Base, All []local.Decision
	// Settings is why the base would have run with other settings or code than it did,
	// or nothing. It ran with those of the change, so a call of its own can come from
	// something that the change added, and excuses none.
	Settings string
}

// Findings is Finding, told what the version before the change did.
//
// Every host that it called in the same way becomes a finding of its own that only
// warns: a check that fails for it fails on every change. Any other still fails.
// Without a base the answer is that of Finding.
func Findings(e *report.Egress, p report.Policy, b *Beside) []report.Finding {
	f := Finding(e, p)
	if f == nil {
		return nil
	}
	if b == nil || len(e.Surprises) == 0 {
		return []report.Finding{*f}
	}
	base, here, letOut := refusedCalls(b.Base), refusedCalls(b.All), map[string]bool{}
	for _, d := range b.All {
		if d.Allowed {
			letOut[hostKey(d.Host)] = true
		}
	}
	var before, stays, quiet, other, address, open, settings []string
	same := true
	for _, host := range e.Surprises {
		key := hostKey(host)
		found, whole := within(here[key], base[key])
		if found && !letOut[key] && isName(key) && b.Settings == "" {
			before, same = append(before, host), same && whole
			continue
		}
		stays = append(stays, host)
		switch {
		case len(base[key]) == 0:
			quiet = append(quiet, host)
		case letOut[key]:
			open = append(open, host)
		case !isName(key):
			address = append(address, host)
		case b.Settings != "":
			settings = append(settings, host)
		default:
			other = append(other, host)
		}
	}

	var out []report.Finding
	rest := *e
	// That the pages saw a host on the base branch excuses it only where the calls could
	// not be compared, and never one that was let out here.
	rest.SurprisesBefore = slices.DeleteFunc(slices.Clone(e.SurprisesBefore), func(h string) bool {
		return !slices.Contains(quiet, h) || letOut[hostKey(h)]
	})
	if rest.Surprises = stays; len(stays) > 0 {
		f = Finding(&rest, p)
		f.FromPage = true
		for _, said := range []struct {
			hosts []string
			is    string
		}{
			{quiet, "The base branch did not try %. It may not have reached that part."},
			{other, "The base branch calls % too, but not in this way. It may not have reached that part."},
			{address, "The base branch tries % too. It still counts, because it is or can be the address of a cloud's own credentials."},
			{settings, "The base branch tried % too, but it ran with the settings of this change, and " + b.Settings +
				". So nobody can tell whether the call is new."},
			{open, "The base branch tries % too. It still counts, because another call to it was let out here."},
		} {
			if len(said.hosts) > 0 {
				f.Detail += " " + strings.Replace(said.is, "%", strings.Join(said.hosts, ", "), 1)
			}
		}
		out = append(out, *f)
		// Said once is enough.
		rest.BrowserSurprises = nil
	}
	if rest.Surprises = before; len(before) > 0 {
		// The calls themselves were compared, which says more than that the host was seen.
		rest.SurprisesBefore = nil
		f = Finding(&rest, p)
		f.FromPage, f.Level = true, report.LevelWarn
		f.Title = strings.TrimSuffix(f.Title, ".") + ", as it does on the base branch."
		cause := "The version before this change makes the same calls, so this change did not add them."
		if !same {
			cause = "The version before this change calls the same host."
		}
		f.Detail = strings.Replace(f.Detail, usualCause, cause, 1)
		out = append(out, *f)
	}
	return out
}

// refusedCalls are the calls a service was refused that no rule mentions, by host. The
// value is whether the log says what was asked, and not only where.
func refusedCalls(ds []local.Decision) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, d := range ds {
		if len(Summarise([]local.Decision{d}).Surprises) == 0 {
			continue
		}
		port := strconv.Itoa(d.Port)
		if _, at, err := net.SplitHostPort(d.Host); err == nil {
			port = at
		}
		call, whole := port, d.Path != "" && d.Method != "" && !strings.EqualFold(d.Method, "CONNECT")
		if whole {
			call = fmt.Sprintf("%s %s %s", port, strings.ToUpper(d.Method), madeUp.ReplaceAllString(d.Path, "/?"))
		}
		key := hostKey(d.Host)
		if out[key] == nil {
			out[key] = map[string]bool{}
		}
		out[key][call] = whole
	}
	return out
}

// madeUp is a part of a path that is a number or a long id, which two runs of one
// version do not share.
var madeUp = regexp.MustCompile(`/(?:\d+|[0-9a-fA-F-]{12,}|\w*\d\w{15,})(?:\b|$)`)

// within is whether there are calls and each one is among the others, and whether the
// log says of each what was asked.
func within(calls, others map[string]bool) (found, whole bool) {
	whole = true
	for call, asked := range calls {
		if _, ok := others[call]; !ok {
			return false, false
		}
		whole = whole && asked
	}
	return len(calls) > 0, whole
}

// hostKey is a host however it was written: in capitals, with a port, with the dot
// at the end of a full name, or in brackets.
func hostKey(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if name, _, err := net.SplitHostPort(h); err == nil {
		h = name
	}
	return strings.TrimSuffix(strings.Trim(h, "[]"), ".")
}

// holdsAddress is a name that a public service turns into the address in it.
var holdsAddress = regexp.MustCompile(`\d+[.-]\d+[.-]\d+[.-]\d+`)

// isName is whether a host is an ordinary name. An address is never excused, because
// a cloud hands a machine its own credentials at some of them. Nor are the names
// that clouds give those, or an address in an unusual spelling.
func isName(key string) bool {
	labels := strings.Split(key, ".")
	last := labels[len(labels)-1]
	return labels[0] != "metadata" && labels[0] != "instance-data" && !holdsAddress.MatchString(key) &&
		!strings.Contains(key, ":") && last != "" && (last[0] < '0' || last[0] > '9')
}

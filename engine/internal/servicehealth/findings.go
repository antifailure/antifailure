package servicehealth

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/report"
)

// verdict is what the base branch says about an event.
type verdict int

const (
	// fresh: the base was measured and did not do it.
	fresh verdict = iota
	// uncompared: there is no base, or it was not watched for long enough.
	uncompared
	// unsure: the base's log could not be read, or the base did not get as far as
	// the change, so its silence proves nothing.
	unsure
	// unnamed: one side ran out of memory and the other was killed with the same
	// exit code and no reason. Docker sometimes leaves the reason out, so nobody
	// can say whether it is the same end.
	unnamed
	// alone: seen in a part of the run the base is not driven through, or not
	// with the same load. Nobody asked the base, so the change is not blamed, and
	// nobody can say that it is ready either.
	alone
	// old: the base does it too.
	old
	// shared: the base does it too, with settings or an image that the change brought.
	// They may be the cause, so it is not excused.
	shared
)

// killed is the exit code of a process that was killed. Running out of memory
// gives it, and so does anything else that kills.
const killed = 137

type groupKey struct {
	service, rule string
	verdict       verdict
}

// Findings judges a change's reading against the base's. base is nil when no
// base was measured. A crash has the level policy.service_crash gives it, and
// something nobody could look at the one policy.unevaluated gives it. A log that
// was read in part only warns, because writing a lot is no crash. The notes are
// ends that may be what the service is meant to do.
func Findings(change Reading, base *Reading, gate report.Policy) ([]report.Finding, []string) {
	if gate.ServiceCrash == report.LevelIgnore {
		return nil, nil
	}
	var notes []string
	groups := map[groupKey][]Event{}
	for _, e := range change.Events {
		if e.Count == 0 {
			continue
		}
		v := judge(e, base)
		if v == old && (base.Settings != "" || slices.Contains(base.Published, e.Service)) {
			v = shared
		}
		if why := finished(e, v, base); why != "" {
			notes = append(notes, fmt.Sprintf("The %s service ended with exit code 0 after %s. %s",
				e.Service, spent(e.After), why))
			continue
		}
		k := groupKey{e.Service, e.Rule, v}
		groups[k] = append(groups[k], e)
	}
	for k := range groups {
		if k.verdict == fresh || k.verdict == uncompared || k.verdict == shared {
			// The finding that fails the check says it. One that only warns about
			// something the base does as well does not.
			delete(groups, groupKey{k.service, k.rule, alone})
		}
	}

	keys := make([]groupKey, 0, len(groups))
	for k := range groups {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		a, b := keys[i], keys[j]
		if a.service != b.service {
			return a.service < b.service
		}
		if a.rule != b.rule {
			return a.rule < b.rule
		}
		return a.verdict < b.verdict
	})
	var out []report.Finding
	for _, k := range keys {
		events := groups[k]
		f := report.Finding{
			FromPage: true, Rule: k.rule, Level: gate.ServiceCrash, Where: k.service,
			Title: title(k, events), Detail: detail(k, events, base), Quoted: wrote(events), Fix: fixes[k.rule],
			NewHere: k.verdict == fresh, Uncompared: k.verdict != fresh && k.verdict != old,
		}
		for _, e := range events {
			f.Count += e.Count
		}
		if k.verdict == unsure || k.verdict == unnamed || k.verdict == alone || k.verdict == old {
			f.Level = report.LevelWarn
		}
		f.NotChecked = (k.verdict == alone && k.rule != RuleLogged) || ((k.verdict == unsure || k.verdict == unnamed) && base.DroveLess != "")
		out = append(out, f)
	}
	for _, u := range change.Unread {
		if gate.Unevaluated == report.LevelIgnore {
			// Accepted by the project, and still said.
			note := "Not looked at, which policy.unevaluated accepts. " + u.What
			if !u.Foreign {
				note += ": " + cut(u.Why, 300)
			}
			notes = append(notes, note)
			continue
		}
		where := u.Service
		if where == "" {
			where = "every service"
		}
		level := gate.Unevaluated
		if u.InPart {
			level = report.LevelWarn
		}
		f := report.Finding{
			FromPage: true, NotChecked: true, Rule: RuleNotChecked, Level: level, Where: where, Count: 1,
			Title: u.What, Fix: fixes[RuleNotChecked],
		}
		if why := "The reason: " + cut(u.Why, 300) + "."; u.Foreign {
			f.Quoted = why
		} else {
			f.Detail = why
		}
		out = append(out, f)
	}
	return out, notes
}

// finished says why an end with exit code 0 is only a note, or nothing when it is
// a finding. A worker that ends with 0 may be one that is meant to finish.
func finished(e Event, v verdict, base *Reading) string {
	switch {
	case e.Rule != RuleStopped || e.ExitCode != 0:
		return ""
	case v == old:
		return "It ended on the base branch too."
	case e.Kind == "web":
		return ""
	case v == shared:
		return "It may be meant to finish. It ended on the base branch too, which ran with the settings or the image of this change."
	case base == nil:
		return "It may be meant to finish, and there was no base branch to compare it with."
	case base.Services != nil && !base.Services[e.Service]:
		return "It may be meant to finish, and the base branch does not have it."
	case v == uncompared:
		return "It may be meant to finish, and the base branch was not watched for as long."
	}
	return ""
}

func judge(e Event, base *Reading) verdict {
	nameless := false
	if base != nil {
		for _, b := range base.Events {
			if b.Service != e.Service {
				continue
			}
			if e.Rule == RuleStopped && e.ExitCode == 0 && b.Rule != RuleLogged {
				// It did not stay up on the base either, however it ended there.
				return old
			}
			if b.Rule != e.Rule {
				nameless = nameless || maybeTheSameKill(b, e)
				continue
			}
			if b.Signature == e.Signature || (b.ExitCode == e.ExitCode && (b.Unexplained || e.Unexplained)) {
				return old
			}
		}
	}
	switch {
	case e.Part == Alone || (e.Part == Loaded && base != nil):
		return alone
	case base == nil:
		return uncompared
	case nameless:
		return unnamed
	case e.Rule != RuleLogged && base.Watched < e.After:
		return uncompared
	case e.Rule == RuleLogged && base.missed(e.Service):
		return unsure
	case base.DroveLess != "":
		return unsure
	default:
		return fresh
	}
}

// maybeTheSameKill says whether two ends differ only in that one of them has
// memory as its reason and the other has none. Both have to have the exit code of a
// kill: an application that fails with a code of its own is not one Docker forgot
// to explain.
func maybeTheSameKill(a, b Event) bool {
	if a.ExitCode != killed || b.ExitCode != killed {
		return false
	}
	return (a.Rule == RuleOutOfMemory && b.Rule == RuleStopped) || (a.Rule == RuleStopped && b.Rule == RuleOutOfMemory)
}

// missed says whether something of this service could not be looked at.
func (r *Reading) missed(service string) bool {
	return slices.ContainsFunc(r.Unread, func(u Unread) bool { return u.Service == service || u.Service == "" })
}

func title(k groupKey, events []Event) string {
	var what string
	switch {
	case k.rule == RuleCrashed:
		what = fmt.Sprintf("crashed with exit code %d", events[0].ExitCode)
	case k.rule == RuleOutOfMemory:
		what = "ran out of memory"
	case k.rule == RuleStopped && events[0].ExitCode != 0:
		what = fmt.Sprintf("was killed (exit code %d) and did not come back", events[0].ExitCode)
	case k.rule == RuleStopped:
		what = "stopped by itself"
	default:
		what = "logged a crash and kept running"
	}
	if k.verdict == old {
		what += ", as it does on the base branch"
	}
	return "The " + k.service + " service " + what
}

func detail(k groupKey, events []Event, base *Reading) string {
	var parts []string
	times, loaded := 0, false
	for _, e := range events {
		times += e.Count
		loaded = loaded || e.Part == Loaded
	}
	if times > 1 {
		parts = append(parts, fmt.Sprintf("It happened %d times.", times))
	}
	if len(events) > 1 {
		parts = append(parts, fmt.Sprintf("There were %d different ones.", len(events)))
	}
	if k.rule != RuleLogged {
		parts = append(parts, fmt.Sprintf("It ended after %s.", spent(events[0].After)))
		restarts := 0
		for _, e := range events {
			restarts += e.Restarts
		}
		switch {
		case restarts == 1:
			parts = append(parts, "It was started again.")
		case restarts > 1:
			parts = append(parts, fmt.Sprintf("It was started again %d times.", restarts))
		default:
			parts = append(parts, "Nothing started it again.")
		}
		if k.rule == RuleStopped && events[0].ExitCode == killed {
			// Seen on a Docker daemon that had been up for days: it ended a
			// container at its memory limit and did not say that it had.
			parts = append(parts, "A service at its memory limit ends with this code too, and Docker does not always say so.")
		}
	}
	switch k.verdict {
	case fresh:
		parts = append(parts, "The base branch did not do this.")
	case uncompared:
		if base == nil {
			parts = append(parts, "The base branch was not measured, so this may be older than the change.")
		} else {
			parts = append(parts, fmt.Sprintf("The base branch was watched for only %s, so this may be older than the change.",
				spent(base.Watched)))
		}
	case shared:
		if slices.Contains(base.Published, k.service) {
			parts = append(parts, "The base branch did this too, but it ran the same published image, so nobody can say whether "+
				"this is older than the change. If the image is not made here, set external: true under its build.")
			break
		}
		parts = append(parts, "The base branch did this too, but it ran with the settings of this change, and "+
			cut(base.Settings, 150)+". So nobody can say whether this is older than the change.")
	case unsure:
		if base.DroveLess != "" {
			parts = append(parts, "The base branch was not put through the same steps, because "+cut(base.DroveLess, 150)+
				", so this may be older than the change.")
			break
		}
		parts = append(parts, "A log of the base branch could not be read, so this may be older than the change.")
	case unnamed:
		if k.rule == RuleOutOfMemory {
			parts = append(parts, "On the base branch it was killed with the same exit code and no reason was given, "+
				"so this may be older than the change.")
			break
		}
		parts = append(parts, "On the base branch it ran out of memory and ended with the same exit code, "+
			"so this may be older than the change.")
	case alone:
		parts = append(parts, "The base branch was not driven through that part of the run in the same way, so nobody "+
			"can say whether this is older than the change.")
	}
	if loaded && k.verdict != old && k.verdict != shared {
		parts = append(parts, "Load was running at the time, and the base branch gets none.")
	}
	if k.rule != RuleLogged && k.rule != RuleOutOfMemory && slices.ContainsFunc(events, func(e Event) bool { return e.Unexplained }) {
		parts = append(parts, "The last lines of its log could not be read, so the reason can be missing here.")
	}
	if i := slices.IndexFunc(events, func(e Event) bool { return e.Withheld != "" }); i >= 0 {
		parts = append(parts, "What it wrote is not shown, because "+events[i].Withheld+".")
	}
	return strings.Join(parts, " ")
}

// wrote is what the service said about it. It can hold a row of the database, so it
// is no part of the detail and stays on the machine of the run.
func wrote(events []Event) string {
	var lines []string
	if len(events) == 1 {
		lines = events[0].Lines
	} else {
		for _, e := range events[:min(3, len(events))] {
			if len(e.Lines) > 0 {
				lines = append(lines, e.Lines[0])
			}
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return "It wrote: " + quote(lines)
}

// quote keeps a few short lines. A report cuts a detail at 500 characters, so
// the lines share what is left.
func quote(lines []string) string {
	const most = 4
	if len(lines) > most {
		// The first is the crash itself when there is one, and the last are the
		// newest.
		lines = append([]string{lines[0]}, lines[len(lines)-most+1:]...)
	}
	short := make([]string, 0, len(lines))
	for _, l := range lines {
		short = append(short, cut(strings.TrimSpace(l), 240/len(lines)))
	}
	return strings.Join(short, " / ")
}

func spent(d time.Duration) string {
	if d < time.Second {
		return "less than a second"
	}
	return d.Round(time.Second).String()
}

var fixes = map[string]string{
	RuleCrashed:     "Read what it wrote, and handle that failure so that the service keeps running.",
	RuleOutOfMemory: "Find what the change keeps in memory, or give the service more under resources.memory.",
	RuleStopped:     "Find out why it finished. A web service or a worker is meant to run until it is stopped.",
	RuleNotChecked:  "Read the reason. To record that this is accepted, set policy.unevaluated to warn.",
	RuleLogged:      "Find the request or the job behind this line and handle the failure there.",
}

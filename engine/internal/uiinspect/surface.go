package uiinspect

import "strings"

// Join makes one report of several inspections. The first that came back carries the
// others, so a project with one web service has the report it always had. It answers
// nil when none came back.
func Join(reps []*Report) *Report {
	var first *Report
	for _, r := range reps {
		switch {
		case r == nil:
		case first == nil:
			first = r
		default:
			first.Also = append(first.Also, r)
		}
	}
	return first
}

// AskedBefore is every host the environments of the target branch asked for and no
// rule mentions.
func (r *Report) AskedBefore() []string {
	if r == nil {
		return nil
	}
	out := append([]string{}, r.RefusedBefore...)
	for _, other := range r.Also {
		out = append(out, other.AskedBefore()...)
	}
	return out
}

// Leftover is one thing that a teardown did not remove, as a line of a report. Unproven
// is as in provider.PendingResource.
type Leftover struct {
	Line     string
	Unproven bool
}

// Remains is what the environments of the target branch did not remove.
func (r *Report) Remains() []Leftover {
	if r == nil {
		return nil
	}
	out := append([]Leftover{}, r.Leftover...)
	for _, other := range r.Also {
		out = append(out, other.Remains()...)
	}
	return out
}

// NotChecked is everything the inspections say they could not look at.
func (r *Report) NotChecked() []string {
	if r == nil {
		return nil
	}
	out := append([]string{}, r.NotOpened...)
	for _, m := range r.Missing {
		out = append(out, r.said(m))
	}
	for _, other := range r.Also {
		out = append(out, other.NotChecked()...)
	}
	return out
}

// stillLoading opens the sentence the runner writes for a check of how a page looks that
// was not made, because the page never had what it shows.
const stillLoading = "Still loading after 30 seconds, so not measured: "

// StillLoading is what was not measured for that reason, one line for each service. The
// checks of longer and larger text only give advice, so the line is a limit of the run and
// not an answer that is missing. Faint text in the dark colours can stop a merge where the
// project says so, and is named the same way.
func StillLoading(r *Report) []string {
	if r == nil {
		return nil
	}
	var names []string
	for _, m := range r.Missing {
		if name, ok := strings.CutPrefix(m, stillLoading); ok {
			names = append(names, strings.TrimSuffix(name, "."))
		}
	}
	var out []string
	if len(names) > 0 {
		service := "Interface"
		if r.Service != "" {
			service += " of " + r.Service
		}
		out = append(out, service+": s"+stillLoading[1:]+strings.Join(names, ", ")+".")
	}
	for _, other := range r.Also {
		out = append(out, StillLoading(other)...)
	}
	return out
}

// said puts the service in front of a sentence about it, when it is not the first one.
func (r *Report) said(sentence string) string {
	if r.Service == "" {
		return sentence
	}
	return r.Service + ": " + sentence
}

// TitleIn is the title of a finding in a web service. The report and the history of
// its checks both use it, because the title is how one finds the other.
func TitleIn(service, title string) string {
	if service == "" {
		return title
	}
	return title + " in " + service
}

// NotInspected opens the sentence that says why an inspection failed. got is what came
// back all the same, from another web service.
func NotInspected(got *Report) string {
	if got == nil {
		return "the interface was not inspected: "
	}
	return "part of the interface was not inspected: "
}

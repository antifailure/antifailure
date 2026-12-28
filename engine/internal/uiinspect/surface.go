package uiinspect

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

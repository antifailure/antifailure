package uiinspect

import (
	"fmt"
	"strings"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The surfaces that are inspected without being asked to be. The names are the
// runner's, which picks what to do by them.
const (
	SurfaceWeb      = "web"
	SurfaceTerminal = "terminal"
)

// Join makes one report of the inspections of a project's surfaces. The first
// that came back carries the others, so a project with one surface has the
// report it always had. It answers nil when none came back.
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
	out := append([]string{}, r.Missing...)
	for _, other := range r.Also {
		out = append(out, other.Missing...)
	}
	return out
}

// terminalSummary is the inspection of the command line programs in one line.
// It names what was left alone on purpose, because a person who reads that a
// program was tried in fifty ways has to know which command was not.
func terminalSummary(r *Report, cfg *schema.UI) string {
	if r.Verdict == "skipped" || r.Verdict == "blocked" {
		return "Command line: " + r.Detail
	}
	s := fmt.Sprintf("Command line: %d screens and commands, used in %d ways.", r.Map.States, r.Map.Transitions)
	if n := len(r.Map.Refused); n > 0 {
		s += fmt.Sprintf(" Left alone on purpose: %s.", strings.Join(first(r.Map.Refused, 3), "; "))
	}
	if cfg != nil {
		if _, known := Ignored(r.Findings, cfg.Ignore); len(known) > 0 {
			s += fmt.Sprintf(" %d accepted by the manifest.", len(known))
		}
	}
	return s
}

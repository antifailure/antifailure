package report

import "strings"

// The three answers to "may this change merge".
const (
	MayMergeYes = "yes"
	MayMergeNo  = "no"
	// MayMergeUnknown is a run with a check that has no answer. It is not a yes.
	MayMergeUnknown = "could_not_tell"
)

// NothingNeeded begins the Skipped of a run whose change needs no check. It is not
// a pass, and it is not a run that was stopped either, so Answer says it apart.
const NothingNeeded = "Nothing needed checking."

// OnlyYourChecks begins the Skipped of a run whose change needs only the project's
// own commands under checks, and they passed. The application was not checked, so it
// is not a pass either. When one of them failed, Skipped is empty.
const OnlyYourChecks = "Only your checks were needed."

// The kinds of gap, for a caller that has its own words for each.
const (
	GapSkipped     = string(gapSkipped)
	GapStopped     = string(gapStopped)
	GapUnfinished  = string(gapUnfinished)
	GapNotCompared = string(gapNotCompared)
	GapNeverRan    = string(gapNeverRan)
	GapNoWorkflow  = string(gapNoWorkflow)
	GapWorkflow    = string(gapWorkflow)
	GapFlaky       = string(gapFlaky)
	GapCheck       = string(gapCheck)
	GapInvariant   = string(gapInvariant)
	GapLoad        = string(gapLoad)
	GapExploration = string(gapExploration)
	GapMasking     = string(gapMasking)
	GapChaos       = string(gapChaos)
	GapFault       = string(gapFault)
	GapFinding     = string(gapFinding)
	GapNote        = string(gapNote)
	GapOldRunner   = string(gapOldRunner)
)

// Answer is the opening of the pull request comment as data, for a caller that
// does not render the comment.
//
// MayMerge, Says and Because are fixed words and counts. They quote nothing from
// the change, the application or an error, so a caller may show them as they are.
type Answer struct {
	// MayMerge is MayMergeYes, MayMergeNo or MayMergeUnknown.
	MayMerge string
	// Says is the same answer in the words the comment uses.
	Says string
	// Because is the sentence under it.
	Because string
	// Gaps are the checks that were meant to run and have no answer. A normal
	// limit, which a healthy run has too, is not one of them.
	Gaps []Gap
}

// Gap is one check, or one sort of check, with no answer.
type Gap struct {
	// Kind is one of the Gap constants.
	Kind string
	// Says is a fixed sentence for the kind.
	Says  string
	Count int
	// Name and Reason are exactly as the run carries them, not escaped and not
	// cut. The change, the application or a database can choose every word. So a
	// caller redacts first, then cuts, then escapes. A terminal may print Reason.
	// Nothing that a model reads may carry it.
	Name   string
	Reason string
}

// gapSays names each kind of gap that keeps a run from saying ready to merge.
var gapSays = map[gapKind]string{
	gapSkipped:     "Nothing was checked.",
	gapStopped:     "The app copy did not start, so nothing that needs your app was checked.",
	gapUnfinished:  "A check did not finish.",
	gapNotCompared: ComparisonNotMade + ".",
	gapNeverRan:    "A task in antifailure.yaml never ran.",
	gapNoWorkflow:  "No task ran, because antifailure.yaml has none.",
	gapWorkflow:    "A task did not reach an answer.",
	gapFlaky:       "A task did not pass every time it was tried.",
	gapCheck:       "A command under checks could not be run.",
	gapInvariant:   "A data rule could not be checked.",
	gapLoad:        "Load was not measured.",
	gapExploration: "The exploration did not finish.",
	gapMasking:     "Nobody checked the database copy for personal data.",
	gapChaos:       "No fault was injected.",
	gapFault:       "A fault did not finish.",
	gapFinding:     "A finding says that something could not be checked.",
	gapNote:        "Another check did not run.",
	gapOldRunner:   "The browser runner is not the one of this af.",
}

// Answer reads the same readiness the comment prints, so the two cannot
// disagree about one run.
func (r Run) Answer() Answer {
	said := r.readiness()
	out := Answer{MayMerge: MayMergeUnknown, Says: string(said)}
	switch said {
	case ready:
		out.MayMerge, out.Because = MayMergeYes, r.because(said)
	case notReady:
		out.MayMerge, out.Because = MayMergeNo, r.because(said)
	case couldNotTell:
		out.Because = "Some checks have no answer. This is not a pass."
		switch {
		case strings.HasPrefix(r.Skipped, NothingNeeded):
			out.Because = "Nothing in this change can reach your app, so nothing was checked. This is not a pass."
		case strings.HasPrefix(r.Skipped, OnlyYourChecks):
			out.Because = "Only the project's own checks ran, because nothing in this change can reach your app. Your app was not checked, so this is not a pass."
		case r.Skipped != "":
			out.Because = "Nothing was checked. This is not a pass."
		case r.Stopped != "":
			out.Because = "The app copy did not start. This is not a pass."
		}
	}
	for _, g := range r.gaps() {
		if g.expected() {
			continue
		}
		about := g.about
		if len(about) == 0 {
			about = []subject{{}}
		}
		for _, s := range about {
			n := 1
			if len(about) == 1 {
				n = max(g.n, 1)
			}
			says := g.says
			if says == "" {
				says = gapSays[g.kind]
			}
			out.Gaps = append(out.Gaps, Gap{
				Kind: string(g.kind), Says: says, Count: n, Name: s.name, Reason: s.reason,
			})
		}
	}
	return out
}

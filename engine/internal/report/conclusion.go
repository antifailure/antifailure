package report

// Conclusion is the engine's own answer about a run, for whoever publishes it.
//
// The control plane counts the results in the report to decide its check on the
// pull request. It counted fewer of them than readiness reads, so its check could
// be green under a comment that said "Could not tell". It now takes the stricter
// of its own count and this answer.
type Conclusion struct {
	EvidenceSource string `json:"evidenceSource,omitempty"`

	// Answer is ready, could_not_tell or not_ready, and never disagrees with the
	// first line of the comment.
	Answer string `json:"answer"`
	// GapsAccepted is true when the answer is could_not_tell, and everything
	// without an answer is a check or an invariant that policy.unevaluated lets
	// through. The project chose that, so its check need not hold the merge.
	GapsAccepted bool `json:"gaps_accepted,omitempty"`
	// CheckFailed and Unevaluated are the levels the policy gave the two results
	// that leave no finding behind when the project ignores them. Empty when the
	// run was answered before a manifest was read.
	CheckFailed Level `json:"check_failed,omitempty"`
	Unevaluated Level `json:"unevaluated,omitempty"`
}

var answers = map[readiness]string{
	ready:        "ready",
	couldNotTell: "could_not_tell",
	notReady:     "not_ready",
}

// Conclude reads the finished run, so it is called after the last finding.
func (r Run) Conclude(p Policy) *Conclusion {
	answer := r.readiness()
	return &Conclusion{
		EvidenceSource: r.EvidenceSource(),
		Answer:         answers[answer],
		GapsAccepted:   answer == couldNotTell && accepted(p.Unevaluated) && r.onlyUnevaluated(),
		CheckFailed:    p.CheckFailed,
		Unevaluated:    p.Unevaluated,
	}
}

func accepted(l Level) bool { return l == LevelWarn || l == LevelIgnore }

// onlyUnevaluated reports that every gap which is not a normal limit is one that
// policy.unevaluated is about: a check that could not start, an invariant that
// could not be asked, and the finding that counts them.
func (r Run) onlyUnevaluated() bool {
	for _, g := range r.openGaps() {
		switch {
		case g.expected(), g.kind == gapCheck, g.kind == gapInvariant:
		case g.kind == gapFinding && g.finding.Rule == "unevaluated":
		default:
			return false
		}
	}
	return true
}

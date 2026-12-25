package report

import "fmt"

// CauseControlNotUsable is the runner's reason for a workflow that met a control it has no
// way to use, such as a browser dialog. Spelled as runner/src/verdict.ts spells it.
const CauseControlNotUsable = "control-not-usable"

// blockedCause is what the report says of a workflow that policy.unevaluated judges.
type blockedCause struct{ title, detail, fix string }

// blockedCauses are the causes that policy.unevaluated judges.
//
// Such a workflow is blocked and not failed, because nobody saw the application do wrong. A
// blocked workflow does not fail a build by itself, though, and for these that would be a
// way around the check: any page can ask a question the runner answers with no. So nobody
// having looked is judged the way it is for an invariant and a check that could not run.
//
// The words here point to the workflow's row and quote nothing from it, because the row
// holds the page's own text.
var blockedCauses = map[string]blockedCause{
	CauseControlNotUsable: {
		title:  "A workflow did not finish, because the runner could not use a control on the page.",
		detail: "stopped at a control the runner has no way to use",
		fix:    "Change the workflow so that it does not need that control.",
	},
}

// otherCauses are the ones that keep the rule they had: beside a workflow that reached a
// verdict they do not fail a build. Listed, so that a new cause has to be put on one side
// or the other.
var otherCauses = map[string]bool{
	"succeeded": true, "explored": true, "expectation-not-met": true, "application-error": true,
	"runner-failure": true, "environment-incomplete": true, "budget-exhausted": true,
	"synthesized-response": true, "synthesized-response-unchecked": true, "page-unreadable": true,
}

// JudgedByUnevaluated says whether policy.unevaluated decides what a workflow that was
// blocked for this cause means for the build, and whether the cause is known at all.
func JudgedByUnevaluated(cause string) (judged, known bool) {
	_, judged = blockedCauses[cause]
	return judged, judged || otherCauses[cause]
}

// BlockedWorkflowFinding is every blocked workflow that policy.unevaluated judges. Nil when
// that is ignore or there is no such workflow.
func BlockedWorkflowFinding(r Run, p Policy) *Finding {
	if p.Unevaluated == LevelIgnore {
		return nil
	}
	var first Workflow
	count := 0
	for _, w := range r.Workflows {
		if judged, _ := JudgedByUnevaluated(w.Cause); judged && w.Verdict == VerdictBlocked {
			if count == 0 {
				first = w
			}
			count++
		}
	}
	if count == 0 {
		return nil
	}
	c := blockedCauses[first.Cause]
	more := ""
	if count > 1 {
		more = fmt.Sprintf(" %s in all could not be carried through.", plural(count, "workflow", "workflows"))
	}
	return &Finding{
		Rule: "unevaluated", Level: p.Unevaluated,
		Count: count, Where: first.Name, Title: c.title,
		Detail: "It " + c.detail + ", so it says nothing about the application. The row of the workflow says where." + more,
		Fix:    c.fix + " To record that unchecked work is accepted, set policy.unevaluated to warn.",
	}
}

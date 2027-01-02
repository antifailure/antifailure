package cli

import (
	"cmp"
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// queryCheck compares how often the application asked its database with the base
// twin of the same run.
//
// Before it, af ci asked for a file somebody had saved on the base branch, and
// nobody had. The version before the change was already running beside this one.
type queryCheck struct {
	// wantsBase is that this change can alter the application, so the version before
	// it is worth a second copy whoever reads it.
	wantsBase bool
	// compares is that the counts are to be compared here. A file somebody passed
	// wins, and a project can turn the comparison off.
	compares bool
	// noBase is why the base is not wanted.
	noBase string
	work   insights.Work
	err    error
}

// sharedSettings says what a comparison of two versions with the same settings
// cannot see, when the settings are part of the change.
const sharedSettings = "both versions ran with the settings of this change, so the query counts do not show what a " +
	"new setting adds: "

func newQueryCheck(
	ctx context.Context, o changeReader, opts env.ChangeOptions, m *schema.Manifest, gate report.Policy, file string,
) queryCheck {
	cfg := insights.Configure(m.Insights)
	q := queryCheck{compares: file == "" && m.HasPostgres() && cfg.Enabled && cfg.QueryRegression &&
		gate.QueryRegression != report.LevelIgnore}
	profile, err := o.Change(ctx, opts)
	switch {
	case err != nil:
		// The security router says why.
		q.noBase = "Nobody could read what this change touches."
	case !mayAlterApp(profile):
		q.noBase = "This change does not touch the code, the settings or the database of the app."
	default:
		q.wantsBase = true
	}
	return q
}

// mayAlterApp reports whether a change can alter what the application does. A
// change that nobody could classify can.
func mayAlterApp(p *change.Profile) bool {
	if p.Everything {
		return true
	}
	touched := map[change.Surface]bool{}
	for _, f := range p.Facts {
		// Every file under the path of a service is part of it, its README as well.
		// What the file is stands in another fact.
		if f.Surface == change.SurfaceAsset && change.IsTemplate(f.Path) {
			return true
		}
		if f.Surface != change.SurfaceService {
			touched[f.Surface] = true
		}
	}
	return reachesServices(touched)
}

// count runs the workflows, and counts what they ask when that is compared.
func (q *queryCheck) count(ctx context.Context, o copyTarget, drive func()) {
	if !q.compares || !q.wantsBase {
		drive()
		return
	}
	q.work, q.err = o.CountQueries(ctx, drive)
}

// findings is what this change asks more often than the base did. When the two
// cannot be compared, it is a note that says why, and never a pass.
func (q *queryCheck) findings(
	ctx context.Context, o copyTarget, run *report.Run, m *schema.Manifest, gate report.Policy, held *heldBaseline, test *env.TestReport,
	load bool, clean func(string) string,
) []report.Finding {
	if !q.compares {
		return nil
	}
	// Query counts cover only the time spent running tasks.
	if declaredWorkflows(m) == 0 && test != nil && len(test.Results) == 0 && held.twin != nil && len(held.twin.Workflows) == 0 {
		return nil
	}
	if why := q.notComparable(run, m, held, test, load); why != "" {
		run.Notes = append(run.Notes, noQueryBaseline+clean(why))
		return nil
	}
	if held.twin.Settings != "" {
		run.Notes = append(run.Notes, sharedSettings+clean(held.twin.Settings))
	}
	factor := insights.Configure(m.Insights).RegressionFactor
	diff := q.work.MoreThan(held.twin.Queries, factor)
	if len(diff.Busier)+len(diff.NewQueries) > 0 {
		// Only now, because it takes time: a worker or a timer can have asked these.
		idle, err := o.IdleQueries(ctx)
		if err != nil {
			run.Notes = append(run.Notes, noQueryBaseline+clean(notCounted(err)))
			return nil
		}
		q.work.Idle = idle.Statements
		diff = q.work.MoreThan(held.twin.Queries, factor)
	}
	clear, rest := diff.Clear()
	asked, _ := migrationFindings(insights.Full{Regression: &clear}, gate)
	for i := range asked {
		asked[i].Ask = true
	}
	found, _ := migrationFindings(insights.Full{Regression: &rest}, gate)
	found = append(asked, found...)
	for i := range found {
		found[i].Fix = "Both versions ran the same tasks on the same data. If a query runs more often, look for a loop in " +
			"this change that asks the database once for each row, and ask once for all of them. A job on a timer can also have " +
			"run more often here. If a query reads more, look at its condition and its index: EXPLAIN says whether the index is used."
	}
	return found
}

// notComparable says why the two counts say nothing about the change, or nothing.
//
// Each reason is one that made two runs of the same code count differently. A
// false alarm on a change that did nothing is worse than no answer.
func (q *queryCheck) notComparable(
	run *report.Run, m *schema.Manifest, held *heldBaseline, test *env.TestReport, load bool,
) string {
	switch {
	case q.noBase != "":
		return q.noBase
	case errors.Is(held.err, env.ErrBaselineSameCommit):
		return "This change and the base branch are the same commit."
	case held.failed() != nil:
		return "The version before this change could not be measured. Run af ci on your own computer to see why."
	case held.skipped != "":
		return "The version before this change was not measured: " + held.skipped + "."
	case held.twin == nil:
		return "The version before this change was not measured."
	case held.twin.SameCode != "":
		return "The comparison would say nothing, because " + held.twin.SameCode + "."
	case load:
		return "Load ran beside the tasks here, and not on the base branch."
	case run.Exploration != nil && len(run.Exploration.Declared) > 0:
		// The goals are followed by a model. What it leaves in the data decides how
		// many rows the workflows find afterwards.
		return "The exploration does not take the same way twice, so the two copies did not hold the same data."
	}
	if missed := changeMissed(run, m); len(missed) > 0 {
		return "The two versions were not put through the same steps: " + strings.Join(missed, "; ") + "."
	}
	if test == nil {
		return "The tasks did not run on this change."
	}
	if len(test.Journeys) > 0 {
		return "Only this change tried alternative views, so the two versions did not run the same requests."
	}
	if other := drivenApart(test.Results, held.twin.Workflows); other != "" {
		return "The two versions were not put through the same steps: " + other + "."
	}
	for _, err := range []error{q.err, held.twin.QueriesErr} {
		if err != nil {
			return notCounted(err)
		}
	}
	if len(q.work.Statements)+len(held.twin.Queries.Statements) == 0 {
		return "The database recorded no query while the tasks ran."
	}
	return ""
}

func notCounted(err error) string {
	return "The queries could not be counted: " + strings.TrimRight(err.Error(), ". \n") + "."
}

// drivenApart names a workflow that did not do the same on both sides, or nothing.
//
// The crash report accepts a workflow that was tried again, because it went
// through the same steps. Here each try counts, and nobody recorded which one
// asked what.
func drivenApart(change, base []env.WorkflowResult) string {
	inOrder := func(in []env.WorkflowResult) []env.WorkflowResult {
		return slices.SortedStableFunc(slices.Values(in), func(a, b env.WorkflowResult) int {
			return cmp.Or(strings.Compare(a.Workflow, b.Workflow), strings.Compare(a.Personality, b.Personality))
		})
	}
	change, base = inOrder(change), inOrder(base)
	if len(change) != len(base) {
		return "one of them ran more tasks"
	}
	once := func(w env.WorkflowResult) bool {
		return w.Outcome.Verdict == report.VerdictPass && !driveOf(w.Outcome.Verdict, w.Evidence.Trace).retried()
	}
	for i, c := range change {
		b := base[i]
		switch {
		case c.Workflow != b.Workflow:
			return "task " + c.Workflow + " did not run on the base branch"
		case !once(c):
			return "task " + c.Workflow + " did not pass at the first try on this change"
		case !once(b):
			return "task " + c.Workflow + " did not pass at the first try on the base branch"
		case c.Personality != b.Personality || !slices.Equal(actionsOf(c), actionsOf(b)):
			return "task " + c.Workflow + " took other steps on the base branch"
		}
	}
	return ""
}

var originOfCopy = regexp.MustCompile(`https?://[^/\s]+`)

// actionsOf is what was done in a workflow, without the reason a model gave for
// each step and without the address of the copy.
func actionsOf(w env.WorkflowResult) []string {
	out := make([]string, 0, len(w.Steps))
	for _, s := range w.Steps {
		action, _, _ := strings.Cut(s, ": ")
		out = append(out, originOfCopy.ReplaceAllString(action, ""))
	}
	return out
}

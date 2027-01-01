package env

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/antifailure/antifailure/engine/internal/invariant"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The two policy keys, which are also the rules the findings carry.
const (
	// RuleMustHappen is something the run was meant to do and never did.
	RuleMustHappen = "must_happen"
	// RuleInvariantHealed is a rule that was broken for a while and then held.
	RuleInvariantHealed = "invariant_healed"
)

// HealedBreak is a break that was over when the workflows had finished.
type HealedBreak struct {
	From  time.Time `json:"from"`
	Until time.Time `json:"until"`
	// Rows is how many rows were broken and then not.
	Rows int `json:"rows"`
	// FromStart is true when it was already broken as the workflows started.
	FromStart bool `json:"fromStart,omitempty"`
	// Unconfirmed is true when it could not be asked after the workflows.
	Unconfirmed bool       `json:"unconfirmed,omitempty"`
	Columns     []string   `json:"columns,omitempty"`
	Evidence    [][]string `json:"evidence,omitempty"`
}

// Text says when it was broken and for how long, for a person to read.
func (h HealedBreak) Text() string {
	s := fmt.Sprintf("broken from %s to %s UTC (%s) while the workflows ran",
		h.From.UTC().Format("15:04:05"), h.Until.UTC().Format("15:04:05"), invariant.Lasted(h.Until.Sub(h.From)))
	if h.Unconfirmed {
		s += ", and could not be asked after them"
	} else {
		s += ", and holds now"
	}
	if h.FromStart {
		s += "; it was already broken when the workflows started"
	}
	return s
}

// MustHappenResult is one must_happen statement's outcome.
//
// It is kept apart from InvariantResult on purpose. Everything that reads an
// invariant, the control plane included, takes "not held" for broken data, and
// a run that never refunded an order has not broken anything.
type MustHappenResult struct {
	Evidence    invariant.WriteEvidence `json:"-"`
	Name        string                  `json:"name"`
	Description string                  `json:"description,omitempty"`
	// Happened is true when a row was seen that was not there before the
	// workflows, and At is when it was first seen.
	Happened bool       `json:"happened"`
	At       *time.Time `json:"at,omitempty"`
	Columns  []string   `json:"columns,omitempty"`
	Rows     [][]string `json:"rows,omitempty"`
	// WasThere is how many rows the statement returned before the workflows.
	WasThere int64 `json:"wasThere,omitempty"`
	// Error is why it could not be asked, and NotJudged why it was not asked.
	Error     string `json:"error,omitempty"`
	NotJudged string `json:"notJudged,omitempty"`
}

// Never reports that it was asked and the run did not do it.
func (r MustHappenResult) Never() bool { return !r.Happened && r.Error == "" && r.NotJudged == "" }

// InvariantsBefore is what the must_happen statements returned before the
// workflows started, for a later Test to compare with.
type InvariantsBefore struct{ expected []invariant.Expected }

// AskBeforeWorkflows asks the must_happen statements what is there already.
//
// Test does this by itself. af ci calls it first when load runs beside the
// workflows, so that the asking is over before anything is measured.
func (o *Orchestrator) AskBeforeWorkflows(ctx context.Context) *InvariantsBefore {
	return o.expectBefore(ctx, invariant.MustHappen(o.opts.Manifest.Invariants))
}

func InFeature(name, feature string) bool {
	return name == feature || strings.HasPrefix(name, feature+"-")
}

func (o *Orchestrator) expectBefore(ctx context.Context, invs []schema.Invariant) *InvariantsBefore {
	if len(invs) == 0 {
		return &InvariantsBefore{}
	}
	connect, done, err := o.invariantConnector(ctx)
	if err != nil {
		connect, done = unreachable(err), func() {}
	}
	defer done()
	return &InvariantsBefore{expected: invariant.Expect(ctx, connect, invs, o.askOptions())}
}

// askOptions carries this run's redactor to where the database is read.
func (o *Orchestrator) askOptions() invariant.Options {
	return invariant.Options{Redact: redactWith(o.opts.Redactor)}
}

// redactWith keeps a missing redactor a plain nil, which reads no value.
func redactWith(red *redact.Redactor) invariant.Redactor {
	if red == nil {
		return nil
	}
	return red
}

// errorText is an error for the person at the terminal. Postgres quotes values
// in its messages, so it is read the way a value is, and it goes nowhere else.
func errorText(err error, red *redact.Redactor) string {
	if err == nil {
		return ""
	}
	if red == nil {
		return "it could not be asked"
	}
	return invariant.Quote(err.Error(), 500, redactWith(red))
}

func unreachable(err error) invariant.Connector {
	return func(context.Context) (invariant.Conn, func(), error) { return nil, nil, err }
}

// invariantConnector opens connections to the environment's own database for
// the statements a manifest declares. done ends the session behind them.
func (o *Orchestrator) invariantConnector(ctx context.Context) (invariant.Connector, func(), error) {
	if o.connectInvariants != nil {
		return o.connectInvariants, func() {}, nil
	}
	s, err := o.openReading(ctx)
	if err != nil {
		return nil, nil, err
	}
	return func(c context.Context) (invariant.Conn, func(), error) {
		conn, err := connectSession(c, o, s)
		if err != nil {
			return nil, nil, err
		}
		uncount(c, conn)
		return conn, func() { closeQuietly(ctx, conn) }, nil
	}, s.close, nil
}

func closeQuietly(ctx context.Context, conn *pgx.Conn) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	_ = conn.Close(ctx)
}

// uncount keeps this connection out of the database's own statistics. Asked
// a few times a second, a rule becomes the busiest statement on the server and its
// table the most scanned one, and the report would blame the project for both.
// Only a superuser may set these, which the engine is on a database it made.
// Elsewhere the readers leave our statements out by invariant.StatementMark.
func uncount(ctx context.Context, conn *pgx.Conn) {
	var super string
	if err := conn.QueryRow(ctx, "SELECT current_setting('is_superuser')").Scan(&super); err != nil || super != "on" {
		return
	}
	_, _ = conn.Exec(ctx, "SET track_counts = off")
	_, _ = conn.Exec(ctx, "SET pg_stat_statements.track = 'none'")
}

// invariantWatch asks the manifest's invariants while the workflows run.
type invariantWatch struct {
	o     *Orchestrator
	watch *invariant.Watch
	done  func()
	// narrowed is set when only some workflows run, so what they were not
	// asked to do is not a finding.
	recordWrites bool
	narrowed     bool
	feature      string
	expected     []invariant.Expected
	err          error
}

// watchInvariants starts the asking. Nil when the manifest declares nothing to
// ask. A watch that cannot be opened is no reason to stop the workflows: the
// statements are asked after them all the same, and a note says what was lost.
func (o *Orchestrator) watchInvariants(ctx context.Context, opts TestOptions) *invariantWatch {
	all := o.opts.Manifest.Invariants
	if len(all) == 0 {
		return nil
	}
	w := &invariantWatch{o: o, recordWrites: opts.Decisions != nil, narrowed: len(opts.Only) > 0 && opts.Feature == "" && opts.Decisions == nil, feature: opts.Feature}
	if !w.narrowed {
		before := opts.Before
		if before == nil {
			must := invariant.MustHappen(all)
			if opts.Feature != "" {
				must = slices.DeleteFunc(must, func(i schema.Invariant) bool { return !InFeature(i.Name, opts.Feature) })
			}
			before = o.expectBefore(ctx, must)
		}
		w.expected = before.expected
	}
	connect, done, err := o.invariantConnector(ctx)
	if err != nil {
		w.err = err
		return w
	}
	w.done = done
	w.watch = invariant.StartWatch(ctx, connect, invariant.Rules(all), w.expected,
		invariant.WatchOptions{Loaded: opts.LoadRunning, Redact: redactWith(o.opts.Redactor)})
	return w
}

// stop ends the asking and returns what was seen. Safe on a nil watch, and to
// call again, so that a run which fails half way can defer it.
func (w *invariantWatch) stop() invariant.Watched {
	if w == nil {
		return invariant.Watched{}
	}
	if w.watch == nil {
		return invariant.Watched{Expected: w.expected}
	}
	seen := w.watch.Stop()
	if w.done != nil {
		w.done()
		w.done = nil
	}
	return seen
}

// askAfterWorkflows asks everything once more and joins it with what the watch
// saw. This is the only part of a run that looks at the data.
func (o *Orchestrator) askAfterWorkflows(ctx context.Context, r *TestReport, w *invariantWatch) {
	o.askFinal(ctx, r, w, nil)
}

// A discovery baseline measures new writes but has no continuous samples.
func (o *Orchestrator) askFinal(ctx context.Context, r *TestReport, w *invariantWatch, baseline *InvariantsBefore) {
	seen := w.stop()
	finalAt := time.Now()
	summary, err := o.askRules(ctx)
	if err != nil {
		// Each one is reported as not asked. The workflows have their own
		// answer, and it is not thrown away for this.
		summary, err = invariant.Summary{}, errors.New(o.hide(err.Error()))
		for _, inv := range invariant.Rules(o.opts.Manifest.Invariants) {
			summary.Results = append(summary.Results, invariant.Result{Name: inv.Name, Description: inv.Description, Err: err})
		}
	}
	// With no workflows there was nothing to watch, and the answer now is the
	// whole answer, for a rule with always as well.
	if w != nil {
		for i, inv := range invariant.Rules(o.opts.Manifest.Invariants) {
			summary.Results[i] = invariant.Combine(summary.Results[i], finalAt, seen.Rule(inv.Name), inv.Always)
		}
	}
	r.Invariants = InvariantResults(summary, o.opts.Redactor)

	must := invariant.MustHappen(o.opts.Manifest.Invariants)
	if w != nil && w.feature != "" {
		must = slices.DeleteFunc(must, func(i schema.Invariant) bool { return !InFeature(i.Name, w.feature) })
	}
	switch {
	case len(must) == 0:
	case w != nil && w.narrowed:
		for _, inv := range must {
			r.MustHappen = append(r.MustHappen, MustHappenResult{
				Name: inv.Name, Description: inv.Description,
				NotJudged: "only some workflows ran",
			})
		}
	default:
		expected := seen.Expected
		if baseline != nil {
			expected = baseline.expected
		} else if w == nil {
			expected = invariant.ExpectAnyRow(must)
		}
		connect, done, err := o.invariantConnector(ctx)
		if err != nil {
			connect, done = unreachable(err), func() {}
		}
		settled := invariant.Settle(ctx, connect, expected, o.askOptions())
		if baseline != nil || (w != nil && w.recordWrites) {
			invariant.ObserveWrites(ctx, connect, settled, o.askOptions())
		}
		r.MustHappen = mustHappenResults(settled, o.opts.Redactor)
		done()
	}

	if w != nil {
		r.Notes = append(r.Notes, watchNotes(seen, w.err, invariant.Rules(o.opts.Manifest.Invariants))...)
	}
	r.InvariantFindings = InvariantFindings(r, report.Configure(o.opts.Manifest.Policy))
}

func mustHappenResults(in []invariant.Expected, red *redact.Redactor) []MustHappenResult {
	out := make([]MustHappenResult, 0, len(in))
	for _, e := range in {
		r := MustHappenResult{
			Evidence: e.Evidence(),
			Name:     e.Invariant.Name, Description: e.Invariant.Description,
			Happened: e.Met, Columns: e.Columns, Rows: e.Rows, WasThere: e.WasThere,
		}
		if e.Met {
			at := e.At.UTC()
			r.At = &at
		}
		r.Error = errorText(e.Err, red)
		out = append(out, r)
	}
	return out
}

// watchNotes says what the asking during the workflows could not cover. A rule
// that was asked afterwards only has not been shown to hold all the time, and
// a report that is silent about it claims more than was looked at.
//
// The reasons are ours. What the database said can quote a row, and a note goes
// to the pull request and to the control plane.
func watchNotes(seen invariant.Watched, err error, rules []schema.Invariant) []string {
	const onlyAfter = "so a break that healed before the workflows ended would not have been seen."
	if err != nil || seen.Unreachable != nil {
		return []string{"the invariants could not be asked while the workflows ran, only after them, because the database " +
			"could not be reached, " + onlyAfter}
	}
	var out []string
	for _, inv := range rules {
		if inv.Timeout != "" {
			continue
		}
		r := seen.Rule(inv.Name)
		switch {
		case r.Unwatched != "":
			out = append(out, fmt.Sprintf("%s was not watched all the time, because %s, %s", inv.Name, r.Unwatched, onlyAfter))
		case inv.Always && r.Slow:
			out = append(out, fmt.Sprintf("the database was slow to answer %s, so it was asked %d times while the workflows ran, "+
				"at most %s apart. A shorter break between two asks would not have been seen.",
				inv.Name, r.Asks, invariant.Lasted(r.LongestGap)))
		}
	}
	return out
}

// InvariantFindings is what the asking found that is not a broken rule: a
// break that healed, and something that never happened.
//
// A finding goes to the pull request, to the control plane and to a model, so
// it holds the rule's name, our own words and a count. The rows and what the
// database said are in Invariants and MustHappen, for the terminal and the
// JSON on this machine.
func InvariantFindings(r *TestReport, p report.Policy) []report.Finding {
	var out []report.Finding
	for _, inv := range r.Invariants {
		if inv.Healed == nil || inv.Violated() || p.InvariantHealed == report.LevelIgnore {
			continue
		}
		title := fmt.Sprintf("Invariant %s was broken for a while and then held again.", inv.Name)
		if inv.Healed.Unconfirmed {
			title = fmt.Sprintf("Invariant %s was broken for a while, and could not be asked again.", inv.Name)
		}
		out = append(out, report.Finding{
			FromPage: true, Rule: RuleInvariantHealed, Level: p.InvariantHealed, Where: inv.Name, Count: inv.Healed.Rows,
			Title:  title,
			Detail: "It was " + inv.Healed.Text() + ". " + report.SeeRows,
			Fix: "If the data may never look like this, make the change in one transaction and add always: true to the invariant. " +
				"If it may for a moment, give the invariant a timeout.",
		})
	}
	if p.MustHappen == report.LevelIgnore {
		return out
	}
	for _, m := range r.MustHappen {
		f := report.Finding{FromPage: true, Rule: RuleMustHappen, Level: p.MustHappen, Where: m.Name, Count: 1}
		switch {
		case m.Error != "":
			f.NotChecked = true
			f.Title = fmt.Sprintf("Whether %s happened in this run is not known.", m.Name)
			f.Detail = "The statement could not be asked. " + report.SeeError
			f.Fix = "Run the statement by hand against this environment."
		case m.Never():
			f.Title = fmt.Sprintf("This run never did it: %s.", m.Name)
			f.Detail = "The statement returned no row during the workflows or after them."
			if m.WasThere > 0 {
				f.Detail = "The statement returned no new row. The only one it returned was there before the workflows started."
				if m.WasThere > 1 {
					f.Detail = fmt.Sprintf("The statement returned no new row. The %d it returned were there before the workflows started.", m.WasThere)
				}
			}
			f.Fix = "Check that a workflow still reaches this. It says that the run did not get there, and not that the change broke anything."
		default:
			continue
		}
		out = append(out, f)
	}
	return out
}

// SharedMustHappen is what everybody but the person at the terminal reads of the
// must_happen statements, as SharedInvariants is of the rules.
func SharedMustHappen(in []MustHappenResult) []MustHappenResult {
	out := slices.Clone(in)
	for i := range out {
		m := &out[i]
		m.Description, m.Columns, m.Rows = "", nil, nil
		if m.Error != "" {
			m.Error = report.SeeError
		}
	}
	return out
}

// InvariantsFailed is the first of the findings above that the project's own
// policy raised to a failure.
func (r TestReport) InvariantsFailed() *report.Finding {
	for i := range r.InvariantFindings {
		if r.InvariantFindings[i].Level == report.LevelFail {
			return &r.InvariantFindings[i]
		}
	}
	return nil
}

// AskMustHappen asks the must_happen statements on their own, for af
// invariants. No run is going on, so there is nothing to compare with, and the
// answer is only whether such a row is there now.
func (o *Orchestrator) AskMustHappen(ctx context.Context) ([]MustHappenResult, error) {
	must := invariant.MustHappen(o.opts.Manifest.Invariants)
	if len(must) == 0 {
		return nil, nil
	}
	for i := range must {
		must[i].Timeout, must[i].Wait = "", ""
	}
	connect, done, err := o.invariantConnector(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	return mustHappenResults(invariant.Settle(ctx, connect, invariant.ExpectAnyRow(must), o.askOptions()), o.opts.Redactor), nil
}

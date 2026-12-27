package env

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/invariant"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// InvariantResult is one invariant's outcome, in the shape the report and the
// JSON output carry.
//
// Error is a string rather than an error because this crosses a JSON boundary.
// It is the filled message, so a reader sees "AF-AGT-011 Invariant sneaky is
// not read only" rather than a wrapped chain nobody asked for.
type InvariantResult struct {
	Name         string     `json:"name"`
	Description  string     `json:"description,omitempty"`
	Held         bool       `json:"held"`
	Columns      []string   `json:"columns,omitempty"`
	WithheldRows int        `json:"withheld_rows,omitempty"`
	Rows         [][]string `json:"rows,omitempty"`
	More         bool       `json:"more,omitempty"`
	Error        string     `json:"error,omitempty"`
	DurationMs   int64      `json:"durationMs"`
	// Attempts, WaitedMs and TimedOut describe a polled invariant, one with a
	// timeout. They are omitted for every other invariant, so a manifest that
	// does not poll serializes exactly as it did before polling existed.
	Attempts int   `json:"attempts,omitempty"`
	WaitedMs int64 `json:"waitedMs,omitempty"`
	TimedOut bool  `json:"timedOut,omitempty"`
	// Note is set on a violation whose last checks could not reach the
	// database. The rows are still the evidence; the note says the check was
	// not read to the end. It also says when a broken rule was first seen.
	Note string `json:"note,omitempty"`
	// Healed is set when the rule was broken during the workflows and held
	// after them. The rule is still Held, unless it says always.
	Healed *HealedBreak `json:"healed,omitempty"`
	// Asked is how many times it was answered during the workflows, and
	// WatchError what the database said when it gave no answer and the verdict
	// did not come from that. It can quote data, so SharedInvariants leaves it out.
	Asked      int    `json:"askedDuringWorkflows,omitempty"`
	WatchError string `json:"watchError,omitempty"`
	// OwnError is true when Error is a sentence of the engine and quotes nothing.
	OwnError bool `json:"-"`
}

// Violated reports whether this invariant was shown to be broken.
func (r InvariantResult) Violated() bool { return r.Error == "" && !r.Held }

// Waited is how long a polled invariant took from its first check to its
// verdict. Zero for an invariant that was not polled.
func (r InvariantResult) Waited() time.Duration {
	return time.Duration(r.WaitedMs) * time.Millisecond
}

// WaitedText is Waited in the form a person reads, the same form the report
// uses, so the terminal and the pull request say the same thing.
func (r InvariantResult) WaitedText() string { return report.FormatWait(r.Waited()) }

// RunInvariants asks every invariant the manifest declares of the
// environment's own database.
//
// Against the environment's database rather than a branch of it, which is the
// opposite of what insights does and is deliberate. A migration rehearsal has
// to run somewhere the migrations have not already been applied, so it needs
// its own branch. An invariant is a question about the data the workflows just
// touched, so a branch would answer a question about different data: the whole
// point is to catch a flow that appeared to succeed while corrupting the rows
// it wrote. Reading them is safe because the transaction is READ ONLY, which
// the database enforces rather than this package promising it.
//
// This is the one function for asking the rules once, whoever asks: af
// invariants, the end of a run, and the check after an injected fault. A
// must_happen statement is not a rule that holds, so it is not among them; see
// AskMustHappen.
func (o *Orchestrator) RunInvariants(ctx context.Context) ([]InvariantResult, error) {
	summary, err := o.askRules(ctx)
	if err != nil {
		return nil, err
	}
	if len(summary.Results) == 0 {
		return nil, nil
	}
	return InvariantResults(summary, o.opts.Redactor), nil
}

// askRules is RunInvariants before the answers are put into words.
func (o *Orchestrator) askRules(ctx context.Context) (invariant.Summary, error) {
	invs := invariant.Rules(o.opts.Manifest.Invariants)
	if len(invs) == 0 {
		return invariant.Summary{}, nil
	}

	// A read of the branch, so no lock. af test takes none either, and an
	// invariant check that waited on af down would hold up the teardown to
	// ask about data that is about to be gone.
	open, done, err := o.invariantConnector(ctx)
	if err != nil {
		return invariant.Summary{}, err
	}
	defer done()

	// The first connection is opened here so an unreachable database is returned
	// as the run's error, as it always was, rather than as every invariant's.
	// Each reconnect after a dropped connection reopens only the database
	// connection; the session, its branch and its credentials are kept.
	first, closeFirst, err := open(ctx)
	if err != nil {
		return invariant.Summary{}, err
	}
	connect := func(c context.Context) (invariant.Conn, func(), error) {
		if conn := first; conn != nil {
			first = nil
			return conn, closeFirst, nil
		}
		return open(c)
	}
	return invariant.RunWith(ctx, connect, invs, o.askOptions()), nil
}

// SharedInvariants applies the report boundary to runner results without
// changing the local evidence or the order of the manifest.
func SharedInvariants(in []InvariantResult) []InvariantResult {
	if in == nil {
		return nil
	}
	out := make([]InvariantResult, len(in))
	for n, r := range in {
		i := (report.Invariant{Name: r.Name, Description: r.Description, Columns: r.Columns, Rows: r.Rows, WithheldRows: r.WithheldRows, Error: r.Error, OwnError: r.OwnError, WatchError: r.WatchError, Note: r.Note, More: r.More}).ForSharing()
		out[n] = InvariantResult{Name: i.Name, Held: r.Held, More: r.More, WithheldRows: i.WithheldRows, Error: i.Error, OwnError: i.OwnError, WatchError: i.WatchError, Note: i.Note, DurationMs: r.DurationMs, Attempts: r.Attempts, WaitedMs: r.WaitedMs, TimedOut: r.TimedOut, Asked: r.Asked}
		if r.Healed != nil {
			h := *r.Healed
			h.Columns, h.Evidence = nil, nil
			out[n].Healed = &h
			if !r.Violated() {
				out[n].Note = report.SeeRows
			}
		}
		if i.WithheldRows > 0 {
			out[n].Note = strings.TrimSpace(i.Note + " " + i.RowSummary())
		}
	}
	return out
}

// InvariantResults carries what the statements said into the shape the report
// and the JSON output read.
//
// Exported and separate from RunInvariants, which needs a live environment,
// so that a suite pointing a real Postgres at a real invariant can drive the
// production translation rather than writing its own beside the assertion. A
// translation written beside the assertion agrees with itself whatever the
// product does, which is the failure engine/internal/cli/saysno_test.go
// exists to keep out of the one report a customer reads.
//
// Held and Err stay apart here, the same as everywhere else: an invariant
// that could not be asked has not found anything.
func InvariantResults(summary invariant.Summary, red *redact.Redactor) []InvariantResult {
	out := make([]InvariantResult, 0, len(summary.Results))
	for _, r := range summary.Results {
		res := InvariantResult{
			Name:        r.Name,
			Description: r.Description,
			Held:        r.Held,
			Columns:     r.Columns,
			Rows:        r.Rows,
			More:        r.More,
			DurationMs:  r.Duration.Milliseconds(),
			Attempts:    r.Attempts,
			WaitedMs:    r.Waited.Milliseconds(),
			TimedOut:    r.TimedOut,
		}
		res.Error, res.Asked, res.WatchError = errorText(r.Err, red), r.Asked, errorText(r.WatchErr, red)
		res.OwnError = errors.As(r.Err, new(invariant.UnwatchedError))
		if r.Note != "" {
			res.Note = red.String(r.Note)
		}
		if h := r.Healed; h != nil {
			res.Healed = &HealedBreak{
				From: h.From, Until: h.Until, Rows: h.Rows, FromStart: h.FromStart, Unconfirmed: h.Unconfirmed,
				Columns: h.Columns, Evidence: h.Evidence,
			}
		}
		out = append(out, res)
	}
	return out
}

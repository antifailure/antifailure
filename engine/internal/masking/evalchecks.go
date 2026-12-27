package masking

import (
	"context"
	"errors"
	"fmt"
)

// applyError is a sentinel error type that wraps an error from running a
// transform (Apply), so that proveChecks can distinguish it from an Evaluate
// error and format the message as "could not be tested: the transform could not
// run on this column's values".
type applyError struct {
	cause error
}

func (e *applyError) Error() string {
	return "transform apply failed: " + e.cause.Error()
}

func (e *applyError) Unwrap() error {
	return e.cause
}

// IsApplyError reports whether err is an applyError (or wraps one).
func IsApplyError(err error) bool {
	var ae *applyError
	return errors.As(err, &ae)
}

// evaluateTransform judges one transform's output against every CHECK on the
// column. It splits checks into single-column checks (len(Columns)==1 and
// Columns[0]==c.Name) and multi-column checks (the rest).
//
//   - Single-column checks: outputs come from sampleOutputsWithInputs(transform,
//     a, inputs, key) and are evaluated via p.Evaluate(ctx, t, c, singleChecks,
//     outputs, wantExample) when there are single checks.
//   - Multi-column checks: when p implements RowwiseProber, call
//     EvaluateRowwise(ctx, t, c, multi, apply) where apply looks the transform up
//     with Lookup and runs t.Apply(key, Column{Schema: a.Table.Schema, Table:
//     a.Table.Name, Name: a.Column.Name, Link: transform}, in) exactly as
//     sampleOutputsWithInputs builds its Column. When p does NOT implement
//     RowwiseProber (the test fakes), keep today's behavior: single Evaluate call
//     with ALL checks and the outputs.
//
// Combine: the first result that is not OK is returned; an error from either is
// returned; both OK returns OK with Total from the single result when there is
// one, else from the row-wise result. If sampleOutputsWithInputs fails, return
// its error as an applyError so callers can distinguish it.
func evaluateTransform(ctx context.Context, p CheckProber, a Assignment, t Table, c ColumnInfo, checks []Check, transform string, inputs []*string, key *Key, wantExample bool) (CheckResult, error) {
	// Nothing constrains the column, so nothing can reject the output.
	if len(checks) == 0 {
		return CheckResult{OK: true, Rejected: 0, Total: 0}, nil
	}

	// Decide up front whether the prober implements RowwiseProber.
	rowwise, ok := p.(RowwiseProber)

	// Split checks into single-column and multi-column.
	var singleChecks []Check
	var multiChecks []Check
	for _, check := range checks {
		if len(check.Columns) == 1 && check.Columns[0] == c.Name {
			singleChecks = append(singleChecks, check)
		} else {
			multiChecks = append(multiChecks, check)
		}
	}

	// If there are no multi checks, or prober doesn't implement RowwiseProber:
	// single Evaluate call with ALL checks and sampled outputs.
	if len(multiChecks) == 0 || !ok {
		outputs, err := sampleOutputsWithInputs(transform, a, inputs, key)
		if err != nil {
			return CheckResult{}, &applyError{cause: err}
		}
		res, err := p.Evaluate(ctx, t, c, checks, outputs, wantExample)
		if err != nil {
			return CheckResult{}, err
		}
		if !res.OK {
			return res, nil
		}
		return CheckResult{OK: true, Rejected: 0, Total: res.Total}, nil
	}

	// Prober implements RowwiseProber and there are multi checks.
	// Single checks go to Evaluate (outputs computed only if there are single checks).
	var singleResult CheckResult
	if len(singleChecks) > 0 {
		outputs, err := sampleOutputsWithInputs(transform, a, inputs, key)
		if err != nil {
			return CheckResult{}, &applyError{cause: err}
		}
		res, err := p.Evaluate(ctx, t, c, singleChecks, outputs, wantExample)
		if err != nil {
			return CheckResult{}, err
		}
		singleResult = res
		if !res.OK {
			return res, nil
		}
	}

	// Multi checks go to EvaluateRowwise.
	apply := func(in *string) (*string, error) {
		tf, ok := Lookup(transform)
		if !ok {
			return nil, fmt.Errorf("transform %q does not exist", transform)
		}
		col := Column{
			Schema: a.Table.Schema,
			Table:  a.Table.Name,
			Name:   a.Column.Name,
			Link:   transform,

			keepKeys: a.KeepKeys, json: holdsJSON(a.Column),
		}
		return tf.Apply(key, col, in)
	}
	res, err := rowwise.EvaluateRowwise(ctx, t, c, multiChecks, apply)
	if err != nil {
		return CheckResult{}, err
	}
	if !res.OK {
		return res, nil
	}

	// Both passed.
	if len(singleChecks) > 0 {
		return CheckResult{OK: true, Rejected: 0, Total: singleResult.Total}, nil
	}
	return CheckResult{OK: true, Rejected: 0, Total: res.Total}, nil
}

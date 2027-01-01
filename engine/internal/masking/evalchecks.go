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

// Evaluate single-column checks on the masked sample. When possible,
// check each real row against its own other columns.
func evaluateTransform(ctx context.Context, p CheckProber, a Assignment, t Table, c ColumnInfo, checks []Check, transform string, inputs []*string, key *Key, wantExample bool) (CheckResult, error) {
	// Nothing constrains the column, so nothing can reject the output.
	if len(checks) == 0 {
		return CheckResult{OK: true, Rejected: 0, Total: 0}, nil
	}

	rowwise, canPair := p.(RowwiseProber)
	var single, multi []Check
	for _, check := range checks {
		if !canPair || len(check.Columns) == 1 && check.Columns[0] == c.Name {
			single = append(single, check)
		} else {
			multi = append(multi, check)
		}
	}

	apply := func(in *string) (*string, error) {
		tf, ok := Lookup(transform)
		if !ok {
			return nil, fmt.Errorf("transform %q does not exist", transform)
		}
		col := (*Keys)(nil).Column(a.Table, a)
		col.Link = transform
		return tf.Apply(key, col, in)
	}

	// A later row can take the letter-only path even if every sample
	// is a code. Generate its replacement outside the sample cap.
	var fallback *string
	if transform == shapeRemap {
		out, err := apply(str("sample text"))
		if err != nil {
			return CheckResult{}, &applyError{cause: err}
		}
		fallback = out
	}

	evaluate := func(checks []Check, outputs []*string, example bool) (CheckResult, error) {
		res, err := p.Evaluate(ctx, t, c, checks, outputs, example)
		// The sampled rows could all be exempt from the check.
		if fallback != nil && res.partial && err == nil {
			return CheckResult{}, &UnprovableError{Reason: "the check was not tried on every row"}
		}
		return res, err
	}
	var result CheckResult
	if len(single) > 0 {
		outputs, err := sampleOutputsWithInputs(transform, a, inputs, key)
		if err != nil {
			return CheckResult{}, &applyError{cause: err}
		}
		if fallback != nil {
			outputs = append(outputs, fallback)
		}
		result, err = evaluate(single, outputs, wantExample)
		if err != nil || !result.OK || len(multi) == 0 {
			return result, err
		}
	}

	// The fallback has no source row. Try it against the sampled rows
	// before pairing the actual replacements with their own rows.
	if fallback != nil {
		res, err := evaluate(multi, []*string{fallback}, false)
		if err != nil || !res.OK {
			return res, err
		}
	}
	res, err := rowwise.EvaluateRowwise(ctx, t, c, multi, apply)
	if err != nil || !res.OK || len(single) == 0 {
		return res, err
	}
	return result, nil
}

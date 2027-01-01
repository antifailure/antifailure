package masking_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// fakeProberForEval is a test prober that records calls to Evaluate.
// It implements RowwiseProber only when wrapped by fakeProberWithRowwise.
type fakeProberForEval struct {
	evaluateCalls     int
	evaluateChecks    []masking.Check
	evaluateValues    []*string
	evaluateResult    masking.CheckResult
	evaluateErr       error
	rowwiseCalls      int
	rowwiseChecks     []masking.Check
	rowwiseApplyCalls int
	rowwiseResult     masking.CheckResult
	rowwiseErr        error
}

func (f *fakeProberForEval) Sample(ctx context.Context, t masking.Table, column masking.ColumnInfo, limit int) ([]*string, error) {
	return []*string{strPtr("test")}, nil
}

func (f *fakeProberForEval) Evaluate(ctx context.Context, t masking.Table, column masking.ColumnInfo, checks []masking.Check, values []*string, wantExample bool) (masking.CheckResult, error) {
	f.evaluateCalls++
	f.evaluateChecks = checks
	f.evaluateValues = values
	if f.evaluateErr != nil {
		return masking.CheckResult{}, f.evaluateErr
	}
	return f.evaluateResult, nil
}

func (f *fakeProberForEval) Admissible(ctx context.Context, t masking.Table, column masking.ColumnInfo, checks []masking.Check, values []*string) ([]*string, error) {
	return values, nil
}

// fakeProberWithRowwise wraps fakeProberForEval and implements RowwiseProber.
type fakeProberWithRowwise struct {
	*fakeProberForEval
}

func (f *fakeProberWithRowwise) EvaluateRowwise(ctx context.Context, t masking.Table, column masking.ColumnInfo, checks []masking.Check, apply func(in *string) (*string, error)) (masking.CheckResult, error) {
	f.rowwiseCalls++
	f.rowwiseChecks = checks
	f.rowwiseApplyCalls++
	_, _ = apply(strPtr("test"))
	if f.rowwiseErr != nil {
		return masking.CheckResult{}, f.rowwiseErr
	}
	return f.rowwiseResult, nil
}

func newFakeProber(implementsRowwise bool) interface {
	masking.CheckProber
} {
	base := &fakeProberForEval{}
	if implementsRowwise {
		return &fakeProberWithRowwise{fakeProberForEval: base}
	}
	return base
}

// TestEvaluateTransform_SingleColumnOnly tests that single column checks go to
// Evaluate and not to EvaluateRowwise.
func TestEvaluateTransform_SingleColumnOnly(t *testing.T) {
	ctx := context.Background()

	fake := newFakeProber(true).(*fakeProberWithRowwise)
	fake.evaluateResult = masking.CheckResult{OK: true}

	a := masking.Assignment{
		Table:  masking.Table{Schema: "public", Name: "test"},
		Column: masking.ColumnInfo{Name: "body"},
	}

	checks := []masking.Check{
		{Name: "chk1", Definition: "CHECK (length(body) > 0)", Columns: []string{"body"}, Expr: "length(body) > 0"},
	}

	key, _ := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	inputs := []*string{strPtr("real input")}

	res, err := masking.EvaluateTransform(ctx, fake, a, a.Table, a.Column, checks, "free_text", inputs, key, false)
	require.NoError(t, err)
	require.True(t, res.OK)

	// Evaluate should have been called once.
	require.Equal(t, 1, fake.evaluateCalls)
	require.Len(t, fake.evaluateChecks, 1)
	require.Equal(t, "chk1", fake.evaluateChecks[0].Name)

	// EvaluateRowwise should NOT have been called.
	require.Equal(t, 0, fake.rowwiseCalls)
}

// TestEvaluateTransform_MultiColumnOnly tests that multi column checks go to
// EvaluateRowwise and not to Evaluate when the prober implements RowwiseProber.
func TestEvaluateTransform_MultiColumnOnly(t *testing.T) {
	ctx := context.Background()

	fake := newFakeProber(true).(*fakeProberWithRowwise)
	fake.rowwiseResult = masking.CheckResult{OK: true, Total: 1}

	a := masking.Assignment{
		Table:  masking.Table{Schema: "public", Name: "test"},
		Column: masking.ColumnInfo{Name: "hash"},
	}

	checks := []masking.Check{
		{Name: "chk1", Definition: "CHECK ((kind='key' AND hash IS NOT NULL) OR (kind='oauth' AND hash IS NULL))", Columns: []string{"hash", "kind"}, Expr: "(kind='key' AND hash IS NOT NULL) OR (kind='oauth' AND hash IS NULL)"},
	}

	key, _ := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	inputs := []*string{strPtr("real input")}

	res, err := masking.EvaluateTransform(ctx, fake, a, a.Table, a.Column, checks, "hash_hex", inputs, key, false)
	require.NoError(t, err)
	require.True(t, res.OK)

	// Evaluate should NOT have been called.
	require.Equal(t, 0, fake.evaluateCalls)

	// EvaluateRowwise should have been called once.
	require.Equal(t, 1, fake.rowwiseCalls)
	require.Len(t, fake.rowwiseChecks, 1)
	require.Equal(t, "chk1", fake.rowwiseChecks[0].Name)
	require.Equal(t, 1, fake.rowwiseApplyCalls)
}

// TestEvaluateTransform_MixedChecks tests that a mix of single and multi
// column checks calls both Evaluate and EvaluateRowwise.
func TestEvaluateTransform_MixedChecks(t *testing.T) {
	ctx := context.Background()

	fake := newFakeProber(true).(*fakeProberWithRowwise)
	fake.evaluateResult = masking.CheckResult{OK: true}
	fake.rowwiseResult = masking.CheckResult{OK: true, Total: 1}

	a := masking.Assignment{
		Table:  masking.Table{Schema: "public", Name: "test"},
		Column: masking.ColumnInfo{Name: "hash"},
	}

	checks := []masking.Check{
		{Name: "single_chk", Definition: "CHECK (length(hash) > 0)", Columns: []string{"hash"}, Expr: "length(hash) > 0"},
		{Name: "multi_chk", Definition: "CHECK ((kind='key' AND hash IS NOT NULL) OR (kind='oauth' AND hash IS NULL))", Columns: []string{"hash", "kind"}, Expr: "(kind='key' AND hash IS NOT NULL) OR (kind='oauth' AND hash IS NULL)"},
	}

	key, _ := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	inputs := []*string{strPtr("real input")}

	res, err := masking.EvaluateTransform(ctx, fake, a, a.Table, a.Column, checks, "hash_hex", inputs, key, false)
	require.NoError(t, err)
	require.True(t, res.OK)

	// Evaluate should have been called for single check.
	require.Equal(t, 1, fake.evaluateCalls)
	require.Len(t, fake.evaluateChecks, 1)
	require.Equal(t, "single_chk", fake.evaluateChecks[0].Name)

	// EvaluateRowwise should have been called for multi check.
	require.Equal(t, 1, fake.rowwiseCalls)
	require.Len(t, fake.rowwiseChecks, 1)
	require.Equal(t, "multi_chk", fake.rowwiseChecks[0].Name)
	require.Equal(t, 1, fake.rowwiseApplyCalls)
}

// TestEvaluateTransform_NoRowwiseProber_Fallback tests that a fake WITHOUT
// RowwiseProber gets the old single Evaluate call with every check.
func TestEvaluateTransform_NoRowwiseProber_Fallback(t *testing.T) {
	ctx := context.Background()

	fake := newFakeProber(false)
	fake.(*fakeProberForEval).evaluateResult = masking.CheckResult{OK: true}

	a := masking.Assignment{
		Table:  masking.Table{Schema: "public", Name: "test"},
		Column: masking.ColumnInfo{Name: "hash"},
	}

	checks := []masking.Check{
		{Name: "single_chk", Definition: "CHECK (length(hash) > 0)", Columns: []string{"hash"}, Expr: "length(hash) > 0"},
		{Name: "multi_chk", Definition: "CHECK ((kind='key' AND hash IS NOT NULL) OR (kind='oauth' AND hash IS NULL))", Columns: []string{"hash", "kind"}, Expr: "(kind='key' AND hash IS NOT NULL) OR (kind='oauth' AND hash IS NULL)"},
	}

	key, _ := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	inputs := []*string{strPtr("real input")}

	res, err := masking.EvaluateTransform(ctx, fake, a, a.Table, a.Column, checks, "hash_hex", inputs, key, false)
	require.NoError(t, err)
	require.True(t, res.OK)

	// Evaluate should have been called with BOTH checks.
	require.Equal(t, 1, fake.(*fakeProberForEval).evaluateCalls)
	require.Len(t, fake.(*fakeProberForEval).evaluateChecks, 2)

	// The fake does not implement RowwiseProber, so EvaluateRowwise should not exist.
	// The test passes if no panic occurs.
}

// TestEvaluateTransform_FirstNonOKWins tests that the first result that is
// not OK is returned.
func TestEvaluateTransform_FirstNonOKWins(t *testing.T) {
	ctx := context.Background()

	fake := newFakeProber(true).(*fakeProberWithRowwise)
	fake.evaluateResult = masking.CheckResult{OK: false, Rejected: 1, Total: 1}
	fake.rowwiseResult = masking.CheckResult{OK: true, Total: 1}

	a := masking.Assignment{
		Table:  masking.Table{Schema: "public", Name: "test"},
		Column: masking.ColumnInfo{Name: "body"},
	}

	checks := []masking.Check{
		{Name: "chk1", Definition: "CHECK (length(body) > 10)", Columns: []string{"body"}, Expr: "length(body) > 10"},
		{Name: "chk2", Definition: "CHECK (body <> 'x')", Columns: []string{"body", "other"}, Expr: "body <> 'x'"},
	}

	key, _ := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	inputs := []*string{strPtr("real input")}

	res, err := masking.EvaluateTransform(ctx, fake, a, a.Table, a.Column, checks, "free_text", inputs, key, false)
	require.NoError(t, err)
	require.False(t, res.OK)
	require.Equal(t, 1, res.Rejected)
	require.Equal(t, 1, res.Total)

	// Only Evaluate should have been called (it returned non-OK first).
	require.Equal(t, 1, fake.evaluateCalls)
	require.Equal(t, 0, fake.rowwiseCalls)
}

// TestEvaluateTransform_MultiFailsAfterSinglePasses tests that when single
// checks pass but multi checks fail, the multi failure is returned.
func TestEvaluateTransform_MultiFailsAfterSinglePasses(t *testing.T) {
	ctx := context.Background()

	fake := newFakeProber(true).(*fakeProberWithRowwise)
	fake.evaluateResult = masking.CheckResult{OK: true}
	fake.rowwiseResult = masking.CheckResult{OK: false, Rejected: 2, Total: 3}

	a := masking.Assignment{
		Table:  masking.Table{Schema: "public", Name: "test"},
		Column: masking.ColumnInfo{Name: "hash"},
	}

	checks := []masking.Check{
		{Name: "single_chk", Definition: "CHECK (length(hash) > 0)", Columns: []string{"hash"}, Expr: "length(hash) > 0"},
		{Name: "multi_chk", Definition: "CHECK ((kind='key' AND hash IS NOT NULL) OR (kind='oauth' AND hash IS NULL))", Columns: []string{"hash", "kind"}, Expr: "(kind='key' AND hash IS NOT NULL) OR (kind='oauth' AND hash IS NULL)"},
	}

	key, _ := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	inputs := []*string{strPtr("real input")}

	res, err := masking.EvaluateTransform(ctx, fake, a, a.Table, a.Column, checks, "hash_hex", inputs, key, false)
	require.NoError(t, err)
	require.False(t, res.OK)
	require.Equal(t, 2, res.Rejected)
	require.Equal(t, 3, res.Total)

	// Both should have been called.
	require.Equal(t, 1, fake.evaluateCalls)
	require.Equal(t, 1, fake.rowwiseCalls)
}

// TestEvaluateTransform_ErrorPropagates tests that errors from Evaluate and
// EvaluateRowwise are propagated.
func TestEvaluateTransform_ErrorPropagates(t *testing.T) {
	ctx := context.Background()

	// Test Evaluate error.
	fake1 := newFakeProber(true).(*fakeProberWithRowwise)
	fake1.evaluateErr = errors.New("evaluate boom")

	a := masking.Assignment{
		Table:  masking.Table{Schema: "public", Name: "test"},
		Column: masking.ColumnInfo{Name: "body"},
	}

	checks := []masking.Check{
		{Name: "chk1", Definition: "CHECK (length(body) > 0)", Columns: []string{"body"}, Expr: "length(body) > 0"},
	}

	key, _ := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	inputs := []*string{strPtr("real input")}

	_, err := masking.EvaluateTransform(ctx, fake1, a, a.Table, a.Column, checks, "free_text", inputs, key, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "evaluate boom")

	// Test EvaluateRowwise error.
	fake2 := newFakeProber(true).(*fakeProberWithRowwise)
	fake2.evaluateResult = masking.CheckResult{OK: true}
	fake2.rowwiseErr = errors.New("rowwise boom")

	checks2 := []masking.Check{
		{Name: "chk1", Definition: "CHECK ((kind='key' AND hash IS NOT NULL) OR (kind='oauth' AND hash IS NULL))", Columns: []string{"hash", "kind"}, Expr: "(kind='key' AND hash IS NOT NULL) OR (kind='oauth' AND hash IS NULL)"},
	}

	a2 := masking.Assignment{
		Table:  masking.Table{Schema: "public", Name: "test"},
		Column: masking.ColumnInfo{Name: "hash"},
	}

	_, err = masking.EvaluateTransform(ctx, fake2, a2, a2.Table, a2.Column, checks2, "hash_hex", inputs, key, false)
	require.Error(t, err)
	require.Contains(t, err.Error(), "rowwise boom")
}

// TestEvaluateTransform_ApplyErrorWrapped tests that an error from
// sampleOutputsWithInputs (transform Apply) is wrapped as applyError.
func TestEvaluateTransform_ApplyErrorWrapped(t *testing.T) {
	ctx := context.Background()

	fake := newFakeProber(true)

	a := masking.Assignment{
		Table:  masking.Table{Schema: "public", Name: "test"},
		Column: masking.ColumnInfo{Name: "body"},
	}

	checks := []masking.Check{
		{Name: "chk1", Definition: "CHECK (length(body) > 0)", Columns: []string{"body"}, Expr: "length(body) > 0"},
	}

	key, _ := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	inputs := []*string{strPtr("real input")}

	// Use a non-existent transform.
	_, err := masking.EvaluateTransform(ctx, fake, a, a.Table, a.Column, checks, "nonexistent_transform", inputs, key, false)
	require.Error(t, err)
	require.True(t, masking.IsApplyError(err), "error should be wrapped as applyError")
	require.Contains(t, err.Error(), "transform apply failed")
	require.Contains(t, err.Error(), "does not exist")
}

// TestEvaluateTransform_NoChecks tests that zero checks returns OK with Total 0.
func TestEvaluateTransform_NoChecks(t *testing.T) {
	ctx := context.Background()

	fake := newFakeProber(true)

	a := masking.Assignment{
		Table:  masking.Table{Schema: "public", Name: "test"},
		Column: masking.ColumnInfo{Name: "body"},
	}

	key, _ := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	inputs := []*string{strPtr("real input")}

	res, err := masking.EvaluateTransform(ctx, fake, a, a.Table, a.Column, []masking.Check{}, "free_text", inputs, key, false)
	require.NoError(t, err)
	require.True(t, res.OK)
	require.Equal(t, 0, res.Total)
	require.Equal(t, 0, fake.(*fakeProberWithRowwise).evaluateCalls)
	require.Equal(t, 0, fake.(*fakeProberWithRowwise).rowwiseCalls)
}

func TestShapeProofIncludesTheWritersFallback(t *testing.T) {
	a := masking.Assignment{Table: tableOf("public", "tiles", textCol("serial")), Column: textCol("serial"), Transform: shapeMode}
	key := testKey(t)
	fallback := apply(t, shapeMode, masking.Column{Link: shapeMode}, "sample text")
	require.Regexp(t, "^[a-z]{16}$", fallback)
	single := masking.Check{Name: "size", Columns: []string{"serial"}}
	multi := masking.Check{Name: "row_size", Columns: []string{"serial", "width"}}
	for _, tc := range []struct {
		name    string
		checks  []masking.Check
		paired  bool
		outputs int
	}{
		{"column", []masking.Check{single}, false, 161},
		{"table", []masking.Check{multi}, true, 1},
		{"both", []masking.Check{single, multi}, true, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newFakeProber(true).(*fakeProberWithRowwise)
			p.evaluateResult.OK, p.rowwiseResult.OK = true, true
			// Fill the output cap before the extra value is added.
			var inputs []*string
			for _, code := range reviewCodes(200) {
				inputs = append(inputs, &code)
			}
			result, err := masking.EvaluateTransform(t.Context(), p, a, a.Table, a.Column, tc.checks, shapeMode, inputs, key, false)
			require.NoError(t, err)
			require.True(t, result.OK)
			require.Equal(t, tc.paired, p.rowwiseCalls > 0)
			require.Len(t, p.evaluateValues, tc.outputs)
			require.Contains(t, p.evaluateValues, &fallback)
			require.Equal(t, tc.checks[len(tc.checks)-1], p.evaluateChecks[0])
		})
	}
}

func TestShapeRejectionUsesTheOrdinaryTextDefault(t *testing.T) {
	for _, tc := range []struct {
		name, want               string
		nullable, domain, accept bool
	}{
		{"optional", "nullify", true, false, false},
		{"required", "free_text", false, false, false},
		{"optional_domain", "nullify", true, true, false},
		{"required_domain", "free_text", false, true, false},
		{"fits", shapeMode, true, false, true},
		{"fits_domain", shapeMode, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := textCol("serial")
			c.Nullable, c.Domain = tc.nullable, tc.domain
			table := tableOf("public", "tiles", c)
			if !tc.domain {
				table.Checks = []masking.Check{{Name: "width", Columns: []string{"serial"}, Definition: "CHECK (length(serial) <= 10)"}}
			}
			for _, rules := range [][]masking.Rule{nil, {{Column: "serial", Transform: shapeMode, SatisfiesChecks: true}}} {
				p := sampling(reviewCodes(200)...)
				p.decide = func(values []*string, _ bool) (masking.CheckResult, error) {
					for _, v := range values {
						if v != nil && len(*v) > 10 && !tc.accept {
							return masking.CheckResult{Rejected: 1, Total: len(values)}, nil
						}
					}
					return masking.CheckResult{OK: true, Total: len(values)}, nil
				}
				got, plan := planWithSample(t, p, rules, table)
				require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))
				require.Equal(t, tc.want, got["tiles.serial"].Transform)
			}
		})
	}
}

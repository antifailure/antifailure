package masking

import (
	"context"
)

// ProbeInputs exposes probeInputs for tests in masking_test.
func ProbeInputs() []*string {
	return probeInputs()
}

// CheckCandidates exposes checkCandidates for tests in masking_test.
func CheckCandidates(a Assignment, cc ColumnInfo) []string {
	return checkCandidates(a, cc, nil)
}

// CallArities exposes callArities for tests in masking_test.
func CallArities(tokens []checkToken) []CallShape {
	return callArities(tokens)
}

// TokenizeCheck exposes tokenizeCheck for tests in masking_test.
func TokenizeCheck(def string) ([]checkToken, bool) {
	return tokenizeCheck(def)
}

// DebugToken exposes checkToken fields for tests.
func DebugToken(tok checkToken) (kind tokenKind, text, value string) {
	return tok.kind, tok.text, tok.value
}

// ProveChecks exposes proveChecks for tests in masking_test.
func ProveChecks(ctx context.Context, p CheckProber, a Assignment, cc ColumnInfo, checks []Check, probeKey *Key) (string, []string, error) {
	return proveChecks(ctx, p, a, cc, checks, probeKey)
}

// SetProbeKeyForTest sets a fixed probe key for testing and returns a
// function to restore the previous override. The production default has no
// override (probeKeyOverride is nil).
func SetProbeKeyForTest(k *Key) (restore func()) {
	prev := probeKeyOverride
	probeKeyOverride = k
	return func() { probeKeyOverride = prev }
}

// ProbeKeyFingerprint returns the fingerprint of the RuleSet's probe key.
// For tests only.
func ProbeKeyFingerprint(rs *RuleSet) string {
	if rs.probeKey == nil {
		return ""
	}
	return rs.probeKey.Fingerprint()
}

// EvaluateTransform exposes evaluateTransform for tests in masking_test.
func EvaluateTransform(ctx context.Context, p CheckProber, a Assignment, t Table, c ColumnInfo, checks []Check, transform string, inputs []*string, key *Key, wantExample bool) (CheckResult, error) {
	return evaluateTransform(ctx, p, a, t, c, checks, transform, inputs, key, wantExample)
}

// SampleOutputsWithInputsForTest exposes sampleOutputsWithInputs for tests in masking_test.
func SampleOutputsWithInputsForTest(transform string, a Assignment, inputs []*string, key *Key) ([]*string, error) {
	return sampleOutputsWithInputs(transform, a, inputs, key)
}

// NewPostgresProberWithTimeout is declared in checkprobe_pg.go and is
// available to tests in masking_test because it is in the same package.

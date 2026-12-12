package cli

import (
	"bytes"

	"github.com/antifailure/antifailure/engine/internal/env"
)

// PrintInvariantsForTest renders the invariant lines of a run the way the
// terminal gets them, so the polling wording is tested as a person reads it.
// It sits beside chaos_export_test.go rather than in it because that file's
// header names the one door this package opens for its own tests.
func PrintInvariantsForTest(results []env.InvariantResult) string {
	var buf bytes.Buffer
	printInvariants(&Env{Out: NewOutput(&buf, &buf)}, &env.TestReport{Invariants: results})
	return buf.String()
}

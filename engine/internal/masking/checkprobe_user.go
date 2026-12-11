package masking

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"
)

// undecidedProblem builds the Problem string for a user rule when the probe
// could not decide (nil prober, Sample error, no usable inputs, Apply error,
// Evaluate error). The reason is one of the fixed sentences used today.
func undecidedProblem(a Assignment, checks []Check, reason string) string {
	if len(checks) == 0 {
		return ""
	}
	return fmt.Sprintf("%s can violate the CHECK constraint %s on this column, %s, and the plan cannot evaluate a constraint; keep the column with preserve, or set satisfies_checks: true on the rule once you have confirmed its output passes%s",
		a.Transform, checks[0].Name, checks[0].Definition, reason)
}

// rejectionProblem builds the Problem string for a user rule when the probe
// ran and the CHECK constraint(s) rejected the transform's output.
// rejected is how many of the sampled values produced a rejected output.
// total is the total number of sampled values. syntheticExample is a failing
// output from a synthetic input (never from real data), or nil if no synthetic
// example is available. The verb agrees in number: one check uses "rejects",
// two or more use "reject".
func rejectionProblem(t Table, column string, transform string, checks []Check, rejected, total int, syntheticExample *string) string {
	// Build a string with each check name and its definition, deduplicated.
	type checkDesc struct {
		Name       string
		Definition string
	}
	var descs []checkDesc
	seen := make(map[string]bool)
	for _, ch := range checks {
		if !seen[ch.Name] {
			seen[ch.Name] = true
			descs = append(descs, checkDesc{Name: ch.Name, Definition: ch.Definition})
		}
	}
	var parts []string
	for _, d := range descs {
		parts = append(parts, fmt.Sprintf("%s (%s)", d.Name, d.Definition))
	}
	constraintStr := strings.Join(parts, ", ")

	verb := "rejects"
	if len(descs) > 1 {
		verb = "reject"
	}

	failExample := ""
	if syntheticExample != nil {
		failExample = *syntheticExample
	}

	return fmt.Sprintf("%s.%s: the rule's transform %s writes values the CHECK constraint %s %s (%d of %d sampled values).%s Change the transform, or keep the column with preserve.",
		t, column, transform, constraintStr, verb, rejected, total, func() string {
			if syntheticExample != nil {
				return " For example, on a synthetic input it writes " + failExample + "."
			}
			return ""
		}())
}

// truncateRunes truncates s to at most n runes, appending "..." if truncated.
// The result is always valid UTF-8.
func truncateRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	// Convert to runes, truncate, convert back.
	runes := []rune(s)
	if len(runes) > n {
		runes = runes[:n]
	}
	return string(runes) + "..."
}

// RejectionProblemForTest exposes rejectionProblem for testing.
func RejectionProblemForTest(t Table, column string, transform string, checks []Check, rejected, total int, syntheticExample *string) string {
	return rejectionProblem(t, column, transform, checks, rejected, total, syntheticExample)
}

// TruncateRunesForTest exposes truncateRunes for testing.
func TruncateRunesForTest(s string, n int) string {
	return truncateRunes(s, n)
}

// probeUserRule probes a user rule's transform against the column's CHECK
// constraints. It returns the assignment with ProbeFailure, ChecksProven,
// ChecksSatisfied set appropriately. The transform is never changed.
// Early returns keep nesting shallow (max two levels).
// probeKey is the random key for this probing run; passed explicitly to avoid
// any global or fixed key.
func probeUserRule(prober CheckProber, a Assignment, t Table, c ColumnInfo, probeKey *Key) Assignment {
	checks := t.ChecksOn(c.Name)

	// Special case: user rule with nullify on nullable column with
	// non-NULL-mentioning check is safe (CHECK passes on NULL).
	// Accept without probing.
	if a.Transform == "nullify" && a.Column.Nullable && !checkMentionsNullAny(checks) {
		a.ChecksSatisfied = true
		a.ChecksProven = true // Proven by logic, not by database
		return a
	}

	if prober == nil {
		reason := " The check could not be tested against the database: no database connection."
		a.ProbeFailure = undecidedProblem(a, checks, reason)
		return a
	}

	ctx := context.Background()

	// Run the probe for exactly this transform on real inputs.
	realInputs, err := prober.Sample(ctx, t, c, 200)
	if err != nil {
		reason := fmt.Sprintf(" The check could not be tested against the database: %v.", err)
		a.ProbeFailure = undecidedProblem(a, checks, reason)
		return a
	}

	var inputs []*string
	if len(realInputs) > 0 {
		inputs = realInputs
	} else {
		// Empty table: fall back to synthetic inputs filtered by Admissible.
		admissibleInputs, admissibleErr := prober.Admissible(ctx, t, c, checks, probeInputs())
		if admissibleErr != nil || len(admissibleInputs) == 0 {
			reason := " The check could not be tested against the database: no usable inputs."
			a.ProbeFailure = undecidedProblem(a, checks, reason)
			return a
		}
		inputs = admissibleInputs
	}

	if len(inputs) == 0 {
		reason := " The check could not be tested against the database: no usable inputs."
		a.ProbeFailure = undecidedProblem(a, checks, reason)
		return a
	}

	// Run the transform on the inputs using the probe key.
	outputs, applyErr := sampleOutputsWithInputs(a.Transform, a, inputs, probeKey)
	if applyErr != nil {
		reason := " The check could not be tested against the database: the transform could not run on this column's values."
		a.ProbeFailure = undecidedProblem(a, checks, reason)
		return a
	}

	// Evaluate the outputs against the checks. For real values (or synthetic
	// fallback for empty table), we do NOT want a failing example - we only
	// want counts. The example comes from a separate synthetic step if needed.
	res, evalErr := prober.Evaluate(ctx, t, c, checks, outputs, false)
	if evalErr != nil {
		// The plan never includes prober error text directly. Only
		// UnprovableError or the fixed phrase "the test query failed"
		// plus SQLSTATE is surfaced. Other errors are replaced with a generic message.
		var reason string
		if IsUnprovable(evalErr) {
			reason = fmt.Sprintf(" The check could not be tested against the database: %v.", evalErr)
		} else {
			reason = " The check could not be tested against the database: " + probeErrorMessage(evalErr) + "."
		}
		a.ProbeFailure = undecidedProblem(a, checks, reason)
		return a
	}

	if res.OK {
		// Probe passed.
		a.ChecksProven = true
		a.ChecksSatisfied = true
		// Why unchanged per requirements.
		return a
	}

	// Probe failed on real values. Record counts for the problem message.
	rejected := res.Rejected
	total := res.Total

	// Now run the synthetic step to get a failing example from synthetic
	// inputs only. This example may be shown because it is derived only from
	// synthetic inputs, never from real data.
	var syntheticExample *string
	admissibleInputs, admissibleErr := prober.Admissible(ctx, t, c, checks, probeInputs())
	if admissibleErr == nil && len(admissibleInputs) > 0 {
		synthOutputs, synthApplyErr := sampleOutputsWithInputs(a.Transform, a, admissibleInputs, probeKey)
		if synthApplyErr == nil {
			synthRes, synthEvalErr := prober.Evaluate(ctx, t, c, checks, synthOutputs, true)
			if synthEvalErr == nil && !synthRes.OK && synthRes.Failing != nil {
				// Truncate to 60 runes.
				failEx := *synthRes.Failing
				if utf8.RuneCountInString(failEx) > 60 {
					failEx = truncateRunes(failEx, 57)
				}
				syntheticExample = &failEx
			}
		}
	}
	// Any error in the synthetic step is ignored (best effort), never shown.

	// Build the problem message with counts and optional synthetic example.
	a.ProbeFailure = rejectionProblem(t, c.Name, a.Transform, checks, rejected, total, syntheticExample)
	return a
}

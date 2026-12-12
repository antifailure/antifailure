package masking_test

import (
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"pgregory.net/rapid"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// patternCases are the CHECK constraints the planner meets in practice. Each
// one must produce only values the database would accept.
var patternCases = []string{
	`^#[0-9a-fA-F]{6}$`,
	`^\$?[a-z][a-z0-9_.:-]{0,79}$`,
	`^\d{4}-\d{2}-\d{2}/[0-9a-f-]{36}/[0-9]{1,16}-[0-9a-f]{16,64}\.json\.gz$`,
	`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$`,
	`^azure$`,
	`^(claude|codex|cursor)-(3|[0-9a-f]{8})$`,
	`^[A-Z]{2}-\d+$`,
}

// patternInputs are twenty character values that are not regular expression
// literals, so a copied input is easy to spot in the output.
var patternInputs = []string{
	"Quarterly ledger 0042",
	"north-star brand ref7",
	"Customer note: pending",
	"accent request, lamp!",
	"Review queue, batch 19",
	"Shipping label copy 88",
	"Mirror the old house A",
	"weekly digest draft 03",
	"Tenant seed row number",
	"orphan check, round two",
	"Invoice memo for March",
	"guest list export 2026",
}

func patternTransformFor(t *testing.T, pattern string) masking.Transform {
	t.Helper()
	tr, ok := masking.Lookup("matches:" + pattern)
	require.True(t, ok, "pattern %q should be supported", pattern)
	return tr
}

func applyPattern(t *testing.T, tr masking.Transform, k *masking.Key, c masking.Column, in string) string {
	t.Helper()
	out, err := tr.Apply(k, c, &in)
	require.NoError(t, err)
	require.NotNil(t, out)
	return *out
}

func TestPattern_OutputMatchesThePattern(t *testing.T) {
	t.Parallel()
	for _, pattern := range patternCases {
		pattern := pattern
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()
			tr := patternTransformFor(t, pattern)
			re := regexp.MustCompile(pattern)
			for _, in := range patternInputs {
				out := applyPattern(t, tr, testKey(t), col("brands", "accent"), in)
				require.Regexp(t, re, out, "input %q", in)
			}
		})
	}
}

func TestPattern_PropertyOutputMatchesForAnyInput(t *testing.T) {
	t.Parallel()
	for _, pattern := range patternCases {
		pattern := pattern
		t.Run(pattern, func(t *testing.T) {
			t.Parallel()
			tr := patternTransformFor(t, pattern)
			re := regexp.MustCompile(pattern)
			rapid.Check(t, func(rt *rapid.T) {
				in := rapid.String().Draw(rt, "in")
				out, err := tr.Apply(testKey(rt), col("brands", "accent"), &in)
				require.NoError(rt, err)
				if out == nil || !re.MatchString(*out) {
					rt.Fatalf("%v does not match %s (input %q)", out, pattern, in)
				}
			})
		})
	}
}

func TestPattern_IsDeterministic(t *testing.T) {
	t.Parallel()
	for _, pattern := range patternCases {
		tr := patternTransformFor(t, pattern)
		for _, in := range patternInputs {
			first := applyPattern(t, tr, testKey(t), col("brands", "accent"), in)
			second := applyPattern(t, tr, testKey(t), col("brands", "accent"), in)
			require.Equal(t, first, second, "%s is not deterministic for %q", pattern, in)
		}
	}
}

func TestPattern_NullStaysNull(t *testing.T) {
	t.Parallel()
	tr := patternTransformFor(t, `^azure$`)
	out, err := tr.Apply(testKey(t), col("brands", "accent"), nil)
	require.NoError(t, err)
	require.Nil(t, out)
}

func TestPattern_EmptyInputStillGetsAValue(t *testing.T) {
	t.Parallel()
	// A CHECK that requires a match rejects the empty string, so the empty
	// input must come out as a value that satisfies the pattern.
	tr := patternTransformFor(t, `^#[0-9a-fA-F]{6}$`)
	out := applyPattern(t, tr, testKey(t), col("brands", "accent"), "")
	require.Regexp(t, regexp.MustCompile(`^#[0-9a-fA-F]{6}$`), out)
}

func TestPattern_NeverCopiesTheInput(t *testing.T) {
	t.Parallel()
	for _, pattern := range patternCases {
		tr := patternTransformFor(t, pattern)
		for _, in := range patternInputs {
			out := applyPattern(t, tr, testKey(t), col("brands", "accent"), in)
			require.False(t, strings.Contains(out, in), "%s copied %q into %q", pattern, in, out)
		}
	}
}

func TestPattern_DistinctInputsGiveDistinctOutputsForHighEntropy(t *testing.T) {
	t.Parallel()
	const pattern = `^[0-9a-f]{64}$`
	tr := patternTransformFor(t, pattern)
	require.True(t, tr.PreservesUniqueness(), "64 hex digits carry far more than 80 bits")
	seen := map[string]string{}
	for i := 0; i < 100; i++ {
		in := "distinct input number " + strings.Repeat("x", i%7) + string(rune('a'+i%26)) + strconv.Itoa(i)
		out := applyPattern(t, tr, testKey(t), col("t", "c"), in)
		require.Regexp(t, regexp.MustCompile(pattern), out)
		if prev, dup := seen[out]; dup {
			t.Fatalf("%q and %q both mapped to %q", prev, in, out)
		}
		seen[out] = in
	}
	require.Len(t, seen, 100)
}

func TestPattern_LowEntropyPatternMakesNoUniquenessPromise(t *testing.T) {
	t.Parallel()
	tr := patternTransformFor(t, `^#[0-9a-fA-F]{6}$`)
	require.False(t, tr.PreservesUniqueness())
	// Six draws from 22 characters: 6 * log2(22), about 26.7 bits.
	require.InDelta(t, 26.7, masking.PatternEntropyBits(`^#[0-9a-fA-F]{6}$`), 0.1)
}

func TestPattern_DescribeSaysUniquenessOnlyWhenItHolds(t *testing.T) {
	t.Parallel()
	low := patternTransformFor(t, `^#[0-9a-fA-F]{6}$`).Describe()
	require.NotContains(t, low, "Distinct inputs")
	high := patternTransformFor(t, `^[0-9a-f]{64}$`).Describe()
	require.Contains(t, high, "Distinct inputs give distinct outputs with overwhelming probability, not by guarantee.")
}

func TestPattern_DescribeIsASentenceWithoutEmDash(t *testing.T) {
	t.Parallel()
	for _, pattern := range patternCases {
		d := patternTransformFor(t, pattern).Describe()
		require.NotEmpty(t, d)
		require.True(t, strings.HasSuffix(d, "."), "%s description is not a sentence", pattern)
		require.NotContains(t, d, "—", "%s description uses an em dash", pattern)
	}
}

func TestPattern_NameRoundTrips(t *testing.T) {
	t.Parallel()
	for _, pattern := range patternCases {
		require.Equal(t, "matches:"+pattern, patternTransformFor(t, pattern).Name())
	}
}

func TestPattern_DifferentKeyGivesDifferentOutput(t *testing.T) {
	t.Parallel()
	const pattern = `^[0-9a-f]{64}$`
	tr := patternTransformFor(t, pattern)
	other, err := masking.NewKeyFromBytes([]byte("another-test-key-long-enough-32"))
	require.NoError(t, err)
	differing := 0
	for _, in := range patternInputs {
		a := applyPattern(t, tr, testKey(t), col("t", "c"), in)
		b := applyPattern(t, tr, other, col("t", "c"), in)
		if a != b {
			differing++
		}
	}
	require.Equal(t, len(patternInputs), differing)
}

func TestPattern_DifferentColumnGivesDifferentOutput(t *testing.T) {
	t.Parallel()
	const pattern = `^[0-9a-f]{64}$`
	tr := patternTransformFor(t, pattern)
	differing := 0
	for _, in := range patternInputs {
		a := applyPattern(t, tr, testKey(t), col("brands", "accent"), in)
		b := applyPattern(t, tr, testKey(t), col("brands", "other"), in)
		if a != b {
			differing++
		}
	}
	require.Equal(t, len(patternInputs), differing)
}

func TestPattern_RefusesWhatTheGeneratorCannotWrite(t *testing.T) {
	t.Parallel()
	refused := map[string]string{
		"lookahead":                      `(?=x)`,
		"word boundary":                  `\bx`,
		"empty class":                    `[^\x00-\x{10FFFF}]`,
		"repeat count too big":           `a{1,100000}`,
		"empty pattern":                  ``,
		"invalid regex":                  `([`,
		"too many nodes":                 strings.Repeat("(a)", 250),
		"minimum length above the limit": `^[a-z]{1000}[a-z]{1000}[a-z]{1000}[a-z]{1000}[a-z]{1000}$`,
	}
	for name, pattern := range refused {
		_, ok := masking.Lookup("matches:" + pattern)
		require.False(t, ok, "%s should be refused", name)
		require.False(t, masking.PatternSupported(pattern), "%s should not be supported", name)
	}
}

func TestPattern_SupportedPatternsAreOfferedByTheExportedCheck(t *testing.T) {
	t.Parallel()
	for _, pattern := range patternCases {
		require.True(t, masking.PatternSupported(pattern), pattern)
	}
}

func TestPattern_UnknownNamesStillFailTheRegistry(t *testing.T) {
	t.Parallel()
	_, ok := masking.Lookup("matches")
	require.False(t, ok)
	_, ok = masking.Lookup("each:matches:^a$")
	require.False(t, ok)
}

package redact_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

// fortyCharSecret is a forty byte, random-looking value with no credential
// shape, so only exact registration can catch it.
func fortyCharSecret() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	var b strings.Builder
	b.Grow(40)
	for i := 0; i < 40; i++ {
		b.WriteByte(alphabet[(i*13+7)%len(alphabet)])
	}
	return b.String()
}

func TestBlob_RegisteredSecretStraddlingTheMiB(t *testing.T) {
	t.Parallel()
	r := redact.New()
	secret := fortyCharSecret()
	require.True(t, r.Register(secret))

	// A 3 MiB line of 'a' with the secret straddling byte 1<<20: thirty bytes
	// of it end at the cut and ten continue past it.
	before := strings.Repeat("a", (1<<20)-30)
	after := strings.Repeat("a", (3<<20)-len(before)-len(secret))
	longLine := before + secret + after
	require.Equal(t, 3<<20, len(longLine))

	// A short line carries the same secret too, so the output shows the
	// marker the exact pass wrote for it.
	input := "token=" + secret + "\n" + longLine

	got := r.Blob(input)
	require.Contains(t, got, redact.Marker)
	require.NotContains(t, got, secret, "the whole secret must not survive")
	require.NotContains(t, got, secret[:8], "the fragment before the cut must not survive")
	require.NotContains(t, got, secret[len(secret)-8:], "the fragment after the cut must not survive")
	redactedLine := strings.Replace(longLine, secret, redact.Marker, 1)
	require.Contains(t, got, fmt.Sprintf("[a line of %d bytes was withheld]", len(redactedLine)))
}

func TestBlob_RegisteredSecretPastTheMiB(t *testing.T) {
	t.Parallel()
	r := redact.New()
	secret := fortyCharSecret()
	require.True(t, r.Register(secret))

	// The secret starts at byte 1<<20, entirely past the old truncation point.
	// The exact pass replaces the 40 byte secret with the 10 byte marker, so
	// the line is withheld at its post-redaction length.
	line := strings.Repeat("a", 1<<20) + secret + strings.Repeat("a", 20)
	redactedLine := strings.Replace(line, secret, redact.Marker, 1)
	got := r.Blob(line)
	require.Equal(t, fmt.Sprintf("[a line of %d bytes was withheld]", len(redactedLine)), got)
	require.NotContains(t, got, secret)
	require.NotContains(t, got, secret[:8], "a fragment past the cut must not survive")
}

func TestBlob_RegisteredSecretSpanningANewline(t *testing.T) {
	t.Parallel()
	r := redact.New()
	// A registered value whose bytes span a newline must still be matched by
	// the exact pass over the whole string.
	secret := "alpha\nbeta-gamma-delta-secret"
	require.True(t, r.Register(secret))
	input := "prefix " + secret + " suffix\nuntouched line\n"

	got := r.Blob(input)
	require.Equal(t, "prefix [redacted] suffix\nuntouched line\n", got)
	require.NotContains(t, got, secret)
	require.NotContains(t, got, "alpha")
	require.NotContains(t, got, "beta-gamma-delta-secret")
	require.Contains(t, got, redact.Marker)
}

func TestBlob_ShortInputMatchesStringLineByLine(t *testing.T) {
	t.Parallel()
	r := redact.New()
	require.True(t, r.Register("registered-secret-value-01"))
	input := "first line is fine\ntoken=registered-secret-value-01 here\nlast line\n"

	got := r.Blob(input)

	var want strings.Builder
	for i, line := range strings.Split(input, "\n") {
		if i > 0 {
			want.WriteByte('\n')
		}
		want.WriteString(r.String(line))
	}
	require.Equal(t, want.String(), got, "Blob must be String per line on short input")
	require.True(t, strings.HasSuffix(got, "\n"), "the trailing newline must be kept")
	require.Contains(t, got, redact.Marker)
	require.NotContains(t, got, "registered-secret-value-01")
}

func TestBlob_BoundaryLineLength(t *testing.T) {
	t.Parallel()
	r := redact.New()
	require.True(t, r.Register("registered-secret-value-01"))
	secret := "registered-secret-value-01"

	// Exactly 1<<20 bytes is still processed by String.
	exact := strings.Repeat("a", (1<<20)-len(secret)) + secret
	require.Equal(t, 1<<20, len(exact))
	got := r.Blob(exact)
	require.NotContains(t, got, secret)
	require.Contains(t, got, redact.Marker)
	require.NotContains(t, got, "withheld", "a line at the limit must not be withheld")

	// One byte past the limit is fail-closed withheld: no registered secret
	// is present to shrink the line, so it never reaches String.
	over := strings.Repeat("a", 1<<20+1)
	got = r.Blob(over)
	require.Equal(t, fmt.Sprintf("[a line of %d bytes was withheld]", len(over)), got)
	require.NotContains(t, got, secret)
}

func TestBlob_PatternSecretInALongLineIsWithheld(t *testing.T) {
	t.Parallel()
	r := redact.New()
	// awsKey is "AKIAIOSFODNN7EXAMPLE", matched by the aws-access-key-id rule.
	line := strings.Repeat("a", 1<<20) + " " + awsKey + " " + strings.Repeat("z", 20)
	got := r.Blob(line)
	require.NotContains(t, got, awsKey, "a pattern secret past the cut must not leak")
	require.Equal(t, fmt.Sprintf("[a line of %d bytes was withheld]", len(line)), got)
}

func TestBlob_EmptyInput(t *testing.T) {
	t.Parallel()
	require.Equal(t, "", redact.New().Blob(""))
}

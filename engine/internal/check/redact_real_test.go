package check

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

// TestHelperProcessBigSecret is not a test. The runner executes the test
// binary itself with this test selected and AF_CHECK_HELPER set. The
// bigstraddle mode prints two mebibytes of output with a registered secret
// straddling byte 1<<20: thirty bytes of the secret end at the cut and ten
// continue past it. A redactor that truncates at 1 MiB keeps the first
// fragment raw and loses the rest.
func TestHelperProcessBigSecret(t *testing.T) {
	if os.Getenv("AF_CHECK_HELPER") != "1" {
		return
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	if len(args) < 2 || args[0] != "bigstraddle" {
		os.Exit(2)
	}
	secret := args[1]
	const at = 1 << 20
	fmt.Print(strings.Repeat("a", at-30))
	fmt.Print(secret)
	fmt.Print(strings.Repeat("a", at-10))
	os.Exit(1)
}

// bigSecretSpec is a Spec that runs this test binary in bigstraddle mode.
func bigSecretSpec(name string, secret string) Spec {
	return Spec{
		Name:       name,
		Command:    os.Args[0],
		Args:       append([]string{"-test.run=^TestHelperProcessBigSecret$", "--", "bigstraddle"}, secret),
		Timeout:    time.Minute,
		ExpectExit: 0,
	}
}

// straddleSecret is a forty byte, random-looking value with no credential
// shape, so only exact registration can catch it.
func straddleSecret() string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	var b strings.Builder
	b.Grow(40)
	for i := 0; i < 40; i++ {
		b.WriteByte(alphabet[(i*13+7)%len(alphabet)])
	}
	return b.String()
}

// A real host check prints a multi-mebibyte capture. The runner scrubs the
// whole capture before anything is cut, so a registered secret straddling the
// 1 MiB offset must vanish from Output and Detail alike. The falsification
// arm runs the same check with the old redactor and proves the fragment
// leaked, both at the scrub level and in the report.
func TestRun_SecretStraddlingTheMiBIsNotLeaked(t *testing.T) {
	t.Parallel()
	real := redact.New()
	secret := straddleSecret()
	require.True(t, real.Register(secret))

	const at = 1 << 20
	rawCapture := strings.Repeat("a", at-30) + secret + strings.Repeat("a", at-10)
	require.Equal(t, 2<<20, len(rawCapture))
	firstFragment := secret[:8]
	lastFragment := secret[len(secret)-8:]

	blobbed := runner(t)
	blobbed.Redact = real.Blob
	res := one(t, blobbed, bigSecretSpec("straddle", secret))
	require.Equal(t, VerdictFail, res.Verdict, res.Detail)
	for _, text := range []string{res.Output, res.Detail} {
		require.NotContains(t, text, secret)
		require.NotContains(t, text, firstFragment)
		require.NotContains(t, text, lastFragment)
	}
	require.Contains(t, res.Output, "[a line of", "the oversized line must be fail-closed withheld")
	require.NotContains(t, res.Output, "[truncated]")

	// The old redactor truncates at 1 MiB: the first fragment survives raw
	// in the full capture.
	leaky := runner(t)
	leaky.Redact = real.String
	require.Contains(t, leaky.scrub(rawCapture), firstFragment,
		"String must leak the fragment before the cut in the full capture")

	res2 := one(t, leaky, bigSecretSpec("leaky", secret))
	require.Equal(t, VerdictFail, res2.Verdict, res2.Detail)
	require.Contains(t, res2.Output, firstFragment,
		"the leaked fragment must reach the report with the old redactor")
	require.NotContains(t, res2.Detail, firstFragment,
		"Detail is the engine's reason only and never holds printed output")

	clean := blobbed.scrub(rawCapture)
	require.NotContains(t, clean, secret)
	require.NotContains(t, clean, firstFragment)
	require.NotContains(t, clean, lastFragment)
}

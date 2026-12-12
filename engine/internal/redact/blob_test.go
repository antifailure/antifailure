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
	// awsKey is a made-up AWS access key id, matched by the aws-access-key-id rule.
	line := strings.Repeat("a", 1<<20) + " " + awsKey + " " + strings.Repeat("z", 20)
	got := r.Blob(line)
	require.NotContains(t, got, awsKey, "a pattern secret past the cut must not leak")
	require.Equal(t, fmt.Sprintf("[a line of %d bytes was withheld]", len(line)), got)
}

func TestBlob_EmptyInput(t *testing.T) {
	t.Parallel()
	require.Equal(t, "", redact.New().Blob(""))
}

// A key name on one line and its value on the next is one credential. Each
// line alone is harmless, so a line by line pass leaves the value in place,
// while the rule over the whole text matches it, because the assignment rule
// allows whitespace, newlines included, between the colon and the value.
func TestBlob_KeyAndValueOnAdjacentLines(t *testing.T) {
	t.Parallel()
	r := redact.New()
	key := "deploy_api_secret:"
	value := "Zk9x2Lmq7Rv4Tp8Wn3Yb"
	input := key + "\n" + value + "\n"

	require.NotContains(t, r.String(input), value, "String over both lines redacts the value")
	require.Equal(t, value, r.String(value), "the value line alone is not a credential")

	got := r.Blob(input)
	require.NotContains(t, got, value, "Blob must match the rule across the newline")
	require.Equal(t, key+"\n"+redact.Marker+"\n", got)
}

// A PEM private key is a block that spans many lines. Its body must go too,
// not only the BEGIN and END lines.
func TestBlob_PEMPrivateKeyBlockSpansLines(t *testing.T) {
	t.Parallel()
	r := redact.New()
	pem := "-----BEGIN RSA PRIVATE KEY-----\n" +
		"MIIEpAIBAAKCAQEAu1SU1LfVLPHCozMxH2Mo4lgOEePzNm0tRgeLezV6ffAt0gun\n" +
		"Vbc1dq8K3tlQhWe8ZoTm8p1x3nQ9\n" +
		"-----END RSA PRIVATE KEY-----\n"

	got := r.Blob(pem)
	require.Equal(t, redact.Marker+"\n", got)
	require.NotContains(t, got, "MIIEpAIB", "the key body must not survive")
	require.NotContains(t, got, "BEGIN", "the header must not survive")
}

// A registered secret that straddles byte 1<<20 of the whole text, on a short
// line, is removed by the exact pass, which runs over the whole text.
func TestBlob_RegisteredSecretStraddlingTheOffsetOfTheWholeText(t *testing.T) {
	t.Parallel()
	r := redact.New()
	secret := fortyCharSecret()
	require.True(t, r.Register(secret))

	// The newline sits just before the secret, so the secret is its own line,
	// short enough to be scanned, and its middle is exactly at 1<<20.
	input := strings.Repeat("a", (1<<20)-21) + "\n" + secret + "\ntail\n"
	require.Equal(t, 1<<20, strings.Index(input, secret)+20)

	got := r.Blob(input)
	require.NotContains(t, got, secret)
	require.NotContains(t, got, secret[:8], "the fragment before the cut must not survive")
	require.NotContains(t, got, secret[len(secret)-8:], "the fragment after the cut must not survive")
	require.True(t, strings.HasSuffix(got, "\ntail\n"))
}

// An ordinary file of short lines, three mebibytes in all, is processed in one
// pass. A token written near its end is removed, and the lines before it are
// kept as they were, which shows the file was scanned and not withheld.
func TestBlob_LongOrdinaryFileWithSecretLate(t *testing.T) {
	t.Parallel()
	r := redact.New()
	token := "gh" + "p_" + "abcdefghijklmnopqrstuvwxyz0123456789"

	var b strings.Builder
	for i := 0; b.Len() < 3<<20; i++ {
		fmt.Fprintf(&b, "step %d: copied the ordinary file\n", i)
	}
	b.WriteString("export GH=" + token + "\n")
	b.WriteString("done\n")
	input := b.String()
	require.Greater(t, len(input), 3<<20)

	got := r.Blob(input)
	require.NotContains(t, got, token, "the late secret must be removed")
	require.Contains(t, got, "step 0: copied the ordinary file\n", "early lines are scanned, not withheld")
	require.NotContains(t, got, "withheld", "no line here is past the 1 MiB window")
	require.True(t, strings.HasSuffix(got, "export GH="+redact.Marker+"\ndone\n"))
}

// A key whose line ends in a colon, followed by a nested key and its value on
// the next line. The key "secrets" must not take "database_password" as its
// value, which would leave the real value in place. The nested key and value
// sit on one line, so the per-line pass removes the value and the key stays.
func TestBlob_NestedAssignmentKeepsKeyAndRemovesValue(t *testing.T) {
	t.Parallel()
	r := redact.New()
	input := "secrets:\n  database_password: VALUE123456789\n"

	got := r.Blob(input)
	require.Equal(t, "secrets:\n  database_password: [redacted]\n", got)
	require.NotContains(t, got, "VALUE123456789", "the value must not survive")
	require.Contains(t, got, "database_password", "the key name stays readable")
	require.Contains(t, got, "secrets:", "the outer key name stays readable")
}

// A key with an equals sign, followed by a second key and a quoted value on
// the next line. The first key must not capture the second key's name.
func TestBlob_NestedEqualsAssignmentRemovesQuotedValue(t *testing.T) {
	t.Parallel()
	r := redact.New()
	input := "API_TOKEN=\nDATABASE_PASSWORD=\"VALUE123456789\"\n"

	got := r.Blob(input)
	require.Equal(t, "API_TOKEN=\nDATABASE_PASSWORD=\""+redact.Marker+"\"\n", got)
	require.NotContains(t, got, "VALUE123456789", "the quoted value must not survive")
	require.Contains(t, got, "API_TOKEN=", "the first key name stays readable")
	require.Contains(t, got, "DATABASE_PASSWORD=", "the second key name stays readable")
}

// A key followed by a second key on the next line, with the real value on the
// line after that. Skipping the second key as a value must not skip the pair
// it starts, so the value is still removed.
func TestBlob_KeyOverKeyOverValueRemovesTheValue(t *testing.T) {
	t.Parallel()
	r := redact.New()
	input := "password:\ntoken:\nVALUE123456789\n"

	got := r.Blob(input)
	require.NotContains(t, got, "VALUE123456789", "the value two lines down must not survive")
	require.Equal(t, "password:\ntoken:\n"+redact.Marker+"\n", got)
}

// A PEM private key block with ordinary lines before and after it, passed
// straight to Blob. The block goes, the lines around it stay.
func TestBlob_PEMBlockBetweenOrdinaryLines(t *testing.T) {
	t.Parallel()
	r := redact.New()
	input := "before the key\n" +
		"-----BEGIN RSA PRIVATE KEY-----\n" +
		"MIIEpAIBAAKCAQEAu1SU1LfVLPHCozMxH2Mo4lgOEePzNm0tRgeLezV6ffAt0gun\n" +
		"-----END RSA PRIVATE KEY-----\n" +
		"after the key\n"

	got := r.Blob(input)
	require.Equal(t, "before the key\n"+redact.Marker+"\nafter the key\n", got)
	require.NotContains(t, got, "MIIEpAIB", "the key body must not survive")
	require.NotContains(t, got, "BEGIN", "the header must not survive")
}

// A padded base64 value on the line after a secret key ends in "=". The
// padding must not make the value look like a key, so it is removed.
func TestBlob_PaddedBase64OnTheLineAfterASecretKeyIsRemoved(t *testing.T) {
	t.Parallel()
	r := redact.New()
	value := "Zk9x2Lmq" + "7Rv4Tp8Wn3Yb" + "="
	input := "api_token:\n" + value + "\n"

	got := r.Blob(input)
	require.NotContains(t, got, value, "the padded value must not survive")
	require.NotContains(t, got, "Zk9x2Lmq", "a fragment of the padded value must not survive")
	require.Equal(t, "api_token:\n"+redact.Marker+"\n", got)
}

// An id:secret pair on the line after a secret key. The id has no secret
// keyword, so it is a credential, and the secret after its colon goes with it.
func TestBlob_IdColonSecretOnTheLineAfterASecretKeyIsRemoved(t *testing.T) {
	t.Parallel()
	r := redact.New()
	id := "idq" + "7rtb" + "n4kz" + "9"
	value := "Zk9x2Lmq" + "7Rv4Tp8Wn3Yb"
	input := "client_secret:\n" + id + ":" + value + "\n"

	got := r.Blob(input)
	require.NotContains(t, got, value, "the secret after the colon must not survive")
	require.Equal(t, "client_secret:\n"+redact.Marker+"\n", got)
}

// A key whose value is another key, which in turn has its value on the line
// after. The middle key must not hide the pair it begins, and both key names
// stay readable.
func TestBlob_ChainedKeysRemoveTheValueAndKeepBothNames(t *testing.T) {
	t.Parallel()
	r := redact.New()
	value := "Zk9x2Lmq" + "7Rv4Tp8Wn3Yb"
	input := "api_key:\nclient_secret:\n" + value + "\n"

	got := r.Blob(input)
	require.NotContains(t, got, value)
	require.Equal(t, "api_key:\nclient_secret:\n"+redact.Marker+"\n", got)
	require.Contains(t, got, "api_key:")
	require.Contains(t, got, "client_secret:")
}

// The libpq form: password= on one line, a second key on the next, and the
// value after that. The second key must not hide the value.
func TestBlob_PasswordEqualsChainedToTokenRemovesTheValue(t *testing.T) {
	t.Parallel()
	r := redact.New()
	value := "Zk9x2Lmq" + "7Rv4Tp8Wn3Yb"
	input := "password=\ntoken=\n" + value + "\n"

	got := r.Blob(input)
	require.NotContains(t, got, value)
	require.Equal(t, "password=\ntoken=\n"+redact.Marker+"\n", got)
	require.Contains(t, got, "password=")
	require.Contains(t, got, "token=")
}

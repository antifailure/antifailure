package invariant

import (
	"encoding/hex"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

const hexSecret = "correct-horse-battery-staple"

func hexRedactor(t *testing.T) *redact.Redactor {
	t.Helper()
	red := redact.New()
	require.True(t, red.Register(hexSecret))
	return red
}

func TestQuote_ASecretInHexIsMarked(t *testing.T) {
	red, spelled := hexRedactor(t), hex.EncodeToString([]byte("x"+hexSecret+"y"))
	for name, in := range map[string]string{
		"bytea": `\x` + spelled, "upper case": strings.ToUpper(spelled), "in json": `{"token": "\\x` + spelled + `"}`,
		"a digit before it": "7" + spelled, "a digit after it": spelled + "7",
		"divided by a sign nobody sees": spelled[:21] + "\u200b" + spelled[21:],
	} {
		out := Quote(in, 500, red)
		require.Contains(t, out, redact.Marker, name)
		require.NotContains(t, strings.ToLower(out), hex.EncodeToString([]byte(hexSecret))[4:20], name)
	}
	for _, in := range []string{"d41d8cd98f00b204e9800998ecf8427e", "2026122512", "order 12345678 of 87654321"} {
		require.Equal(t, in, Quote(in, 500, red), "ordinary hex stays")
	}
}

func TestCell_HexThatTheServerCutIsWithheld(t *testing.T) {
	red := hexRedactor(t)
	const ahead = 256
	long := strings.Repeat("a b ", 1256/4)
	half := hex.EncodeToString([]byte(hexSecret))[:40]
	require.Equal(t, Withheld, cell(long[:1000+ahead-len(half)]+half, ahead, red))
	require.NotEqual(t, Withheld, cell(long[:1000+ahead], ahead, red))
}

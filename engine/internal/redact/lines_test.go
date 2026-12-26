package redact_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
)

func TestRegister_ALineOfALongerSecretIsMatchedAlone(t *testing.T) {
	r := redact.New()
	require.True(t, r.Register("-----BEGIN CERTIFICATE-----\n  a-line-long-enough-4711  \r\nshort\n-----END CERTIFICATE-----"))
	require.Equal(t, "x "+redact.Marker+" y", r.String("x a-line-long-enough-4711 y"))
	require.Equal(t, "short", r.String("short"), "a short line is ordinary text")
	require.Equal(t, "-----BEGIN CERTIFICATE-----", r.String("-----BEGIN CERTIFICATE-----"))
}

func TestPrivateKeys(t *testing.T) {
	const key = "-----BEGIN EC PRIVATE KEY-----\nabc\n-----END EC PRIVATE KEY-----"
	require.Equal(t, "a "+redact.KeyMarker+" b", redact.PrivateKeys("a "+key+" b"))
	require.Equal(t, "a "+redact.KeyMarker, redact.PrivateKeys("a "+strings.TrimSuffix(key, "-----END EC PRIVATE KEY-----")))
	require.Equal(t, "-----BEGIN PUBLIC KEY-----", redact.PrivateKeys("-----BEGIN PUBLIC KEY-----"))
}

func TestLines_AKeyOnOneLineEndsThere(t *testing.T) {
	l := redact.NewLines(redact.New().String)
	got, _ := l.Next(`{"key":"-----BEGIN PRIVATE KEY-----\nabc\n-----END PRIVATE KEY-----\n","at":1}`)
	require.NotContains(t, got, "abc")
	next, _ := l.Next("ordinary")
	require.Equal(t, "ordinary", next)

	got, _ = l.Next(`{"key":"-----BEGIN PRIVATE KEY-----\nabc`)
	require.NotContains(t, got, "abc")
	next, _ = l.Next("still the key")
	require.Equal(t, redact.KeyMarker, next)
}

// A digest is as long as a line of a key and is not one.
func TestLines_ADigestIsNotAKey(t *testing.T) {
	line := "pulled sha256 " + strings.Repeat("0a1b2c3d", 8)
	got, _ := redact.NewLines(redact.New().String).Next(line)
	require.Equal(t, line, got)
}

func TestRegister_AValueIsFoundInALineThatWasMadePlain(t *testing.T) {
	r := redact.New()
	require.True(t, r.Register("left-half\tright-half"))
	require.True(t, r.Register("one line of it\tand more\nsecond line of\u200b it here"))
	for _, line := range []string{"x left-half\tright-half", "x one line of it\tand more", "x second line of\u200b it here"} {
		got, _ := redact.NewLines(r.String).Next(line)
		require.Equal(t, "x "+redact.Marker, got)
	}
}

func TestLines_TextBesideAKeyThatEndsIsDropped(t *testing.T) {
	const begin, end = "-----BEGIN PRIVATE KEY-----", "-----END PRIVATE KEY-----"
	l := redact.NewLines(redact.New().String)
	_, _ = l.Next(begin)
	got, orphan := l.Next("c2hvcnQ=" + end + begin)
	require.Equal(t, redact.KeyMarker+redact.KeyMarker, got)
	require.False(t, orphan)
	got, _ = l.Next("still the key")
	require.Equal(t, redact.KeyMarker, got)
	got, _ = l.Next(end + " and on")
	require.Equal(t, redact.KeyMarker+" and on", got)

	_, orphan = redact.NewLines(redact.New().String).Next("c2hvcnQ=" + end + begin)
	require.True(t, orphan, "the line before belonged to the first key")
}

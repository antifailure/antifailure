package manifest

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A client sends a name with other letters in its xn-- form, so a rule written with the
// letters would match nothing. It is refused, and the refusal has the form to write.
func TestARuleHostWithOtherLettersIsRefusedWithItsPlainForm(t *testing.T) {
	t.Parallel()
	for host, hint := range map[string]string{
		"b\u00fccher.example":        "Write it as xn--bcher-kva.example,",
		"*.b\u00fccher.example:443":  "Write it as *.xn--bcher-kva.example:443,",
		"\uff41pi.example.com":       "Write it as api.example.com,",
		"api\u3002example.com":       "Write it as api.example.com,",
		"[api.example.com]":          "Use a hostname",
		"api.example.com..":          "Use a hostname",
		"deploy:b\u00fc@example.com": "Use a hostname",
		"b\u00fccher.example:99999":  "Use a hostname",
		"[2001:db8::5]":              "Use a hostname",
	} {
		v := &validator{}
		v.egress(&schema.Manifest{Egress: &schema.Egress{Rules: []schema.EgressRule{{Host: host, Mode: schema.ModeBlock}}}})
		require.Len(t, v.problems, 1, host)
		require.Contains(t, v.problems[0].Message, "is not a valid hostname", host)
		require.Contains(t, v.problems[0].Hint, hint, host)
	}
	for _, host := range []string{"xn--bcher-kva.example", "api.example.com", "2001:db8::5", "[2001:db8::5]:443", "*.example.com"} {
		v := &validator{}
		v.egress(&schema.Manifest{Egress: &schema.Egress{Rules: []schema.EgressRule{{Host: host, Mode: schema.ModeBlock}}}})
		require.Empty(t, v.problems, host)
	}
}

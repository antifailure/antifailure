package secrets_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// A key issued by an AI vendor or tool is never made up, wherever the vendor word
// sits in the name.
func TestSynthesizable_AIToolKeysAreNeverGenerated(t *testing.T) {
	for _, name := range []string{
		"KEY_CLAUDE_TOKEN", "CLAUDE_API_SECRET", "CURSOR_TOKEN", "APP_CURSOR_SECRET",
		"CODEX_SECRET", "APP_CODEX_TOKEN", "ANTHROPIC_SECRET", "MY_ANTHROPIC_TOKEN",
	} {
		require.False(t, secrets.Synthesizable(name), "%s is a vendor key and must not be generated", name)
	}
	for _, word := range []string{"CLAUDE", "CURSOR", "CODEX"} {
		require.True(t, secrets.IsThirdPartyWord(word), "%s is a third party word", word)
	}
}

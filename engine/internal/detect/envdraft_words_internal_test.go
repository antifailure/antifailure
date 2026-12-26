package detect

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The reason a credential is left unset says what happens to calls to its
// vendor in words, not in the manifest's spelling of the rule: "are blocked",
// never "are block".
func TestUnsetCredentialWhy_SaysWhatTheModeDoesInWords(t *testing.T) {
	t.Parallel()
	for mode, want := range map[schema.Mode]string{
		schema.ModeBlock:   "Stripe credential: environment calls to it are blocked, so the application gets no key",
		schema.ModeMock:    "Stripe credential: environment calls to it are answered from a mock, so the application gets no key",
		schema.ModeAllow:   "Stripe credential: environment calls to it are allowed through, so the application gets no key",
		schema.ModeSandbox: "Stripe credential: environment calls to it are sent to the provider's sandbox, so the application gets no key",
		schema.ModeEmulate: "Stripe credential: environment calls to it are answered by an emulator inside the environment, so the application gets no key",
		schema.ModeCapture: "Stripe credential: environment calls to it are captured into the inbox, so the application gets no key",
		schema.ModeSynth:   "Stripe credential: environment calls to it are answered by a model, so the application gets no key",
	} {
		d := &envDraft{m: &schema.Manifest{Egress: &schema.Egress{
			Rules: []schema.EgressRule{{Host: "api.stripe.com", Mode: mode}},
		}}}
		got := d.unsetCredentialWhy("Stripe", &ThirdParty{Name: "Stripe", Hosts: []string{"api.stripe.com"}})
		require.Equal(t, want, got, "mode %s", mode)
	}
}

// A credential whose vendor has no rule is blocked, and says so.
func TestUnsetCredentialWhy_NoRuleReadsBlocked(t *testing.T) {
	t.Parallel()
	d := &envDraft{m: &schema.Manifest{}}
	require.Equal(t,
		"Azure credential: environment calls to it are blocked, so the application gets no key",
		d.unsetCredentialWhy("Azure", nil))
}

// Every mode a rule can have has its own words, so a mode added later and not
// given any shows up here rather than as "are synth" in somebody's terminal.
func TestCallsAre_EveryModeHasWordsOfItsOwn(t *testing.T) {
	t.Parallel()
	seen := map[string]schema.Mode{}
	for _, mode := range schema.AllModes() {
		got := callsAre(mode)
		require.NotEqual(t, string(mode), got, "mode %s is printed as its own name", mode)
		require.NotContains(t, got, "handled as", "mode %s has no words of its own", mode)
		if other, dup := seen[got]; dup {
			t.Fatalf("modes %s and %s read the same: %q", other, mode, got)
		}
		seen[got] = mode
	}
}

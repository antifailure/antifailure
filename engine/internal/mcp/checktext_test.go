package mcp

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
)

// Holding text back must not leave an agent with nothing. A rule without words of
// its own is safe and unhelpful, so it is written down here.
func TestTextFor_EveryRuleInTheCodeHasWordsOfItsOwn(t *testing.T) {
	t.Parallel()
	for rule, from := range rulesInTheCode(t) {
		text, known := textFor(rule)
		require.True(t, known, "%s, from %s, has no text in checktext.go", rule, from)
		require.NotEmpty(t, text.says, rule)
		require.NotEmpty(t, text.do, rule)
	}
	_, known := textFor("made_up_tomorrow")
	require.False(t, known)
}

func TestGapTexts_CoverEveryKind(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{
		report.GapSkipped, report.GapStopped, report.GapUnfinished, report.GapNotCompared, report.GapNeverRan, report.GapNoWorkflow,
		report.GapWorkflow, report.GapFlaky, report.GapCheck, report.GapInvariant, report.GapLoad, report.GapExploration,
		report.GapMasking, report.GapChaos, report.GapFault, report.GapFinding, report.GapNote,
		report.GapOldRunner,
	} {
		require.NotEmpty(t, gapTexts[kind].says, kind)
		require.NotEmpty(t, gapTexts[kind].do, kind)
	}
	require.Len(t, gapTexts, 18)
}

func TestPlaceOf_KeepsTheUsefulPlaces(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ rule, where, want string }{
		{"migration_lock", "public.orders", "public.orders"},
		{"migration_rewrite", "orders, lines", "orders, lines"},
		{"egress_surprise", "api.stripe.com", "api.stripe.com"},
		{"service.crashed", "worker", "worker"},
		{"ui.blank", "/members/{id}", "/members/{id}"},
		{"security.authz.idor", "GET /api/orders/{id}", "GET /api/orders/{id}"},
		{"review.security", "api/src/pay.ts:41", "api/src/pay.ts:41"},
		{"ui.blank", "/members?who=dana", withheldName},
		{"migration_lock", "/members", withheldName},
		{"made_up", "GET /x", withheldName},
	} {
		require.Equal(t, c.want, placeOf(c.rule, c.where), "%s %s", c.rule, c.where)
	}
}

func TestLocalURL_IsAnAddressAndNothingElse(t *testing.T) {
	t.Parallel()
	require.Equal(t, "http://127.0.0.1:4100", localURL("http://127.0.0.1:4100/ignore?x=1#y"))
	require.Equal(t, "https://shop.example.test", localURL("https://dana@shop.example.test/"))
	require.Empty(t, localURL("javascript:alert(1)"))
}

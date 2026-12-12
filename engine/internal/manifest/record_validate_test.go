package manifest_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Recording is opt in per host, and only on the two modes that make a real
// call. The refusal names the mode it found and the two ways out, because a
// reader who set record on a mock rule wants to know which of the two they
// meant.

func TestParse_AcceptsRecordOnAllowAndSandbox(t *testing.T) {
	t.Parallel()
	for _, body := range []string{
		emulateBase + "    - host: api.example.test\n      mode: allow\n      record: true\n",
		emulateBase + "    - host: api.example.test\n      mode: sandbox\n      credential: API_KEY\n      record: true\n",
	} {
		m := mustParse(t, body)
		require.True(t, m.Egress.Rules[0].Record)
	}
}

func TestParse_LeavesRecordOffWhenTheRuleDoesNotAskForIt(t *testing.T) {
	t.Parallel()
	m := mustParse(t, emulateBase+"    - host: api.example.test\n      mode: allow\n")
	require.False(t, m.Egress.Rules[0].Record, "nothing is recorded unless a rule asks")
}

func TestParse_RefusesRecordOnEveryOtherMode(t *testing.T) {
	t.Parallel()
	for _, mode := range otherModes(schema.ModeAllow) {
		if mode == schema.ModeSandbox {
			continue
		}
		mode := string(mode)
		t.Run(mode, func(t *testing.T) {
			t.Parallel()
			body := emulateBase + "    - host: api.example.test\n      mode: " + mode + "\n      record: true\n"
			if mode == string(schema.ModeEmulate) {
				body += "      emulator: localstack\n"
			}
			msg := messages(problems(t, mustFail(t, body)))
			require.Contains(t, msg,
				"Recording keeps a copy of a real response, so the rule must make a real call, and this rule is "+mode+".")
			require.Contains(t, msg, "Use mode allow or sandbox for the rule that records, or remove record: true.")
		})
	}
}

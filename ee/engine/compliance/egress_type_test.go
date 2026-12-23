// Not MIT. Covered by the Antifailure Enterprise License; see ee/LICENSE.md.

package compliance

// The name an egress decision is stored under.
//
// The engine calls the event egress.decision. It does not arrive under that
// name: the engine's control plane sink translates it on the way out, and the
// control plane stores what it was sent, so the row in `events` says
// network.decision. The reader asked for egress.decision and found nothing in
// any real installation, so the egress control read "no egress decisions
// reached the control plane in this period" about organizations whose console
// was showing them. The seed this package's database test runs on inserted its
// rows under the engine's name by hand, and asserted nothing about them.
//
// Three files in three places have to agree, and two of them are not in this
// module, so the first test reads them.

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestEgressDecisionsAreReadUnderTheNameTheControlPlaneStores(t *testing.T) {
	root := filepath.Join("..", "..", "..")

	// What the engine sends an egress decision as.
	sink, err := os.ReadFile(filepath.Join(root, "engine", "internal", "controlplane", "sink.go"))
	if err != nil {
		t.Skipf("skipped: the engine's control plane sink is not in this checkout: %v", err)
	}
	mapped := regexp.MustCompile(`string\(events\.EgressDecision\):\s*"([^"]+)"`).FindSubmatch(sink)
	require.NotNil(t, mapped,
		"the engine's sink no longer maps egress.decision to a control plane type, so "+
			"this test cannot say what the control plane stores it as")
	stored := string(mapped[1])

	require.Contains(t, egressDecisionTypes, stored,
		"the engine sends an egress decision as %q and the control plane stores what it is "+
			"sent, so a reader that does not ask for that name finds no decisions at all", stored)

	// And that the control plane agrees it is a type it knows, which is the
	// list its own network page is built on.
	ingest, err := os.ReadFile(filepath.Join(root, "web", "apps", "api", "src", "ingest.ts"))
	if err != nil {
		t.Skipf("skipped: the control plane's ingest is not in this checkout: %v", err)
	}
	require.Contains(t, string(ingest), "'"+stored+"'",
		"the control plane's ingest does not list %q among the event types it understands", stored)
}

func TestEgressDecisionsTheControlPlaneStoredAreCounted(t *testing.T) {
	// Against a real control plane: four decisions seeded under the stored
	// name, three of them refusals, one of those made under an allow rule.
	c := plane(t)
	e := c.gather(t, c.seed.CleanOrgID)

	require.Equal(t, 4, e.Egress.Decisions,
		"the reader found none of the decisions the control plane stored")
	require.Equal(t, 3, e.Egress.Blocked)
	require.Equal(t, 1, e.Egress.BlockedByHost["api.openai.com"])
	require.Equal(t, 1, e.Egress.BlockedByHost["metrics.example.test"])
	require.Equal(t, 1, e.Egress.BlockedByHost["uploads.example.test"],
		"a request the proxy refused under an allow rule was not counted as refused")
}

func TestARefusalIsReadFromWhetherTheRequestWasAllowed(t *testing.T) {
	// The proxy refuses some requests under a rule whose mode is not block:
	// one carrying a live credential, a mock with no fixture, a synth with no
	// model. The decision says so in allowed, and that is what is counted.
	require.True(t, refused("allow", "false"))
	require.True(t, refused("mock", "false"))
	require.False(t, refused("sandbox", "true"))
	require.False(t, refused("allow", "true"))
	// A decision stored without allowed is read from its mode, as before.
	require.True(t, refused("block", ""))
	require.False(t, refused("allow", ""))
}

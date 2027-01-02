package cli

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
)

func TestTrafficAfterLateEvidence(t *testing.T) {
	tree := runTree{plan: checkPlan{AutomaticLoad: true}, run: &report.Run{}}
	require.Empty(t, tree.trafficReason(followUp{}, false, false))
	require.Contains(t, tree.trafficReason(followUp{}, true, false), "faults")
	require.Contains(t, tree.trafficReason(followUp{}, false, true), "interface")
	tree.run.Migration = &report.Migration{Interrupted: true}
	require.Contains(t, tree.trafficReason(followUp{}, false, false), "migration")
	require.Equal(t, "earlier failure", tree.trafficReason(followUp{skipTraffic: "earlier failure"}, true, true))
	tree.plan.AutomaticLoad = false
	require.Empty(t, tree.trafficReason(followUp{}, true, true))
	require.Len(t, tree.run.Decisions, 4)
}

package cli

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestJourneyChangeOrderKeepsConsumers(t *testing.T) {
	for _, file := range []string{"infra/gateway.tf", "gateway.json", "gateway/timeout.yaml"} {
		f := newFakeCopy(file)
		f.m = &schema.Manifest{Checks: []schema.Check{
			{Name: "queue-worker", Args: []string{"--af-journey-v1"}},
			{Name: "gateway-orders", Args: []string{"--af-journey-v1"}},
		}}
		_, out, err := afTest(t, context.Background(), f, CheckOptions{})
		require.NoError(t, err)
		require.Equal(t, []string{"check gateway-orders", "check queue-worker"}, f.calls, file)
		require.Contains(t, out.Run.Decisions[0].Action, "gateway-orders")
		f.calls = nil
		_, _, err = afTest(t, context.Background(), f, CheckOptions{Scope: "feature:queue"})
		require.NoError(t, err)
		require.Equal(t, []string{"check queue-worker"}, f.calls)
	}
}

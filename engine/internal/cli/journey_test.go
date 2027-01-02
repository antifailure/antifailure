package cli

import (
	"context"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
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

func TestCommandFailureChangesFollowUp(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.m.Checks = []schema.Check{{Name: "worker", Command: "true"}}
	f.checkSays = "private"
	_, out, err := afTest(t, t.Context(), f, CheckOptions{})
	require.Error(t, err)
	require.True(t, f.didIt("queries"))
	require.NotContains(t, fmt.Sprint(out.Run.Decisions), "private")
	require.Contains(t, fmt.Sprint(out.Run.Decisions), "a command check failed")
}

func TestCommandQueriesIncludePriorWrite(t *testing.T) {
	f := newFakeCopy("app/main.go")
	f.results[0].Requests = []env.ObservedRequest{{Method: "POST"}}
	f.m.Checks = []schema.Check{{Name: "worker", Command: "true"}}
	f.checkSays = "failed"
	_, _, err := afTest(t, t.Context(), f, CheckOptions{})
	require.Error(t, err)
	require.Contains(t, fmt.Sprint(f.calls), "check worker queries")
}

func TestCommandOnlyFeedback(t *testing.T) {
	f := newFakeCopy("worker/config.yaml")
	f.m = &schema.Manifest{Checks: []schema.Check{{Name: "worker", Command: "false"}, {Name: "consumer", Command: "true", Inputs: []string{"src/**"}}}}
	f.checkSays = "failed"
	_, out, err := afTest(t, t.Context(), f, CheckOptions{})
	require.Error(t, err)
	require.True(t, f.checksFresh)
	require.Contains(t, fmt.Sprint(out.Run.Decisions), "Run remaining checks without saved passes")
	require.Equal(t, []string{"check worker", "check consumer"}, f.calls)
}

func TestServiceJourneyWriteScope(t *testing.T) {
	tree := runTree{manifest: &schema.Manifest{Checks: []schema.Check{
		{Name: "order-receipts", Service: "worker", Args: []string{"--af-journey-v1"}},
		{Name: "order-host", Args: []string{"--af-journey-v1"}},
	}}}
	tasks := &env.TestReport{MustHappen: []env.MustHappenResult{
		{Name: "order-created", Happened: true},
		{Name: "orders-unrelated"},
	}}
	require.Empty(t, tree.serviceWrites(tasks), "existing rows without tasks have no write evidence")
	tasks.Results = []env.WorkflowResult{{Workflow: "order-submit"}}
	require.Equal(t, map[string]bool{"order-receipts": true}, tree.serviceWrites(tasks))
	tasks.MustHappen = append(tasks.MustHappen, env.MustHappenResult{Name: "order-event"})
	require.Equal(t, map[string]bool{"order-receipts": false}, tree.serviceWrites(tasks))
	tasks.MustHappen[0].Error = "unavailable"
	require.Empty(t, tree.serviceWrites(tasks))
}

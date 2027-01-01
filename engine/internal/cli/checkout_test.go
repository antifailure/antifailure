package cli

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestCheckoutEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, counts string
		held         bool
		problem      string
	}{
		{"correct", "1 | 0 | 0", true, ""},
		{"duplicate", "0 | 1 | 0", false, ""},
		{"unreadable", "0 | 0 | 1", false, "private database error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeCopy()
			f.m.Workflows = []schema.Workflow{{Name: "checkout"}}
			w := passing("checkout")
			w.Steps = []string{"Press Pay"}
			f.results = []env.WorkflowResult{w}
			f.asked.Invariants = []env.InvariantResult{{Name: "paid", Held: tc.held, Error: tc.problem}}
			out, err := afCI(t, t.Context(), f)
			md := out.Run.Comment()
			require.Contains(t, md, "| App | 1 | 0 | 0 |")
			require.Contains(t, md, "| Database | "+tc.counts+" |")
			require.NotContains(t, md, "private database error")
			if tc.name == "duplicate" {
				require.Error(t, err)
				require.Contains(t, md, "1. Press Pay")
				require.Contains(t, md, "Not ready to merge")
			} else {
				require.NotContains(t, md, "Press Pay")
			}
		})
	}
}

func TestCheckoutCancelledBeforeData(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	f := newFakeCopy()
	f.during = cancel
	out, err := afCI(t, ctx, f)
	require.Error(t, err)
	require.ErrorIs(t, out.stopped, context.Canceled)
	require.Contains(t, out.Run.Comment(), "Database check paid did not run: The run was cancelled.")
	require.Contains(t, out.Run.Comment(), "| Database | 0 | 0 | 1 |")
	require.True(t, f.didIt("down"))
}

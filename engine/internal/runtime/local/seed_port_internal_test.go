package local

import (
	"context"
	"fmt"
	"testing"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/stretchr/testify/require"
)

// A port taken by somebody else left the application without the buckets it
// declares, and the run went on.
func TestSeedForwarder_APortTakenBySomebodyElseIsTriedAgainOnAnother(t *testing.T) {
	d := newForwarderDaemon(t, 1)
	r := runtimeForPublishing(t)

	id, port, err := r.startSeedForwarder(context.Background(), "shop-main-1a2b3c", networks{inner: "inner", edge: "edge"}, "seed")
	require.NoError(t, err)
	require.Len(t, d.asked, 2)
	require.NotEqual(t, d.asked[0], d.asked[1], "the lost port is not asked for again")
	require.Equal(t, d.asked[1], fmt.Sprint(port), "the caller hears the port that was bound")
	require.Equal(t, d.held["seed"], fmt.Sprint(port))
	require.Contains(t, d.created, id)
	require.Len(t, d.created, 1, "the attempt that lost is removed")
}

func TestSeedForwarder_APortThatIsNeverFreeIsReported(t *testing.T) {
	d := newForwarderDaemon(t, dockerutil.PortRetries+1)
	r := runtimeForPublishing(t)

	_, _, err := r.startSeedForwarder(context.Background(), "shop-main-1a2b3c", networks{inner: "inner", edge: "edge"}, "seed")
	require.True(t, dockerutil.IsPortTaken(err), "%v", err)
	require.Len(t, d.asked, dockerutil.PortRetries+1)
	require.Empty(t, d.created)
}

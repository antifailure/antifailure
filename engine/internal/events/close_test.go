package events_test

import (
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/events"
)

// A command closes its bus on the way out while the goroutines that follow a
// build's output or the sidecar's decisions are still emitting. An emit that
// had already been let in used to put its event on a sink's queue after Close
// had closed that queue, and a send on a closed channel is a panic: the
// process died with a stack trace at the moment it was meant to exit cleanly.
//
// Scheduling decides which emit loses the race, so this runs the race enough
// times for one to lose it. What it asserts holds on every round: nothing
// panics, no event is delivered that Emit did not return, and none is
// delivered out of the order it was numbered in.
func TestBus_AnEmitThatRacesCloseNeitherPanicsNorArrivesOutOfOrder(t *testing.T) {
	const rounds, emitters, each = 200, 8, 200
	for round := 0; round < rounds; round++ {
		bus, _ := newTestBus(t)
		sink := events.NewMemorySink(0)
		bus.AddSink(sink)

		var wg sync.WaitGroup
		start := make(chan struct{})
		underway := make(chan struct{})
		emitted := make([]int, emitters)
		for g := 0; g < emitters; g++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for i := 0; i < each; i++ {
					// A zero event is what Emit returns once the bus is
					// closed, so it is how an emitter knows it was too late.
					if bus.Info("env", events.ArtifactStored, "stored").Seq != 0 {
						emitted[g]++
					}
					if g == 0 && i == each/8 {
						close(underway)
					}
				}
			}()
		}
		close(start)
		// Closed once the emitters are in full flow rather than before the
		// first of them has run, so that every round has emits in flight.
		<-underway
		require.NoError(t, bus.Close())
		wg.Wait()

		accepted := 0
		for _, n := range emitted {
			accepted += n
		}
		got := sink.Events()
		require.Len(t, got, accepted,
			"every event Emit accepted before Close is delivered, and nothing after it")
		for i, e := range got {
			require.Equal(t, uint64(i+1), e.Seq,
				"a sink receives events in the order they were numbered")
		}
	}
}

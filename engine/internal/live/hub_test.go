package live

import (
	"fmt"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

// A watcher stops listening while the runner is still talking: af watch ends
// its subscription the moment the run returns, and nothing waits for the
// goroutine that may still be reading the last frames and the done event off
// the socket. Publish used to copy the subscriber list, let go of the lock and
// only then send, so a subscription cancelled in between was a send on a
// closed channel, which is a panic even inside a select with a default, in the
// process that is about to print the verdict. Each publisher here recovers its
// own panic so the failure is a sentence and not a crashed test binary.
func TestHubPublishNeverSendsToASubscriberThatHasCancelled(t *testing.T) {
	h := NewHub()
	var panicked atomic.Value
	stop := make(chan struct{})

	var publishers sync.WaitGroup
	for range 4 {
		publishers.Add(1)
		go func() {
			defer publishers.Done()
			defer func() {
				if r := recover(); r != nil {
					// As a string, because a Value refuses a second Store of
					// a different type and a second publisher can panic too.
					panicked.Store(fmt.Sprint(r))
				}
			}()
			for {
				select {
				case <-stop:
					return
				default:
					h.Publish(Event{T: KindStep, Agent: "a", Seq: 1, Text: "step"})
					// Yielded after every event so that the cancels below get the
					// lock between publishes. Publishers that spin keep it to
					// themselves, and under the race detector, which CI always
					// runs, the rounds below then take about ten times as long.
					runtime.Gosched()
				}
			}
		}()
	}

	// With the sends outside the lock this fails within a few hundred rounds
	// on two cores or more, so the rest is margin.
	for range 2000 {
		sub, cancel := h.Subscribe()
		// Drained, so the subscription is one that is really being read from
		// when it is cancelled, as the watcher's is.
		done := make(chan struct{})
		go func() {
			for range sub {
			}
			close(done)
		}()
		cancel()
		<-done
		if panicked.Load() != nil {
			break
		}
	}
	close(stop)
	publishers.Wait()

	if r := panicked.Load(); r != nil {
		t.Fatalf("Publish panicked while a subscriber was cancelling: %v", r)
	}
}

// Cancelling twice is what a deferred cancel after an explicit one does, and
// the second must find nothing left to close.
func TestHubSubscriptionCancelIsSafeToCallTwice(t *testing.T) {
	h := NewHub()
	sub, cancel := h.Subscribe()
	h.Publish(Event{T: KindHello, Run: "r"})
	cancel()
	cancel()
	if ev, ok := <-sub; !ok || ev.Run != "r" {
		t.Fatalf("the event published before the cancel was lost: %+v, open %v", ev, ok)
	}
	if _, ok := <-sub; ok {
		t.Fatal("the channel was left open after its subscription was cancelled")
	}
	// And a publish after the cancel reaches nobody and breaks nothing.
	h.Publish(Event{T: KindHello, Run: "again"})
}

// Publish holds the lock while it sends, so a send that waited for a watcher
// would hold up far more than that watcher: every later event from the runner,
// and the very cancel that would let the watcher go, since that needs the same
// lock. A watcher that has stopped reading must cost it the events its buffer
// had no room for, and nothing else. Run in a bubble so that a Publish that
// waited is reported at once as a deadlock, rather than hanging the suite until
// its timeout.
func TestHubAWatcherThatStopsReadingHoldsNothingUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := NewHub()
		sub, cancel := h.Subscribe()
		// A few more than the subscription can buffer, and fewer than the hub
		// keeps per agent, so every one of them is still in the state after.
		published := cap(sub) + 10
		for i := range published {
			h.Publish(Event{T: KindStep, Agent: "a", Seq: i + 1, Text: "step"})
		}
		cancel()

		got := 0
		for range sub {
			got++
		}
		if got != cap(sub) {
			t.Fatalf("the watcher was sent %d events, want the %d its buffer holds and the rest dropped",
				got, cap(sub))
		}
		// What the watcher missed is still there for it to catch up from.
		if steps := len(h.Snapshot().Agents[0].Steps); steps != published {
			t.Fatalf("the state kept %d steps of the %d published", steps, published)
		}
	})
}

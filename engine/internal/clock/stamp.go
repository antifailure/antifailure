package clock

import (
	"math/rand/v2"
	"sync/atomic"
	"time"
)

// taken counts the stamps of this process. It starts anywhere, so that two processes
// that read the same time do not count alike.
var taken = func() *atomic.Uint32 {
	n := new(atomic.Uint32)
	n.Store(rand.Uint32()) //nolint:gosec // only to tell two processes apart, not a secret
	return n
}()

// Stamp is the time in nanoseconds as a name for something new. Two things that start
// together can read the same time, because on many machines it moves in steps. So the
// part below a millisecond is a count, and no two stamps of a process are the same.
func Stamp(c Clock) int64 {
	const count = int64(time.Millisecond)
	return c.Now().UnixNano()/count*count + int64(taken.Add(1))%count
}

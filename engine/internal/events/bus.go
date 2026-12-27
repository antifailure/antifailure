package events

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"sync/atomic"
	"time"

	"github.com/antifailure/antifailure/engine/internal/clock"
)

// Sink consumes events.
//
// A sink must not block for long. The bus gives each sink its own bounded
// queue and its own goroutine, so one slow sink cannot stall the others or the
// engine, but a sink that blocks forever will still fill its queue and start
// dropping.
type Sink interface {
	// Name identifies the sink in drop counters and error messages.
	Name() string
	// Deliver handles one event. An error is counted and reported through a
	// SinkDropped event; it never propagates back to the emitter, because the
	// engine's correctness does not depend on a log line being written.
	Deliver(ctx context.Context, e Event) error
	// Close flushes and releases the sink's resources.
	Close() error
}

// defaultQueueSize is how many events a sink may fall behind by before the bus
// starts dropping. It is sized so that a burst of build output or proxy
// decisions rides through a slow flush, and small enough that a dead sink
// cannot grow memory without bound.
const defaultQueueSize = 4096

// Bus fans events out to sinks.
//
// Emit never blocks. If a sink's queue is full the event is dropped for that
// sink and a counter is incremented; the counter surfaces in the dashboard and
// as a SinkDropped event, so a user sees "the log file fell behind by 812
// events" rather than an environment that mysteriously stalled.
type Bus struct {
	clock clock.Clock

	mu       sync.RWMutex
	sinks    []*sinkState
	closed   bool
	seqByEnv map[string]uint64

	// idFn produces event identifiers. It is injectable so that tests get
	// deterministic identifiers without a global random source.
	idFn func() string

	wg sync.WaitGroup
}

type sinkState struct {
	sink    Sink
	queue   chan Event
	dropped atomic.Uint64
	done    chan struct{}
	// queued counts events put on this sink's queue and handled counts the
	// ones its goroutine has finished with, delivered or not. Settle waits
	// for the second to reach the first.
	queued  atomic.Uint64
	handled atomic.Uint64
}

// Option configures a Bus.
type Option func(*Bus)

func WithIDFunc(f func() string) Option {
	return func(b *Bus) { b.idFn = f }
}

// NewBus returns a bus with no sinks.
func NewBus(c clock.Clock, opts ...Option) *Bus {
	b := &Bus{
		clock:    c,
		seqByEnv: make(map[string]uint64),
		idFn:     randomID,
	}
	for _, o := range opts {
		o(b)
	}
	return b
}

func randomID() string {
	var buf [12]byte
	// crypto/rand.Read is documented never to fail on any supported platform,
	// and an identifier is not a security boundary, so a failure here would be
	// a platform bug rather than something to propagate through every emit
	// call site in the engine.
	_, _ = rand.Read(buf[:])
	return "ev_" + hex.EncodeToString(buf[:])
}

// AddSink registers a sink and starts its delivery goroutine.
//
// Sinks added after events have been emitted do not receive the earlier ones;
// replay is the NDJSON reader's job, not the bus's.
func (b *Bus) AddSink(s Sink) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.closed {
		return
	}
	st := &sinkState{
		sink:  s,
		queue: make(chan Event, defaultQueueSize),
		done:  make(chan struct{}),
	}
	b.sinks = append(b.sinks, st)
	b.wg.Add(1)
	go b.run(st)
}

func (b *Bus) run(st *sinkState) {
	defer b.wg.Done()
	defer close(st.done)
	// A sink that panics must not take the engine with it. The panic becomes a
	// dropped event count and the sink stops; the alternative, a crashed
	// process because a log formatter hit a nil map, is strictly worse.
	defer func() {
		if r := recover(); r != nil {
			st.dropped.Add(1)
		}
	}()
	ctx := context.Background()
	for e := range st.queue {
		if err := st.sink.Deliver(ctx, e); err != nil {
			st.dropped.Add(1)
		}
		st.handled.Add(1)
	}
}

// Emit publishes an event. It never blocks and never returns an error.
func (b *Bus) Emit(env string, t Type, level Level, msg string, fields ...Field) Event {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return Event{}
	}
	b.seqByEnv[env]++
	e := Event{
		ID:    b.idFn(),
		TS:    b.clock.Now(),
		Env:   env,
		Seq:   b.seqByEnv[env],
		Type:  t,
		Level: level,
		Msg:   msg,
		Data:  fieldsToMap(fields),
	}
	// Queued before the lock is released, for two reasons. Close marks the bus
	// closed under this lock and then closes every queue, so an emit that was
	// let in and queued only after releasing the lock can send on a closed
	// channel, which is a panic in whichever goroutine is still emitting as
	// the command exits. And two emits that queue after releasing it can reach
	// a sink in the opposite order to their sequence numbers, which a reader
	// that only advances on a higher sequence takes for a stale event. The
	// send never blocks, so holding the lock across it costs nothing.
	defer b.mu.Unlock()

	for _, st := range b.sinks {
		select {
		case st.queue <- e:
			// Counted once it is on the queue. The sink may finish it before
			// this line runs, which only lets a concurrent Settle return a
			// moment sooner; any Settle called after this Emit returned
			// counts it.
			st.queued.Add(1)
		default:
			// The sink is behind. Dropping is deliberate: an environment must
			// not stall because a consumer is slow.
			st.dropped.Add(1)
		}
	}
	return e
}

// Info emits at info level.
func (b *Bus) Info(env string, t Type, msg string, fields ...Field) Event {
	return b.Emit(env, t, LevelInfo, msg, fields...)
}

// Warn emits at warn level.
func (b *Bus) Warn(env string, t Type, msg string, fields ...Field) Event {
	return b.Emit(env, t, LevelWarn, msg, fields...)
}

// Error emits at error level.
func (b *Bus) Error(env string, t Type, msg string, fields ...Field) Event {
	return b.Emit(env, t, LevelError, msg, fields...)
}

// Debug emits at debug level.
func (b *Bus) Debug(env string, t Type, msg string, fields ...Field) Event {
	return b.Emit(env, t, LevelDebug, msg, fields...)
}

// Drops reports how many events each sink has dropped, by sink name.
//
// The dashboard shows this and af status prints it, because a silent drop is
// indistinguishable from nothing having happened.
func (b *Bus) Drops() map[string]uint64 {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make(map[string]uint64, len(b.sinks))
	for _, st := range b.sinks {
		if n := st.dropped.Load(); n > 0 {
			out[st.sink.Name()] = n
		}
	}
	return out
}

// ResumeSequence continues an environment's numbering from a durable value.
//
// The counter is in memory, and one environment is the work of several
// commands: `af up`, `af test`, `af down`. Each is a process, each starts a new
// bus, and without this each would number its events from one. The control
// plane advances an environment's row only where last_sequence is behind the
// event's sequence, which is the correct out-of-order defence and which means
// the second command's events all arrive stale and change nothing. The row
// would sit at whatever state the first command left it in, permanently, while
// every event was accepted and stored. Nothing would look broken except the
// only thing anybody looks at.
//
// It only ever raises the counter. Lowering it would reissue numbers that have
// already been used, which is the failure this exists to prevent, so a caller
// that passes a stale value is ignored rather than obeyed. It is meant to be
// called before the first event is emitted; called later it takes effect from
// the next one, and the gap is visible rather than silent.
func (b *Bus) ResumeSequence(env string, from uint64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if from > b.seqByEnv[env] {
		b.seqByEnv[env] = from
	}
}

// Seq reports the last sequence number issued for an environment.
func (b *Bus) Seq(env string) uint64 {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.seqByEnv[env]
}

// Settle waits until every sink has finished with every event emitted before
// the call, or ctx ends.
//
// Emit only queues: each sink takes its events on a goroutine of its own. So a
// caller that emits and then asks a sink to flush can flush before the event
// has reached the sink, and the event misses the flush. That is what happened
// to the artifact.stored events the evidence upload emits just before it
// flushes the control plane sink: one of three was still on the bus. Settle is
// the barrier between the two. It does not stop the bus or close a sink, and a
// sink whose goroutine has stopped, which a panic does, is not waited for.
func (b *Bus) Settle(ctx context.Context) error {
	b.mu.RLock()
	sinks := b.sinks
	b.mu.RUnlock()
	for _, st := range sinks {
		target := st.queued.Load()
		for st.handled.Load() < target {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-st.done:
				target = 0
			case <-time.After(time.Millisecond):
			}
		}
	}
	return nil
}

// Close stops accepting events, drains every sink queue, and closes each sink.
//
// It reports the first close error, after attempting all of them, so that one
// failing sink does not leave the others open.
func (b *Bus) Close() error {
	b.mu.Lock()
	if b.closed {
		b.mu.Unlock()
		return nil
	}
	b.closed = true
	sinks := b.sinks
	b.mu.Unlock()

	for _, st := range sinks {
		close(st.queue)
	}
	b.wg.Wait()

	var firstErr error
	for _, st := range sinks {
		if err := st.sink.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

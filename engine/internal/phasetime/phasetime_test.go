package phasetime_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/phasetime"
)

var epoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// eventRecorder collects events from the recorder. The emit callback runs on
// whichever goroutine starts or finishes a phase, so the slice is guarded by
// a mutex.
type eventRecorder struct {
	mu    sync.Mutex
	ev    []phasetime.Event
	calls int
}

func (e *eventRecorder) handle(ev phasetime.Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.calls++
	e.ev = append(e.ev, ev)
}

func (e *eventRecorder) events() []phasetime.Event {
	e.mu.Lock()
	defer e.mu.Unlock()
	out := make([]phasetime.Event, len(e.ev))
	copy(out, e.ev)
	return out
}

func TestElapsedStartsAtZero(t *testing.T) {
	clk := clock.NewFake(epoch)
	rec := phasetime.New(clk, nil)
	require.Equal(t, 0.0, rec.Elapsed())
	clk.Advance(time.Second)
	require.Equal(t, 1.0, rec.Elapsed())
}

func TestRun_SequentialPhasesAreRecordedInStartOrder(t *testing.T) {
	clk := clock.NewFake(epoch)
	rec := phasetime.New(clk, nil)

	require.NoError(t, rec.Run("database", func() error { return nil }))
	clk.Advance(3 * time.Second)
	require.NoError(t, rec.Run("build", func() error { return nil }))

	ts := rec.Timings()
	require.Len(t, ts, 2)
	require.Equal(t, "database", ts[0].Phase)
	require.Equal(t, 0.0, ts[0].Start)
	require.Equal(t, 0.0, ts[0].Seconds)
	require.False(t, ts[0].Failed)
	require.Equal(t, "build", ts[1].Phase)
	require.Equal(t, 3.0, ts[1].Start)
	require.Equal(t, 0.0, ts[1].Seconds)
	require.False(t, ts[1].Failed)
	require.Equal(t, 3.0, rec.Elapsed())
}

func TestRun_TiesAreBrokenByPhaseName(t *testing.T) {
	clk := clock.NewFake(epoch)
	rec := phasetime.New(clk, nil)

	require.NoError(t, rec.Run("zeta", func() error { return nil }))
	require.NoError(t, rec.Run("alpha", func() error { return nil }))

	ts := rec.Timings()
	require.Len(t, ts, 2)
	require.Equal(t, "alpha", ts[0].Phase)
	require.Equal(t, 0.0, ts[0].Start)
	require.Equal(t, "zeta", ts[1].Phase)
	require.Equal(t, 0.0, ts[1].Start)
}

func TestRun_OverlappingPhasesAreOrderedByStart(t *testing.T) {
	clk := clock.NewFake(epoch)
	events := &eventRecorder{}
	rec := phasetime.New(clk, events.handle)

	var wg sync.WaitGroup
	var errMu sync.Mutex
	var runErrs []error

	aReady := make(chan struct{})
	aRelease := make(chan struct{})
	aDone := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(aDone)
		err := rec.Run("a", func() error {
			close(aReady)
			<-aRelease
			return nil
		})
		errMu.Lock()
		runErrs = append(runErrs, err)
		errMu.Unlock()
	}()

	<-aReady
	clk.Advance(time.Second)

	bReady := make(chan struct{})
	bRelease := make(chan struct{})
	bDone := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer close(bDone)
		err := rec.Run("b", func() error {
			close(bReady)
			<-bRelease
			return nil
		})
		errMu.Lock()
		runErrs = append(runErrs, err)
		errMu.Unlock()
	}()

	<-bReady
	clk.Advance(time.Second)
	close(aRelease)
	<-aDone
	clk.Advance(time.Second)
	close(bRelease)
	<-bDone
	wg.Wait()
	for _, err := range runErrs {
		require.NoError(t, err)
	}

	ts := rec.Timings()
	require.Len(t, ts, 2)
	require.Equal(t, "a", ts[0].Phase)
	require.Equal(t, 0.0, ts[0].Start)
	require.Equal(t, 2.0, ts[0].Seconds)
	require.False(t, ts[0].Failed)
	require.Equal(t, "b", ts[1].Phase)
	require.Equal(t, 1.0, ts[1].Start)
	require.Equal(t, 2.0, ts[1].Seconds)
	require.False(t, ts[1].Failed)

	got := events.events()
	require.Len(t, got, 4)
	require.Equal(t, phasetime.Event{Kind: "started", Phase: "a", Start: 0.0}, got[0])
	require.Equal(t, phasetime.Event{Kind: "started", Phase: "b", Start: 1.0}, got[1])
	require.Equal(t, phasetime.Event{Kind: "finished", Phase: "a", Start: 0.0, Seconds: 2.0}, got[2])
	require.Equal(t, phasetime.Event{Kind: "finished", Phase: "b", Start: 1.0, Seconds: 2.0}, got[3])

	require.Equal(t, 3.0, phasetime.Wall(ts))
	require.Less(t, phasetime.Wall(ts), ts[0].Seconds+ts[1].Seconds)
	require.Contains(t, phasetime.Table(ts), "overlap saved 1.0s")
}

func TestRun_ReturnedErrorIsUnchangedAndMarksPhaseFailed(t *testing.T) {
	clk := clock.NewFake(epoch)
	events := &eventRecorder{}
	rec := phasetime.New(clk, events.handle)

	boom := errors.New("boom")
	err := rec.Run("build", func() error { return boom })
	require.Equal(t, boom, err)

	ts := rec.Timings()
	require.Len(t, ts, 1)
	require.Equal(t, "build", ts[0].Phase)
	require.Equal(t, 0.0, ts[0].Start)
	require.Equal(t, 0.0, ts[0].Seconds)
	require.True(t, ts[0].Failed)

	got := events.events()
	require.Len(t, got, 2)
	require.Equal(t, "started", got[0].Kind)
	require.Equal(t, "finished", got[1].Kind)
	require.Equal(t, 0.0, got[1].Start)
	require.Equal(t, 0.0, got[1].Seconds)
	require.True(t, got[1].Failed)
}

func TestRun_PanicIsRecordedAndReRaised(t *testing.T) {
	clk := clock.NewFake(epoch)
	events := &eventRecorder{}
	rec := phasetime.New(clk, events.handle)

	require.Panics(t, func() {
		rec.Run("build", func() error { panic("kaboom") })
	})

	ts := rec.Timings()
	require.Len(t, ts, 1)
	require.Equal(t, "build", ts[0].Phase)
	require.Equal(t, 0.0, ts[0].Start)
	require.Equal(t, 0.0, ts[0].Seconds)
	require.True(t, ts[0].Failed)

	got := events.events()
	require.Len(t, got, 2)
	require.Equal(t, "started", got[0].Kind)
	require.Equal(t, "finished", got[1].Kind)
	require.True(t, got[1].Failed)
}

func TestRunDetailStoresDetailEvenOnError(t *testing.T) {
	clk := clock.NewFake(epoch)
	rec := phasetime.New(clk, nil)

	boom := errors.New("boom")
	err := rec.RunDetail("build", func() (string, error) {
		return "3 built, 2 cached", boom
	})
	require.Equal(t, boom, err)

	ts := rec.Timings()
	require.Len(t, ts, 1)
	require.True(t, ts[0].Failed)
	require.Equal(t, "3 built, 2 cached", ts[0].Detail)

	require.NoError(t, rec.RunDetail("start", func() (string, error) { return "ok", nil }))
	ts = rec.Timings()
	require.Len(t, ts, 2)
	require.Equal(t, "ok", ts[1].Detail)
	require.False(t, ts[1].Failed)
}

func TestEmitMayCallRecorderWithoutDeadlock(t *testing.T) {
	clk := clock.NewFake(epoch)
	var rec *phasetime.Recorder
	rec = phasetime.New(clk, func(ev phasetime.Event) {
		// emit calls back into the recorder; this must not deadlock because
		// the recorder lock is never held while emit runs. rec is assigned
		// before any emit runs, so it is safe to read here.
		_ = rec.Timings()
		_ = rec.Elapsed()
	})

	require.NoError(t, rec.Run("build", func() error { return nil }))
	require.NoError(t, rec.RunDetail("start", func() (string, error) { return "ok", nil }))
}

func TestAddShiftsStartsByOffsetAndEmitsNothing(t *testing.T) {
	clk := clock.NewFake(epoch)
	events := &eventRecorder{}
	rec := phasetime.New(clk, events.handle)

	other := []phasetime.Timing{
		{Phase: "database", Start: 1.0, Seconds: 2.0},
		{Phase: "build", Start: 4.0, Seconds: 3.0},
	}
	rec.Add(10.5, other)

	ts := rec.Timings()
	require.Len(t, ts, 2)
	require.Equal(t, "database", ts[0].Phase)
	require.Equal(t, 11.5, ts[0].Start)
	require.Equal(t, 2.0, ts[0].Seconds)
	require.Equal(t, "build", ts[1].Phase)
	require.Equal(t, 14.5, ts[1].Start)
	require.Equal(t, 3.0, ts[1].Seconds)
	require.Equal(t, 0, events.calls)
}

func TestTable_EmptyInputReturnsEmptyString(t *testing.T) {
	require.Equal(t, "", phasetime.Table(nil))
	require.Equal(t, "", phasetime.Table([]phasetime.Timing{}))
}

func TestTable_ByteStableAndGolden(t *testing.T) {
	ts := []phasetime.Timing{
		{Phase: "database", Start: 0.0, Seconds: 2.0},
		{Phase: "build", Start: 1.0, Seconds: 3.0, Failed: true, Detail: "3 built, 2 cached"},
	}

	first := phasetime.Table(ts)
	second := phasetime.Table(ts)
	require.Equal(t, first, second)

	line1 := "database      " + "  " + "   0.0" + "  " + "   2.0" + "  " + " 50.0"
	line2 := "build (failed)" + "  " + "   1.0" + "  " + "   3.0" + "  " + " 75.0" + " (3 built, 2 cached)"
	expected := line1 + "\n" + line2 + "\n" + "overlap saved 1.0s\n"
	require.Equal(t, expected, first)
}

func TestTable_OverlapBelowThresholdIsNotPrinted(t *testing.T) {
	sequential := []phasetime.Timing{
		{Phase: "a", Start: 0.0, Seconds: 1.0},
		{Phase: "b", Start: 1.0, Seconds: 1.0},
	}
	require.NotContains(t, phasetime.Table(sequential), "overlap saved")

	nearly := []phasetime.Timing{
		{Phase: "a", Start: 0.0, Seconds: 1.0},
		{Phase: "b", Start: 0.98, Seconds: 1.0},
	}
	require.NotContains(t, phasetime.Table(nearly), "overlap saved")

	overlap := []phasetime.Timing{
		{Phase: "a", Start: 0.0, Seconds: 1.0},
		{Phase: "b", Start: 0.5, Seconds: 1.0},
	}
	require.Contains(t, phasetime.Table(overlap), "overlap saved 0.5s")
}

func TestTable_DisjointPhasesDoNotReportOverlap(t *testing.T) {
	ts := []phasetime.Timing{
		{Phase: "a", Start: 0.0, Seconds: 1.0},
		{Phase: "b", Start: 10.0, Seconds: 1.0},
	}
	out := phasetime.Table(ts)
	require.NotContains(t, out, "overlap saved")
	require.Contains(t, out, "   0.0")
	require.Contains(t, out, "  10.0")
}

func TestWall(t *testing.T) {
	require.Equal(t, 0.0, phasetime.Wall(nil))
	require.Equal(t, 0.0, phasetime.Wall([]phasetime.Timing{}))
	require.Equal(t, 2.0, phasetime.Wall([]phasetime.Timing{
		{Phase: "a", Start: 3.0, Seconds: 2.0},
	}))
	require.Equal(t, 5.0, phasetime.Wall([]phasetime.Timing{
		{Phase: "a", Start: 0.0, Seconds: 1.0},
		{Phase: "b", Start: 2.0, Seconds: 3.0},
	}))
	require.Equal(t, 11.0, phasetime.Wall([]phasetime.Timing{
		{Phase: "a", Start: 0.0, Seconds: 1.0},
		{Phase: "b", Start: 10.0, Seconds: 1.0},
	}))
}

func TestRun_ConcurrentPhasesUnderRaceDetector(t *testing.T) {
	clk := clock.NewFake(epoch)
	rec := phasetime.New(clk, nil)

	var wg sync.WaitGroup
	var mu sync.Mutex
	var errs []error

	for i := 0; i < 50; i++ {
		name := fmt.Sprintf("phase-%d", i)
		wg.Add(1)
		go func() {
			defer wg.Done()
			clk.Advance(time.Millisecond)
			err := rec.Run(name, func() error { return nil })
			mu.Lock()
			errs = append(errs, err)
			mu.Unlock()
		}()
	}
	wg.Wait()

	for _, err := range errs {
		require.NoError(t, err)
	}
	ts := rec.Timings()
	require.Len(t, ts, 50)
}

func TestStage_RecordsSubPhasesUnderTheParentInStartOrder(t *testing.T) {
	clk := clock.NewFake(epoch)
	events := &eventRecorder{}
	rec := phasetime.New(clk, events.handle)
	ctx := phasetime.WithStages(context.Background(), rec, "database")

	require.NoError(t, phasetime.Stage(ctx, "create", func() error {
		clk.Advance(2 * time.Second)
		return nil
	}))
	require.NoError(t, phasetime.StageDetail(ctx, "restore", func() (string, error) {
		clk.Advance(3 * time.Second)
		return "12 tables", nil
	}))

	ts := rec.Timings()
	require.Len(t, ts, 2)
	require.Equal(t, "database/create", ts[0].Phase)
	require.Equal(t, 0.0, ts[0].Start)
	require.Equal(t, 2.0, ts[0].Seconds)
	require.Equal(t, "database/restore", ts[1].Phase)
	require.Equal(t, 2.0, ts[1].Start)
	require.Equal(t, 3.0, ts[1].Seconds)
	require.Equal(t, "12 tables", ts[1].Detail)

	got := events.events()
	require.Len(t, got, 4)
	require.Equal(t, "database/create", got[0].Phase)
	require.Equal(t, "started", got[0].Kind)
	require.Equal(t, "database/create", got[1].Phase)
	require.Equal(t, "finished", got[1].Kind)
}

func TestStage_NilRecorderPassesThroughWithoutRecording(t *testing.T) {
	ctx := phasetime.WithStages(context.Background(), nil, "database")
	require.Equal(t, context.Background(), ctx)

	calls := 0
	require.NoError(t, phasetime.Stage(ctx, "create", func() error {
		calls++
		return nil
	}))
	boom := errors.New("boom")
	require.Equal(t, boom, phasetime.Stage(ctx, "restore", func() error {
		calls++
		return boom
	}))
	require.NoError(t, phasetime.StageDetail(ctx, "rows", func() (string, error) {
		calls++
		return "detail", nil
	}))
	require.Equal(t, 3, calls)
}

func TestStage_ErrorIsReturnedUnchangedAndMarksTheStageFailed(t *testing.T) {
	clk := clock.NewFake(epoch)
	rec := phasetime.New(clk, nil)
	ctx := phasetime.WithStages(context.Background(), rec, "golden")

	boom := errors.New("boom")
	err := phasetime.Stage(ctx, "verify", func() error { return boom })
	require.Equal(t, boom, err)

	ts := rec.Timings()
	require.Len(t, ts, 1)
	require.Equal(t, "golden/verify", ts[0].Phase)
	require.True(t, ts[0].Failed)
}

func TestStage_ConcurrentStagesUnderRaceDetector(t *testing.T) {
	clk := clock.NewFake(epoch)
	rec := phasetime.New(clk, nil)
	ctx := phasetime.WithStages(context.Background(), rec, "golden")

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		name := fmt.Sprintf("mask/table_%d", i)
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = phasetime.Stage(ctx, name, func() error { return nil })
		}()
	}
	wg.Wait()
	require.Len(t, rec.Timings(), 20)
}

func TestTable_SubPhasesPrintButDoNotCountInOverlap(t *testing.T) {
	// The parent runs 0 to 4 and its stage sits inside it. Nothing overlaps at
	// the top level, so no overlap line is printed, even though the stage's
	// seconds would make the sum exceed the wall time if they were counted.
	ts := []phasetime.Timing{
		{Phase: "database", Start: 0.0, Seconds: 4.0},
		{Phase: "database/restore", Start: 1.0, Seconds: 3.0},
	}
	out := phasetime.Table(ts)
	require.NotContains(t, out, "overlap saved")
	require.Contains(t, out, "database/restore")
	require.Contains(t, out, "database  ")
	first := strings.Index(out, "database  ")
	second := strings.Index(out, "database/restore")
	require.Less(t, first, second, "sub phases print in start order")
}

func TestIsSubPhase(t *testing.T) {
	require.True(t, phasetime.IsSubPhase("database/create"))
	require.False(t, phasetime.IsSubPhase("database"))
}

// tickingClock moves on a second every time somebody looks at it, like a busy machine
// that stops between two lines of code.
type tickingClock struct{ *clock.Fake }

func (c tickingClock) Now() time.Time {
	c.Advance(time.Second)
	return c.Fake.Now()
}

func (c tickingClock) Since(t time.Time) time.Duration { return c.Now().Sub(t) }

// A start read with a second look put the end of a phase later than it was, so a phase
// that began after it could be reported as having ended before it.
func TestRun_TheEndOfAPhaseIsWhenItEnded(t *testing.T) {
	r := phasetime.New(tickingClock{clock.NewFake(epoch)}, nil)
	require.NoError(t, r.Run("one", func() error { return nil }))
	one := r.Timings()[0]
	require.Equal(t, 1.0, one.Start)
	require.Equal(t, 2.0, one.Start+one.Seconds)
}

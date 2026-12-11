package pgcopy

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

// scriptedProbe returns the next entry of script on each call, then an error
// once the script is exhausted.
type scriptedProbe struct {
	script []time.Time
	err    error // returned on every call once the script is exhausted
	next   int
	calls  int
}

func (p *scriptedProbe) Probe(ctx context.Context) (time.Time, error) {
	p.calls++
	if p.next < len(p.script) {
		t := p.script[p.next]
		p.next++
		return t, nil
	}
	return time.Time{}, p.err
}

func TestWaitSettledThreeIdenticalStartsSucceed(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 2, 3, 0, 0, 0, 0, time.UTC)
	probe := &scriptedProbe{script: []time.Time{start, start, start}}

	// Zero policy fields: every field must take its default.
	tick := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return tick }
	sleeps := 0
	sleep := func(ctx context.Context, d time.Duration) error {
		sleeps++
		tick = tick.Add(d)
		return nil
	}

	err := waitSettledWith(ctx, probe.Probe, SettlePolicy{}, clock, sleep)
	if err != nil {
		t.Fatalf("waitSettledWith returned %v, want nil", err)
	}
	if probe.calls != 3 {
		t.Errorf("probes = %d, want 3", probe.calls)
	}
	if sleeps != 2 {
		t.Errorf("sleeps = %d, want 2", sleeps)
	}
}

func TestWaitSettledRestartResetsTheStreak(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 2, 3, 0, 0, 0, 0, time.UTC)
	// Probe 1: start. Probe 2: a restart (new time), the streak restarts at one.
	// Probe 3: another restart. Probes 3, 4, 5: three identical start times,
	// so success lands on probe 5.
	probe := &scriptedProbe{script: []time.Time{
		start,
		start.Add(time.Second),
		start.Add(2 * time.Second),
		start.Add(2 * time.Second),
		start.Add(2 * time.Second),
	}}

	tick := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return tick }
	sleeps := 0
	sleep := func(ctx context.Context, d time.Duration) error {
		sleeps++
		tick = tick.Add(d)
		return nil
	}

	err := waitSettledWith(ctx, probe.Probe, SettlePolicy{Checks: 3, Interval: time.Second, Timeout: time.Hour}, clock, sleep)
	if err != nil {
		t.Fatalf("waitSettledWith returned %v, want nil", err)
	}
	if probe.calls != 5 {
		t.Errorf("probes = %d, want 5", probe.calls)
	}
	if sleeps != 4 {
		t.Errorf("sleeps = %d, want 4", sleeps)
	}
}

func TestWaitSettledProbeErrorResetsTheStreak(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 2, 3, 0, 0, 0, 0, time.UTC)
	// Probe 1 succeeds, probe 2 errors (streak resets to zero), probes 3, 4, 5
	// succeed with the same start time, so success lands on probe 5.
	calls := 0
	probe := func(ctx context.Context) (time.Time, error) {
		calls++
		if calls == 2 {
			return time.Time{}, errors.New("the database is restarting")
		}
		return start, nil
	}

	tick := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return tick }
	sleeps := 0
	sleep := func(ctx context.Context, d time.Duration) error {
		sleeps++
		tick = tick.Add(d)
		return nil
	}

	err := waitSettledWith(ctx, probe, SettlePolicy{Checks: 3, Interval: time.Second, Timeout: time.Hour}, clock, sleep)
	if err != nil {
		t.Fatalf("waitSettledWith returned %v, want nil", err)
	}
	if calls != 5 {
		t.Errorf("probes = %d, want 5", calls)
	}
	if sleeps != 4 {
		t.Errorf("sleeps = %d, want 4", sleeps)
	}
}

func TestWaitSettledNeverSettlesReportsKeptRestarting(t *testing.T) {
	ctx := context.Background()
	start := time.Date(2026, 2, 3, 0, 0, 0, 0, time.UTC)
	// Every probe reports a different postmaster start time: the database never
	// settles, so the deadline must win and the probe count must stay bounded.
	script := make([]time.Time, 0, 50)
	for i := 0; i < 50; i++ {
		script = append(script, start.Add(time.Duration(i)*time.Second))
	}
	probe := &scriptedProbe{script: script}

	tick := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return tick }
	sleep := func(ctx context.Context, d time.Duration) error {
		tick = tick.Add(d)
		return nil
	}

	err := waitSettledWith(ctx, probe.Probe, SettlePolicy{Checks: 3, Interval: 10 * time.Millisecond, Timeout: 100 * time.Millisecond}, clock, sleep)
	if err == nil {
		t.Fatal("waitSettledWith returned nil, want a timeout error")
	}
	if !strings.Contains(err.Error(), "kept restarting") {
		t.Errorf("error = %q, want it to mention kept restarting", err.Error())
	}
	if probe.calls != 10 {
		t.Errorf("probes = %d, want 10 (bounded by the deadline)", probe.calls)
	}
	if strings.Contains(err.Error(), "postgres://") {
		t.Errorf("error = %q, must not contain a connection string", err.Error())
	}
}

func TestWaitSettledProbeErrorsReportTheLastError(t *testing.T) {
	ctx := context.Background()
	probe := func(ctx context.Context) (time.Time, error) {
		return time.Time{}, errors.New("the disk is on fire")
	}

	tick := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return tick }
	sleep := func(ctx context.Context, d time.Duration) error {
		tick = tick.Add(d)
		return nil
	}

	err := waitSettledWith(ctx, probe, SettlePolicy{Checks: 3, Interval: 10 * time.Millisecond, Timeout: 100 * time.Millisecond}, clock, sleep)
	if err == nil {
		t.Fatal("waitSettledWith returned nil, want an error")
	}
	if !strings.Contains(err.Error(), "the disk is on fire") {
		t.Errorf("error = %q, want it to mention the last probe error", err.Error())
	}
	if strings.Contains(err.Error(), "postgres://") {
		t.Errorf("error = %q, must not contain a connection string", err.Error())
	}
}

func TestWaitSettledCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	probes := 0
	probe := func(ctx context.Context) (time.Time, error) {
		probes++
		return time.Date(2026, 2, 3, 0, 0, 0, 0, time.UTC), nil
	}
	sleeps := 0
	sleep := func(ctx context.Context, d time.Duration) error {
		sleeps++
		return nil
	}

	err := waitSettledWith(ctx, probe, SettlePolicy{}, func() time.Time { return time.Now() }, sleep)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("error = %v, want context.Canceled", err)
	}
	if probes != 0 {
		t.Errorf("probes = %d, want 0", probes)
	}
	if sleeps != 0 {
		t.Errorf("sleeps = %d, want 0", sleeps)
	}
}

func TestWaitSettledErrorTextOmitsConnectionString(t *testing.T) {
	ctx := context.Background()
	// The database changes its start time on every probe: only the timeout
	// error path runs, and it must not leak a connection string.
	probe := &scriptedProbe{}
	probe.script = make([]time.Time, 20)
	for i := range probe.script {
		probe.script[i] = time.Date(2026, 2, 3, 0, i, 0, 0, time.UTC)
	}

	tick := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := func() time.Time { return tick }
	sleep := func(ctx context.Context, d time.Duration) error {
		tick = tick.Add(d)
		return nil
	}

	err := waitSettledWith(ctx, probe.Probe, SettlePolicy{Checks: 3, Interval: 10 * time.Millisecond, Timeout: 100 * time.Millisecond}, clock, sleep)
	if err == nil {
		t.Fatal("waitSettledWith returned nil, want an error")
	}
	if strings.Contains(err.Error(), "postgres://") {
		t.Errorf("error = %q, must not contain a connection string", err.Error())
	}
}

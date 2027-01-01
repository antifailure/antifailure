package cli

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/security"
	"github.com/antifailure/antifailure/engine/internal/security/sideeffect"
)

// slowBaseline is a reader whose base twin is under the test's control: it says
// when it was started, and finishes when released or cancelled.
type slowBaseline struct {
	*fakeReader
	started  chan struct{}
	release  chan struct{}
	calls    int
	tornDown bool
	panics   bool
}

func newSlowBaseline(twin *env.BaselineTwin) *slowBaseline {
	return &slowBaseline{
		fakeReader: &fakeReader{
			profile:      codeProfile(),
			messages:     []local.Message{{Kind: "email"}, {Kind: "email"}, {Kind: "email"}},
			baselineTwin: twin,
		},
		started: make(chan struct{}), release: make(chan struct{}),
	}
}

func (s *slowBaseline) BaselineTwin(ctx context.Context, _ env.BaselineTwinOptions) (*env.BaselineTwin, error) {
	s.calls++
	close(s.started)
	defer func() { s.tornDown = true }()
	if s.panics {
		panic("the daemon went away")
	}
	select {
	case <-s.release:
		return s.baselineTwin, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func sideEffectRegistry() *security.Registry {
	reg := security.NewRegistry()
	reg.Register(sideeffect.New())
	return reg
}

func runNow(fn func() error) error { return fn() }

func begin(o changeReader, reg *security.Registry) *earlyBaseline {
	return startBaseline(context.Background(), o, reg, env.ChangeOptions{},
		env.BaselineTwinOptions{Golden: "golden-abc"}, runNow)
}

// The point of the file: the twin is running before anybody asks for it, and
// the comparison made from it is the one that was always made.
func TestEarlyBaseline_StartsBeforeItIsReadAndTheComparisonIsTheSame(t *testing.T) {
	reader := newSlowBaseline(&env.BaselineTwin{
		Messages: []local.Message{{Kind: "email"}}, TornDown: true,
	})
	early := begin(reader, sideEffectRegistry())
	require.NotNil(t, early)
	select {
	case <-reader.started:
	case <-time.After(5 * time.Second):
		t.Fatal("the base twin was not started until something read it")
	}
	close(reader.release)

	run := report.Run{URL: "http://twin.local", Golden: "golden-abc"}
	got := securityFindings(context.Background(), testEnv(), early, sideEffectRegistry(),
		report.Configure(nil), &run, nil, nil, "", "runner.js", time.Hour)

	require.Equal(t, 1, reader.calls, "the twin that was started is the one that is read, not a second one")
	require.Len(t, got, 1, "three emails against the base's one is an increase")
	require.Contains(t, got[0].Detail, "base branch made 1")
	require.Contains(t, got[0].Detail, "made 3")
}

func TestEarlyBaseline_WaitReturnsOnlyOnceTheTwinIsGone(t *testing.T) {
	reader := newSlowBaseline(&env.BaselineTwin{TornDown: true})
	early := begin(reader, sideEffectRegistry())
	waited := make(chan struct{})
	go func() { early.wait(); close(waited) }()

	select {
	case <-waited:
		t.Fatal("wait returned while the base twin was still up, so load would be measured beside it")
	case <-time.After(50 * time.Millisecond):
	}
	close(reader.release)
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("wait never returned after the twin finished")
	}
	require.True(t, reader.tornDown)
}

// A run that ends early must not leave the second environment behind.
func TestEarlyBaseline_StopTearsDownATwinNobodyWillRead(t *testing.T) {
	reader := newSlowBaseline(nil)
	early := begin(reader, sideEffectRegistry())
	<-reader.started
	stopped := make(chan struct{})
	go func() { early.stop(); close(stopped) }()
	select {
	case <-stopped:
	case <-time.After(5 * time.Second):
		t.Fatal("stop waited for a twin it never cancelled")
	}
	require.True(t, reader.tornDown)
	early.stop()
}

func TestEarlyBaseline_APanicIsAGapAndNotACrash(t *testing.T) {
	reader := newSlowBaseline(nil)
	reader.panics = true
	early := begin(reader, sideEffectRegistry())
	run := report.Run{URL: "http://twin.local", Golden: "golden-abc"}

	got := securityFindings(context.Background(), testEnv(), early, sideEffectRegistry(),
		report.Configure(nil), &run, nil, nil, "", "runner.js", time.Hour)

	require.Len(t, got, 1)
	require.Equal(t, ruleNotCompared, got[0].Rule, "an unmeasured base is never a base of zero")
	require.Contains(t, got[0].Detail, "the base could not be measured")
	require.NotContains(t, got[0].Detail, "the daemon went away")
}

// The second environment is the most expensive thing a run builds, so it is
// built only when it would have been built before.
func TestEarlyBaseline_StartsNothingWhenNothingReadsIt(t *testing.T) {
	noReader := security.NewRegistry()
	noReader.Register(authzSpy())
	quiet := &fakeReader{profile: codeProfile()}
	require.Nil(t, begin(quiet, noReader), "no selected family reads a base")
	require.Nil(t, begin(quiet, security.NewRegistry()), "no family at all")
	require.False(t, quiet.baselineCalled)

	unreadable := &fakeReader{changeErr: errors.New("no merge base")}
	require.Nil(t, begin(unreadable, sideEffectRegistry()), "the collector says why the change could not be read")
	require.False(t, unreadable.baselineCalled)

	var none *earlyBaseline
	none.wait()
	none.stop()
}

func TestCanOverlapBaseline(t *testing.T) {
	require.True(t, canOverlapBaseline(8, false))
	require.False(t, canOverlapBaseline(7, false), "a small machine would report its own slowness as the change's")
	require.False(t, canOverlapBaseline(32, true), "load is being timed beside the agents")
}

// A machine shared by twelve jobs tells each of them about all its processors.
func TestFreeCPUs_WhatTheNeighboursUseIsNotFree(t *testing.T) {
	require.Equal(t, 24, freeCPUs(32, "7.31 6.02 5.00 3/900 1234\n"))
	require.Equal(t, 0, freeCPUs(32, "71.72 54.49 41.57 58/6029 99\n"), "never below none")
	require.Equal(t, 32, freeCPUs(32, "0.00 0.00 0.00 1/80 1\n"))
	require.Equal(t, 32, freeCPUs(32, "not a load"), "a line it cannot read changes nothing")
}

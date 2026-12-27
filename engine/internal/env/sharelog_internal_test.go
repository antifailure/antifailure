package env

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

const quotesARow = "violates \"one_each\"\nDETAIL:  Key (email)=(zed) already exists.\nHINT: zed"

// sharing makes o run in CI or at somebody's own terminal, and collects what it prints.
func sharing(o *Orchestrator, ci bool) *[]string {
	var printed []string
	o.opts.Getenv = func(name string) string {
		if ci && name == "CI" {
			return "true"
		}
		return ""
	}
	o.progress = func(line string) { printed = append(printed, line) }
	return &printed
}

func TestShareLog_ThePersonAtTheTerminalReadsTheWhole(t *testing.T) {
	const password = "pa$$w!rd Key (ok)=77"
	for _, ci := range []bool{false, true} {
		o := &Orchestrator{opts: Options{Redactor: redact.New()}}
		require.True(t, o.opts.Redactor.Register(password))
		printed := sharing(o, ci)
		for range 2 {
			got := o.shareLog("with " + password + " " + quotesARow)
			require.Contains(t, got, "one_each")
			require.Contains(t, got, redact.LeftOut)
			require.NotContains(t, got, "zed")
			require.NotContains(t, got, "w!rd")
		}
		require.Equal(t, "no such file", o.shareLog("no \x1b[1msuch\x1b[0m file"))
		require.NotContains(t, o.shareLog("with pa$$w\x1b[1m!rd Key (ok)=77"), "!rd", "a colour in a secret")
		if ci {
			require.Empty(t, *printed)
			continue
		}
		require.Len(t, *printed, 1, "once, and only what was cut")
		require.Contains(t, (*printed)[0], "HINT: zed")
		require.NotContains(t, (*printed)[0], "w!rd")
	}
}

func TestUp_WhatARuntimeSaysDoesNotQuoteARow(t *testing.T) {
	failed := aferrors.Coded(aferrors.AFRUN005, "service", "jobs migration", "code", "1\n"+quotesARow)
	env, rt, _ := twoApps(t)
	env.o.opts.Manifest.Services[0].Optional = true
	rt.gone, rt.fails = "jobs", failed
	rt.missed = []provider.RunningService{{Name: "jobs", Kind: "worker", State: provider.NotStarted, Detail: quotesARow},
		{Name: "other", Kind: "worker", State: "exited", Detail: quotesARow}, {Name: "last", Kind: "worker", State: "migration failed", Detail: failed.Error()}}
	sink := events.NewMemorySink(64)
	env.o.AddSink(sink)
	printed := sharing(env.o, false)
	up, err := env.o.Up(t.Context())
	require.ErrorContains(t, err, "one_each")
	require.ErrorContains(t, err, "jobs migration")
	require.NotContains(t, err.Error(), "zed")
	require.Len(t, sink.OfType(events.ServiceExited), 3)
	for _, e := range sink.OfType(events.ServiceExited) {
		require.Contains(t, e.Data["detail"], "one_each")
		require.NotContains(t, e.Data["detail"], "zed")
	}
	for _, s := range up.Services {
		require.NotContains(t, s.Detail, "zed")
	}
	require.Contains(t, strings.Join(*printed, "\n"), "HINT: zed", "the person reads it")
	require.Contains(t, failed.Fields["code"], "zed", "the runtime's own error is not changed")

	_, release, err := bringPreviousUp(t, env)
	defer release()
	require.ErrorContains(t, err, "one_each")
	require.NotContains(t, err.Error(), "zed", "the previous release")
}

func TestRunSeed_AFailureDoesNotQuoteARow(t *testing.T) {
	for _, ci := range []bool{false, true} {
		o := orchestratorForPersonaTest(t)
		printed := sharing(o, ci)
		// The value has a line break in it, so the last line is the end of a value.
		err := o.runSeed(context.Background(), nil, "printf 'violates one_each\\nDETAIL:  Key (email)=(a\\nzed)\\n'; exit 3", secrets.New("postgres://x@127.0.0.1/y"))
		require.ErrorContains(t, err, redact.LeftOut)
		require.NotContains(t, err.Error(), "zed")
		if all := strings.Join(*printed, "\n"); ci {
			require.NotContains(t, all, "zed")
		} else {
			require.Contains(t, all, "zed)")
		}
	}
}

func TestServiceWatch_ACrashDoesNotQuoteARow(t *testing.T) {
	o := leakOrchestrator(t, secrets.NewChain(secrets.NewProvidedSource("test", map[string]string{"SIGNING": "8k2qz1"})))
	sharing(o, true)
	w := o.watchThrough(context.Background(), &oneWorker{pieces: []string{"Error: violates \"one_each\"\n", "DETAIL:  Key (email)=(zed) already exists.\n", "zed\n"}, dead: true}, func() {})
	got := said(t, w)
	require.Contains(t, got, "one_each")
	require.NotContains(t, got, "zed")
}

// talking is a runtime whose services wrote a log.
type talking struct{ provider.Runtime }

func (talking) Logs(context.Context, string, string, int) ([]provider.LogLine, error) {
	return []provider.LogLine{{Text: "ERROR: column \"email\" does not exist"}, {Text: "LINE 1: SELECT 'zed'"}}, nil
}

func TestWhatElseReadsOutputDoesNotQuoteARow(t *testing.T) {
	o := orchestratorFor(t, t.TempDir(), migratingManifest("postgres:17", "migrate"))
	sharing(o, true)
	require.NotContains(t, o.execResult(local.ExecOutcome{ExitCode: 1}, quotesARow).Output, "zed", "a check in a container")

	lines, missing := o.serviceOutput(context.Background(), &session{runtime: talking{}}, "x")
	require.Empty(t, missing)
	require.Equal(t, []string{"ERROR: column \"email\" does not exist", "LINE 1: " + redact.LeftOut}, lines, "the previous release")

	r := rehearsalOrchestrator(t, migratingManifest("myapp:built", "bin/rails db:migrate"), map[string]string{"CI": "true"})
	require.NotContains(t, rehearsalApplier(t, r).Share(quotesARow), "zed", "the rehearsal")
}

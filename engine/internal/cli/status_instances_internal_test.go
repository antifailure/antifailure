package cli

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// What af status says about a service running more than one instance.
//
// A count nobody can see is the same as no count. `replicas: 3` is written by
// somebody who is about to trust that three things are running, and the place
// they look to find out is this command.

func TestRenderServices_NamesTheInstanceCountOnlyWhenItIsMoreThanOne(t *testing.T) {
	var buf bytes.Buffer
	e := &Env{Out: NewOutput(&buf, &buf)}
	renderServices(e, []provider.RunningService{
		{Name: "web", Kind: "web", URL: "http://127.0.0.1:8080", Ready: true, Instances: 1},
		{Name: "roller", Kind: "worker", State: "running", Ready: true, Instances: 3},
	})
	out := buf.String()

	require.Contains(t, out, "3 instances",
		"a service running three instances has to say so somewhere a person reads")
	// The control, and the reason the count is conditional. A count of one on
	// every line of every environment anybody has ever run would train the eye
	// to skip the line on the one environment where it says three.
	require.NotContains(t, out, "1 instances")
	for _, line := range strings.Split(out, "\n") {
		if strings.Contains(line, "web") {
			require.NotContains(t, line, "instance",
				"the single instance line must not carry a count")
		}
	}
}

func TestServicesJSON_AlwaysCarriesACount(t *testing.T) {
	out := servicesJSON([]provider.RunningService{
		{Name: "roller", Instances: 3},
		// A runtime that predates instance counts reports none, and none is
		// not what it is running. A consumer reading absent as one and a
		// consumer reading absent as unknown would both be reasonable, and
		// only one of them would be right, so the field is never absent.
		{Name: "old"},
	})
	require.Len(t, out, 2)
	require.Equal(t, 3, out[0].Instances)
	require.Equal(t, 1, out[1].Instances)
}

func TestOptionalStartOrder(t *testing.T) {
	var buf bytes.Buffer
	e := &Env{Out: NewOutput(&buf, &buf)}
	services := []provider.RunningService{{Name: "helper", State: provider.NotStarted, Detail: "missing file"}, {Name: "app", State: "exited", Detail: "bad command"}}
	renderUpServices(e, services, false)
	require.Contains(t, buf.String(), "missing file")
	require.Contains(t, buf.String(), "bad command")
	require.Less(t, strings.Index(buf.String(), "bad command"), strings.Index(buf.String(), "missing file"))
	buf.Reset()
	services[1].Ready = true
	services[1].State = "running"
	renderUpServices(e, services, true)
	require.Contains(t, buf.String(), "Started without helper: missing file")
	require.Equal(t, 1, strings.Count(buf.String(), "helper"))
	require.Zero(t, servicesJSON(services)[0].Instances)
}

func TestSkippedServiceLeadsTheResult(t *testing.T) {
	var buf bytes.Buffer
	e := &Env{Out: NewOutput(&buf, &buf)}
	renderUpServices(e, []provider.RunningService{{Name: "portal", Ready: true, URL: "http://127.0.0.1:8080"}, {Name: "extra", State: provider.NotStarted, Detail: "missing file"}}, true)
	require.True(t, strings.HasPrefix(strings.TrimSpace(buf.String()), "Started without extra: missing file"), buf.String())
}

func TestStartNetworkNotes(t *testing.T) {
	m := &schema.Manifest{Egress: &schema.Egress{}}
	for i := range 80 {
		m.Egress.Rules = append(m.Egress.Rules, schema.EgressRule{Host: fmt.Sprintf("host%d.test", i), Mode: schema.ModeBlock})
	}
	m.Egress.Rules = append(m.Egress.Rules, schema.EgressRule{Host: "allowed.test", Mode: schema.ModeAllow})
	for _, seen := range [][]string{nil, {}} {
		notes := startNetworkNotes(m, seen)
		require.Len(t, notes, 1)
		require.Contains(t, notes[0], "80 hosts")
		require.Contains(t, notes[0], "af net policy")
		require.NotContains(t, notes[0], "host1.test")
	}
	notes := startNetworkNotes(m, []string{"host6.test"})
	require.Contains(t, notes[0], "host6.test")
	require.Contains(t, notes[0], "af net log")
	require.NotContains(t, strings.Join(notes, " "), "host7.test")
}

func TestPageFailureComesFirst(t *testing.T) {
	var buf bytes.Buffer
	e := &Env{Out: NewOutput(&buf, &buf)}
	res := &env.Result{Services: []provider.RunningService{{Name: "site", State: "not ready"}, {Name: "extra", State: provider.NotStarted, Detail: "missing file"}}}
	failure := aferrors.Coded(aferrors.AFRUN004, "opening", "Opening page returned HTTP 503 (Waiting for data).")
	failure.Entry.Message = "{opening}"
	failure.Entry.NextStep = "Check the logs."
	err := renderUpFailure(e, res, failure)
	var quiet *silentError
	require.ErrorAs(t, err, &quiet)
	require.NotZero(t, quiet.ExitCode())
	require.True(t, strings.HasPrefix(buf.String(), "AF-RUN-004 Opening page returned HTTP 503"), buf.String())
	require.Contains(t, buf.String(), "Started without extra: missing file")
	require.Equal(t, 1, strings.Count(buf.String(), "HTTP 503"))
	buf.Reset()
	e.Out.Format = FormatJSON
	err = renderUpFailure(e, res, failure)
	require.Empty(t, buf.String())
	require.ErrorContains(t, err, "503")
	require.NotZero(t, aferrors.ExitCodeOf(err))
}

package mcp

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

func fixedJobs(context.Context) ([]env.CronJob, error) {
	return []env.CronJob{
		{Name: "tick", Schedule: "* * * * *", Method: "GET", Path: "/api/cron/tick", Service: "web"},
		{Name: "sweep", Schedule: "0 3 * * *", Reason: "it runs a command, and only a route that calls a path can be fired"},
	}, nil
}

func TestListScheduledRoutes_SaysWhichCanBeFired(t *testing.T) {
	t.Parallel()
	tool := newListScheduledRoutesTool(testProject(t), fixedJobs)
	require.True(t, tool.ReadOnly)
	out := mustInvoke(t, tool, `{"project_id":"test-project"}`).(cronCatalogueResult)
	require.Len(t, out.Routes, 2)
	require.True(t, out.Routes[0].Fireable)
	require.Equal(t, "/api/cron/tick", out.Routes[0].Path)
	require.False(t, out.Routes[1].Fireable)
	require.Contains(t, out.Routes[1].Why, "command")
	require.Contains(t, out.Summary, "2 scheduled routes declared, 1 can be fired")
}

func TestFireScheduledRoute_IsNotReadOnly(t *testing.T) {
	t.Parallel()
	require.False(t, newFireScheduledRouteTool(testProject(t), nil).ReadOnly)
}

func fireAnswering(status int, body string, seen *string) fireCron {
	return func(_ context.Context, name string) (env.CronRun, error) {
		*seen = name
		return env.CronRun{
			Job:    env.CronJob{Name: name, Method: "GET", Path: "/api/cron/tick", Service: "web"},
			URL:    "http://127.0.0.1:4000/api/cron/tick",
			Status: status, Body: body, Duration: "3ms",
		}, nil
	}
}

func TestFireScheduledRoute_APassingAnswer(t *testing.T) {
	t.Parallel()
	var seen string
	tool := newFireScheduledRouteTool(testProject(t), fireAnswering(200, `{"ran":3}`, &seen))
	out := mustInvoke(t, tool, `{"project_id":"test-project","name":"tick"}`).(cronFiredResult)
	require.Equal(t, "tick", seen)
	require.True(t, out.Passed)
	require.Equal(t, 200, out.Status)
	require.Contains(t, out.Response, `"ran":3`)
	require.NotEmpty(t, out.UntrustedNote, "the route's own words are data and have to be labelled as such")
}

func TestFireScheduledRoute_ARefusalIsAFindingNotAFault(t *testing.T) {
	t.Parallel()
	var seen string
	tool := newFireScheduledRouteTool(testProject(t), fireAnswering(401, "Unauthorized", &seen))
	out := mustInvoke(t, tool, `{"project_id":"test-project","name":"tick"}`).(cronFiredResult)
	require.False(t, out.Passed)
	require.Contains(t, out.Summary, "401")
	require.Contains(t, out.Summary, "2xx")
}

func TestFireScheduledRoute_TheAssertionsAreTheTests(t *testing.T) {
	t.Parallel()
	var seen string
	tool := newFireScheduledRouteTool(testProject(t), fireAnswering(401, "Unauthorized", &seen))
	out := mustInvoke(t, tool,
		`{"project_id":"test-project","name":"tick","expect_status":401,"expect_body":"Unauth"}`).(cronFiredResult)
	require.True(t, out.Passed, "a test that proves the secret is checked asserts the 401")

	out = mustInvoke(t, tool,
		`{"project_id":"test-project","name":"tick","expect_status":200}`).(cronFiredResult)
	require.False(t, out.Passed)
}

func TestFireScheduledRoute_AnUnknownNameIsAnInvalidArgument(t *testing.T) {
	t.Parallel()
	tool := newFireScheduledRouteTool(testProject(t),
		func(context.Context, string) (env.CronRun, error) {
			return env.CronRun{}, aferrors.Coded(aferrors.AFRUN053, "service", "nope", "declared", "tick")
		})
	_, fault := invoke(t, tool, `{"project_id":"test-project","name":"nope"}`)
	require.NotNil(t, fault)
	require.Equal(t, "name", fault.Field)
}

func TestFireScheduledRoute_ARouteThatCannotBeReachedIsAFault(t *testing.T) {
	t.Parallel()
	tool := newFireScheduledRouteTool(testProject(t),
		func(context.Context, string) (env.CronRun, error) {
			return env.CronRun{}, errors.New("no service in this environment is reachable")
		})
	_, fault := invoke(t, tool, `{"project_id":"test-project","name":"tick"}`)
	require.NotNil(t, fault)
	require.Equal(t, FaultSafetyUnavailable, fault.Code)
}

func TestScheduledRouteToolsRefuseAnotherProjectAndBoundTheirArguments(t *testing.T) {
	t.Parallel()
	p := testProject(t)
	for _, c := range []struct {
		tool *Tool
		body string
	}{
		{newListScheduledRoutesTool(p, fixedJobs), `{"project_id":"some-other-project"}`},
		{newFireScheduledRouteTool(p, func(context.Context, string) (env.CronRun, error) {
			return env.CronRun{Status: 200}, nil
		}), `{"project_id":"some-other-project","name":"tick"}`},
	} {
		_, fault := invoke(t, c.tool, c.body)
		require.NotNil(t, fault, c.tool.Name)
		require.Equal(t, FaultProjectMismatch, fault.Code, c.tool.Name)
		requireBounded(t, c.tool.Name, c.tool.Input)
	}
}

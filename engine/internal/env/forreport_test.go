package env_test

import (
	"reflect"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// Every field of the report's workflow is filled, so one that is added later and left out
// here is red.
func TestForReport_FillsEveryField(t *testing.T) {
	r := env.WorkflowResult{Workflow: "w", Visited: []string{"/"}, Requests: []env.ObservedRequest{{Method: "GET", Path: "/"}}}
	r.Outcome.Verdict, r.Outcome.Cause, r.Outcome.Detail = "blocked", report.CauseControlNotUsable, "d"
	r.Outcome.Reproduction = []string{"1. Open /"}
	r.Evidence.Trace = "t.zip"
	got := reflect.ValueOf(r.ForReport())
	for i := range got.NumField() {
		require.False(t, got.Field(i).IsZero(), "%s is not filled", got.Type().Field(i).Name)
	}
	require.Equal(t, "GET", r.ForReport().Requests[0].Method)
	require.Nil(t, env.WorkflowResult{}.ForReport().Requests, "nothing said is not the same as nothing reached")
}

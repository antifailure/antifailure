package env

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

// No second and the first second are different answers. An older runner sends
// neither field, and a link built from its result must not point at the start.
func TestAnAbsentFailingSecondIsNotZero(t *testing.T) {
	var with, without WorkflowResult
	require.NoError(t, json.Unmarshal([]byte(`{"evidence":{"video":"v","stepsAt":[0,2.5],"failedAt":0}}`), &with))
	require.NoError(t, json.Unmarshal([]byte(`{"evidence":{"video":"v"}}`), &without))
	require.NotNil(t, with.Evidence.FailedAt)
	require.Zero(t, *with.Evidence.FailedAt)
	require.Equal(t, []float64{0, 2.5}, with.Evidence.StepsAt)
	require.Nil(t, without.Evidence.FailedAt)
	require.Nil(t, without.Evidence.StepsAt)
}

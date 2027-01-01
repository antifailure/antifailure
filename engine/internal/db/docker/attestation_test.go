package docker

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
)

func TestTheSignedRecordFitsDockersLines(t *testing.T) {
	for _, size := range []int{1, 45000, 45001, 90000, 400000} {
		record := strings.Repeat("a", size-1) + "b"
		labels := map[string]string{}
		for _, line := range attestationLabels(record) {
			require.Less(t, len(line), 65535)
			name, value, ok := strings.Cut(strings.TrimPrefix(line, "LABEL "), "=")
			require.True(t, ok)
			labels[name] = value
		}
		require.Equal(t, record, attestationFrom(labels), size)
		if size > 45000 {
			require.Greater(t, len(labels), 1)
			delete(labels, dockerutil.LabelAttestation+".1")
			require.Empty(t, attestationFrom(labels), "half a record is no record")
		}
	}
	require.Empty(t, attestationFrom(nil))
	require.Empty(t, attestationFrom(map[string]string{dockerutil.LabelAttestation: "AAAA+2x."}))
}

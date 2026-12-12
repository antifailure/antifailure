package local

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestParseRecordings_KeepsRecordingsAndIgnoresOtherEvents(t *testing.T) {
	t.Parallel()
	body := []byte(
		`{"event":"decision","at":"2026-12-11T10:00:00Z","host":"api.example.test","status":200}` + "\n" +
			`{"event":"recording","at":"2026-12-11T10:00:01Z","host":"api.example.test","method":"GET","path":"/v1/x","status":200,"content_type":"application/json","body":"{\"id\":1}","truncated":false}` + "\n" +
			`{"event":"message","at":"2026-12-11T10:00:02Z","provider":"ses"}` + "\n")
	recs, err := ParseRecordings(body)
	require.NoError(t, err)
	require.Len(t, recs, 1)
	require.Equal(t, "/v1/x", recs[0].Path)
	require.Equal(t, `{"id":1}`, recs[0].Body)
}

func TestParseRecordings_ARecordingLineThatIsNotJSONIsAnError(t *testing.T) {
	t.Parallel()
	_, err := ParseRecordings([]byte(`{"event":"recording","host":"api.example.test"` + "\n"))
	require.ErrorContains(t, err, "incomplete JSON")
}

func TestParseRecordings_AnEmptyLogIsReadButHoldsNothing(t *testing.T) {
	t.Parallel()
	recs, err := parseRecordings([]string{})
	require.NoError(t, err)
	require.NotNil(t, recs, "a log that was read and holds nothing is not the same as no log")
	require.Empty(t, recs)

	absent, err := parseRecordings(nil)
	require.NoError(t, err)
	require.Nil(t, absent)
}

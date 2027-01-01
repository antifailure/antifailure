package local

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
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
	recs, missing, err := parseRecordings([]string{})
	require.NoError(t, err)
	require.Zero(t, missing)
	require.NotNil(t, recs, "a log that was read and holds nothing is not the same as no log")
	require.Empty(t, recs)

	absent, _, err := parseRecordings(nil)
	require.NoError(t, err)
	require.Nil(t, absent)
}

func startedLine(n int) string { return fmt.Sprintf(`{"event":"recording_started","number":%d}`, n) }

func recordedLine(n int) string {
	return fmt.Sprintf(`{"event":"recording","number":%d,"host":"api.example.test","path":"/v1/%d"}`, n, n)
}

// readingWhileTimePasses reads the logs one after the other, the last one again
// and again, and moves the clock on whenever the reader waits.
func readingWhileTimePasses(t *testing.T, logs ...[]string) (recs []Recording, waited time.Duration, err error) {
	t.Helper()
	ctx, stop := context.WithTimeout(t.Context(), 30*time.Second)
	defer stop()
	start := time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)
	clk := clock.NewFake(start)
	reads, done := 0, make(chan struct{})
	go func() {
		defer close(done)
		recs, err = allRecordings(ctx, clk, func() ([]string, error) {
			lines := logs[min(reads, len(logs)-1)]
			reads++
			return lines, nil
		})
	}()
	for {
		select {
		case <-done:
			return recs, clk.Now().Sub(start), err
		default:
		}
		if clk.WaiterCount() > 0 {
			clk.Advance(100 * time.Millisecond)
		}
		time.Sleep(100 * time.Microsecond)
	}
}

func TestRecordings_WaitsForOneThatHasStarted(t *testing.T) {
	t.Parallel()
	recs, waited, err := readingWhileTimePasses(t,
		[]string{startedLine(1), startedLine(2), recordedLine(1)},
		[]string{startedLine(1), startedLine(2), recordedLine(1)},
		[]string{startedLine(1), startedLine(2), recordedLine(1), recordedLine(2)})
	require.NoError(t, err)
	require.Len(t, recs, 2)
	require.Equal(t, 200*time.Millisecond, waited)
}

func TestRecordings_AFinishedLogIsNotWaitedFor(t *testing.T) {
	t.Parallel()
	recs, waited, err := readingWhileTimePasses(t, []string{startedLine(1), recordedLine(1)})
	require.NoError(t, err)
	require.Len(t, recs, 1)
	require.Zero(t, waited)
}

// A long queue is no reason to give up while it moves, so each arrival starts the
// patience again: here two arrive 29 seconds apart.
func TestRecordings_TheWaitStartsAgainWithEachOneThatArrives(t *testing.T) {
	t.Parallel()
	var logs [][]string
	for range 290 {
		logs = append(logs, []string{startedLine(1), startedLine(2)})
	}
	for range 290 {
		logs = append(logs, []string{startedLine(1), startedLine(2), recordedLine(1)})
	}
	logs = append(logs, []string{startedLine(1), startedLine(2), recordedLine(1), recordedLine(2)})
	recs, waited, err := readingWhileTimePasses(t, logs...)
	require.NoError(t, err)
	require.Len(t, recs, 2)
	require.Equal(t, 58*time.Second, waited)
}

// A sidecar from before the announcements writes recordings alone.
func TestRecordings_ASidecarThatAnnouncesNothingIsReadAsBefore(t *testing.T) {
	t.Parallel()
	recs, waited, err := readingWhileTimePasses(t, []string{`{"event":"recording","host":"api.example.test","path":"/v1/1"}`})
	require.NoError(t, err)
	require.Len(t, recs, 1)
	require.Zero(t, waited)
}

// This is also what is left when the sidecar stopped while a copy waited.
func TestRecordings_OneThatNeverFinishesIsSaidAndNotLeftOut(t *testing.T) {
	t.Parallel()
	recs, waited, err := readingWhileTimePasses(t, []string{startedLine(1), startedLine(2), recordedLine(1)})
	require.ErrorContains(t, err, "1 recorded response was never finished")
	require.Nil(t, recs)
	require.Equal(t, recordingPatience, waited)
}

// A sidecar that was restarted numbers from one again in the same log, and the
// recording the first one lost must not be covered by the second one's.
func TestParseRecordings_ALossBeforeARestartStaysVisible(t *testing.T) {
	t.Parallel()
	_, missing, err := parseRecordings([]string{startedLine(1), startedLine(1), recordedLine(1)})
	require.NoError(t, err)
	require.Equal(t, 1, missing)
}

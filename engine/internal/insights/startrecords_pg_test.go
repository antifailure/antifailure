package insights_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

func TestReadRecordsWaitsForAnAppThatStillMigrates(t *testing.T) {
	db, done := requireDatabase(t, "read_records")
	defer done()
	ctx := context.Background()
	before := insights.ReadRecords(ctx, db.conn, 0)
	require.NotNil(t, before)
	three := []*insights.Records{before, before, before}

	later := func(wait time.Duration, sql string) chan error {
		failed := make(chan error, 1)
		go func() {
			time.Sleep(wait)
			_, err := db.watch.Exec(ctx, sql)
			failed <- err
		}()
		return failed
	}
	failed := later(1500*time.Millisecond, "DELETE FROM orders WHERE id <= 7")
	after := insights.ReadRecords(ctx, db.conn, 0)
	require.NoError(t, <-failed)
	r := insights.CompareStarts(three, after, nil, nil)
	require.Len(t, r.Records, 1)
	require.Equal(t, insights.RecordLoss, r.Records[0].Kind)
	require.Contains(t, r.Records[0].Detail, "public.orders lost 7 records")

	// Longer than the counts have to stay the same, as a worker does it.
	failed = later(5*time.Second, "DELETE FROM orders WHERE id <= 14")
	after = insights.ReadRecords(ctx, db.conn, 7*time.Second)
	require.NoError(t, <-failed)
	require.Contains(t, insights.CompareStarts(three, after, nil, nil).Records[0].Detail, "lost 14 records")
}

func TestReadRecordsOfATableThatNeverRests(t *testing.T) {
	db, done := requireDatabase(t, "read_moving")
	defer done()
	ctx := context.Background()
	before := insights.ReadRecords(ctx, db.conn, 0)
	stop, stopped := make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			select {
			case <-stop:
				stopped <- nil
				return
			case <-time.After(300 * time.Millisecond):
				if _, err := db.watch.Exec(ctx, "DELETE FROM orders WHERE id = (SELECT min(id) FROM orders)"); err != nil {
					stopped <- err
					return
				}
			}
		}
	}()
	// A machine with no time left cannot count, and then the answer is "Not checked".
	var r insights.Rehearsal
	for range 3 {
		after := insights.ReadRecords(ctx, db.conn, 0)
		r = insights.CompareStarts([]*insights.Records{before, before, before}, after, nil, nil)
		if len(r.Records) > 0 || !strings.Contains(strings.Join(r.RecordNotes, "\n"), "Not checked: ") {
			break
		}
		t.Log("counting again: ", r.RecordNotes)
	}
	close(stop)
	require.NoError(t, <-stopped)
	require.Len(t, r.Records, 1, r.RecordNotes)
	require.Equal(t, insights.RecordMoving, r.Records[0].Kind)

	ended, cancel := context.WithCancel(ctx)
	cancel()
	require.Nil(t, insights.ReadRecords(ended, db.conn, 0))
}

// What the rehearsal says about its own comparison decides whether the start is
// compared as well.
func TestRehearsalSaysWhetherItComparedRecords(t *testing.T) {
	db, done := requireDatabase(t, "records_compared")
	defer done()
	require.Positive(t, rehearse(t, db, map[string]string{"001_note.sql": "ALTER TABLE orders ADD COLUMN extra int"}).RecordsCompared)
	r, err := insights.Rehearse(context.Background(), db.conn, db.watch, db.url, insights.MigrationSet{Tool: insights.ToolRails},
		&opaqueApplier{url: db.url, sql: []string{"SELECT 1"}}, insights.LargeTableRows)
	require.NoError(t, err)
	require.Zero(t, r.RecordsCompared, "the command did nothing")
}

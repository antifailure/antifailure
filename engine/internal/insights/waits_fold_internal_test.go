package insights

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// The step that took longest had mostly waited for somebody else. Another one held the
// lock for longer itself, and the limit that stops a merge is for that.
func TestFoldWaits_TheLongestHoldIsNotLost(t *testing.T) {
	at := time.Unix(100, 0)
	queued := Wait{raw: "LOCK TABLE orders", Table: "orders", Stops: StopsWrites, MS: 9000, QueuedMS: 8800, HeldMS: 200, AllMS: 100}
	held := Wait{raw: "LOCK TABLE orders", Table: "orders", Stops: StopsWrites, MS: 6000, HeldMS: 6000, AllMS: 5000, UnreadFrom: at, UnreadTo: at.Add(5 * time.Second)}
	got := foldWaits([]Wait{queued, held}, false)
	require.Len(t, got, 1)
	require.Equal(t, 9000.0, got[0].MS)
	require.Equal(t, 6000.0, got[0].HeldMS)
	require.Equal(t, 5000.0, got[0].AllMS)
	require.Equal(t, at, got[0].UnreadFrom)
	require.Equal(t, at.Add(5*time.Second), got[0].UnreadTo)
	require.Empty(t, got[0].Also)
}

// A foreign key stopped the writes to two tables, and a later step stopped the reads of one.
// The time without reads was told of the other table, and a page that failed then was
// blamed on a table that everybody could read.
func TestFoldWaits_ATableIsNotCalledUnreadableForAnother(t *testing.T) {
	at := time.Unix(100, 0)
	buyers := Wait{raw: "x", Table: "buyers", Stops: StopsWrites, MS: 5000, HeldMS: 5000, txn: "1"}
	orders := Wait{raw: "x", Table: "orders", Stops: StopsWrites, MS: 4900, HeldMS: 4900, AllMS: 2000, UnreadFrom: at, UnreadTo: at.Add(2 * time.Second), txn: "1"}
	got := foldWaits([]Wait{buyers, orders}, true)
	require.Len(t, got, 2)
	require.Equal(t, "buyers", got[0].Table)
	require.Zero(t, got[0].AllMS)
	require.True(t, got[0].UnreadFrom.IsZero())
	require.Equal(t, "orders", got[1].Table)
	require.Equal(t, at, got[1].UnreadFrom)

	// The same when the two were one already, before the step that stopped the reads.
	early := orders
	early.AllMS, early.UnreadFrom, early.UnreadTo = 0, time.Time{}, time.Time{}
	got = foldWaits([]Wait{buyers, early, orders}, true)
	require.Len(t, got, 2)
	require.Equal(t, []string{"orders"}, got[0].Also)
	require.Zero(t, got[0].AllMS)

	// The control: a foreign key that lets everybody read is one thing to change.
	require.Len(t, foldWaits([]Wait{buyers, early}, true), 1)
}

func TestFoldWaits_WhatIsNotTheSameStaysApart(t *testing.T) {
	a := Wait{raw: "x", Table: "orders", Stops: StopsAll, MS: 1000, HeldMS: 1000, txn: "1"}
	for name, change := range map[string]func(*Wait){
		"another statement":           func(w *Wait) { w.raw = "y" },
		"another migration":           func(w *Wait) { w.Migration = "2.sql" },
		"another kind of lock":        func(w *Wait) { w.Stops = StopsWrites },
		"another transaction":         func(w *Wait) { w.txn = "2" },
		"another table, much shorter": func(w *Wait) { w.Table, w.MS = "buyers", 300 },
		"another table, not read":     func(w *Wait) { w.Table, w.AllMS = "buyers", 400 },
	} {
		t.Run(name, func(t *testing.T) {
			b := a
			change(&b)
			require.Len(t, foldWaits([]Wait{a, b}, true), 2)
		})
	}
}

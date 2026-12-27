package journal_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/journal"
)

// What the note says is the only proof that a checkout made a database, so each part of
// it counts.
func TestRecord_WhatTheNoteProves(t *testing.T) {
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	note := func(made string) journal.Record {
		return journal.Record{Compensation: map[string]string{"made": made, "made_at": at.Format(time.RFC3339Nano), journal.MadeBy: "me"}}
	}
	require.True(t, note("db-1").Made("db-1", at, "me"))
	require.True(t, note("db-1").Made("db-1", at.Add(time.Second/2), "me"), "a list can round the time")
	require.True(t, note("db-1#attempt").Made("db-1", at, "me"))
	require.False(t, note("db-1").Made("db-1", at.Add(time.Minute), "me"), "a later one under the same name")
	require.False(t, note("db-1").Made("db-1", time.Time{}, "me"), "a list without times")
	require.False(t, note("db-1").Made("db-2", at, "me"))
	require.False(t, note("db-1").Made("db-1", at, "you"))
	require.False(t, note("").Made("", at, "me"))

	require.True(t, note("").Found())
	require.False(t, note("db-1").Found())
	require.False(t, journal.Record{Compensation: map[string]string{"made": ""}}.Found(), "stopped before it knew")
	require.False(t, journal.Record{}.Found(), "an older af")
}

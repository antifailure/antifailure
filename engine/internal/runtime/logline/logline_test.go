package logline

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSplitter(t *testing.T) {
	var got []string
	s := &Splitter{
		After: time.Date(2026, 1, 1, 0, 0, 1, 0, time.UTC),
		Line:  func(_ time.Time, text string) error { got = append(got, text); return nil },
	}
	for _, part := range []string{
		"2026-01-01T00:00:00Z early\n2026-01-01T00:00:01Z at the mo", "ment\n2026-01-01T00:00:01.5Z in two",
		" parts\r\n2026-01-01T00:00:02Z \n", "2026-01-01T00:00:03Z " + strings.Repeat("x", 900<<10) + "\n",
		"not a time at all\n", "2026-01-01T00:00:04Z no line break",
	} {
		n, err := s.Write([]byte(part))
		require.NoError(t, err)
		require.Equal(t, len(part), n)
	}
	require.NoError(t, s.End(true))
	require.Len(t, got, 3)
	require.Equal(t, "in two parts", got[0])
	require.Greater(t, len(got[1]), 250<<10)
	require.LessOrEqual(t, len(got[1]), 256<<10)
	require.Equal(t, "no line break", got[2])

	enough := errors.New("enough")
	s.Line = func(time.Time, string) error { return enough }
	_, err := s.Write([]byte("2026-01-01T00:00:05Z a\n"))
	require.ErrorIs(t, err, enough)
}

// Docker breaks a long line into entries, each with a time of its own.
func TestPiecesOfOneLineAreJoined(t *testing.T) {
	var got []string
	s := &Splitter{Pieces: true, Line: func(_ time.Time, text string) error { got = append(got, text); return nil }}
	for _, entry := range []string{
		"2026-01-01T00:00:01Z the token is hunter2-", "2026-01-01T00:00:01.1Z not-a-real-one\n",
		"2026-01-01T00:00:02Z next\n",
	} {
		_, err := s.Write([]byte(entry))
		require.NoError(t, err)
	}
	require.Equal(t, []string{"the token is hunter2-not-a-real-one", "next"}, got)
}

// A line that has not ended is left for the next read, which begins at it.
func TestAnUnfinishedLineIsReadAgainWhole(t *testing.T) {
	var got []string
	s := &Splitter{Line: func(_ time.Time, text string) error { got = append(got, text); return nil }}
	_, err := s.Write([]byte("2026-01-01T00:00:01Z whole\n2026-01-01T00:00:02Z hal"))
	require.NoError(t, err)
	require.NoError(t, s.End(false))
	require.Equal(t, []string{"whole"}, got)
	require.Equal(t, 1, s.After.Second())
	_, err = s.Write([]byte("2026-01-01T00:00:02Z half of it"))
	require.NoError(t, err)
	require.NoError(t, s.End(true))
	require.Equal(t, []string{"whole", "half of it"}, got)
}

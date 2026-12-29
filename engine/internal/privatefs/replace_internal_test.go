package privatefs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReplaceWaitsForAFileThatIsOpenForAMoment(t *testing.T) {
	open, gone := errors.New("open elsewhere"), errors.New("gone")
	again := func(err error) bool { return errors.Is(err, open) }
	for name, tc := range map[string]struct {
		refuse int
		with   error
		calls  int
	}{
		"free":             {0, open, 1},
		"open three times": {3, open, 4},
		"another error":    {1, gone, 1},
	} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			err := replace("a", "b", func(string, string) error {
				if calls++; calls <= tc.refuse {
					return tc.with
				}
				return nil
			}, again)
			require.Equal(t, tc.calls, calls)
			if errors.Is(tc.with, gone) {
				require.ErrorIs(t, err, gone)
				return
			}
			require.NoError(t, err)
		})
	}
}

// On Windows the reader really holds the file, because os.Open does not share
// the right to replace it.
func TestReplaceWhileSomebodyReads(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "new"), filepath.Join(dir, "kept")
	require.NoError(t, os.WriteFile(from, []byte("new"), 0o600))
	require.NoError(t, os.WriteFile(to, []byte("old"), 0o600))
	reader, err := os.Open(to)
	require.NoError(t, err)
	tries := 0
	err = replace(from, to, func(a, b string) error {
		if tries++; tries == 3 {
			require.NoError(t, reader.Close())
		}
		return os.Rename(a, b)
	}, busy)
	_ = reader.Close()
	require.NoError(t, err)
	body, err := os.ReadFile(to)
	require.NoError(t, err)
	require.Equal(t, "new", string(body))
}

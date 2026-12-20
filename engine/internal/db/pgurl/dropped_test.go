package pgurl

import (
	"testing"

	"github.com/stretchr/testify/require"
)

// A listing retries only the two ways a database dropped under it surfaces.
// The Windows runner raised the second one, undefined_file, from
// pg_database_size walking a directory DROP DATABASE was deleting, and the
// listing failed because only undefined_database was retried. Anything else,
// a refused login or a cancelled query, is returned at once.
func TestOnlyADatabaseDroppedWhileListedIsRetried(t *testing.T) {
	t.Parallel()
	require.True(t, droppedWhileListed("3D000"), "undefined_database: gone from the catalog")
	require.True(t, droppedWhileListed("58P01"), "undefined_file: its directory was being deleted")
	for _, code := range []string{"28P01", "57014", "42501", "08006", ""} {
		require.False(t, droppedWhileListed(code), code)
	}
}

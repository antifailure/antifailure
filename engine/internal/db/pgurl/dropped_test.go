package pgurl

import (
	"context"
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

// Two pull requests at once: one copy is looked up while another run removes it.
func TestALookupWhileTheDatabaseIsDropped(t *testing.T) {
	p := loginProvider(t, requirePostgres(t), "")
	name := branchPrefix + testRole()
	drop := "DROP DATABASE IF EXISTS " + quoteIdent(name)
	t.Cleanup(func() { require.NoError(t, p.exec(context.Background(), drop)) })
	done := make(chan error, 1)
	go func() {
		var err error
		for i := 0; i < 15 && err == nil; i++ {
			if err = p.exec(t.Context(), "CREATE DATABASE "+quoteIdent(name)); err == nil {
				err = p.exec(t.Context(), drop)
			}
		}
		done <- err
	}()
	seen := 0
	for {
		select {
		case err := <-done:
			require.NoError(t, err)
			require.Positive(t, seen, "the lookup never met the database")
			return
		default:
		}
		_, found, err := p.lookup(t.Context(), name)
		require.NoError(t, err)
		if found {
			seen++
		}
	}
}

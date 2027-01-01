package insights_test

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

// lockLogins locks the list of logins, which all databases of a server share and which
// every new connection reads. It asks again and again and never waits in line, because
// Postgres lets nobody past a session that waits for this lock. A test of another package
// that has changed a login and opens a connection before it commits would then wait for
// this session, and this session for that test, until Postgres gives up the connection
// after a minute.
const lockLogins = `DO $$ BEGIN
	LOOP
		BEGIN
			LOCK TABLE pg_catalog.pg_authid IN ACCESS EXCLUSIVE MODE NOWAIT;
			EXIT;
		EXCEPTION WHEN lock_not_available THEN
			PERFORM pg_catalog.pg_sleep(0.01);
		END;
	END LOOP;
END $$;`

func TestLockLoginsLetsOthersInWhileItWaits(t *testing.T) {
	db, done := requireDatabase(t, "locklogins")
	defer done()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	changing, err := db.watch.Begin(ctx)
	require.NoError(t, err)
	_, err = changing.Exec(ctx, "CREATE ROLE af_insights_locklogins")
	require.NoError(t, err)

	locking, err := db.conn.Begin(ctx)
	require.NoError(t, err)
	locked := make(chan error, 1)
	go func() {
		_, err := locking.Exec(ctx, lockLogins)
		locked <- err
	}()
	// The change is not finished, so once it is asked for, the lock has to be waited for.
	// In a transaction Postgres goes on giving its first answer about who does what, so a
	// first look that came too early would never see it.
	require.Eventually(t, func() bool {
		if _, err := changing.Exec(ctx, "SELECT pg_catalog.pg_stat_clear_snapshot()"); err != nil {
			return false
		}
		var n int
		err := changing.QueryRow(ctx, `SELECT count(*) FROM pg_catalog.pg_stat_activity
			WHERE pid = $1 AND state = 'active' AND query LIKE '%pg_authid%'`, db.conn.PgConn().PID()).Scan(&n)
		return err == nil && n == 1
	}, 10*time.Second, 10*time.Millisecond, "the lock was never asked for")
	time.Sleep(200 * time.Millisecond)

	soon, stop := context.WithTimeout(ctx, 10*time.Second)
	defer stop()
	other, err := pgx.Connect(soon, db.url.Reveal())
	require.NoError(t, err, "nobody could connect while the lock was waited for")
	require.NoError(t, other.Close(ctx))
	select {
	case err := <-locked:
		require.FailNow(t, "the lock was not in the way of the change", "%v", err)
	default:
	}

	require.NoError(t, changing.Rollback(ctx))
	require.NoError(t, <-locked)
	require.NoError(t, locking.Rollback(ctx))
}

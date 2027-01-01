package insights_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

func tablesOf(waits []insights.Wait) (out []string) {
	for _, w := range waits {
		out = append(out, w.Table)
	}
	return out
}

// Two migrations that end with the same statement close a table one after the other. Told as
// one, a visitor who waits for both seemed to wait for something else.
func TestWatchLive_TheSameStatementTwiceIsTwoWaits(t *testing.T) {
	db, done := requireDatabase(t, "live_twice")
	defer done()
	files := []insights.Migration{
		{Name: "0002_a.sql", Path: "0002_a.sql", SQL: "ALTER TABLE orders ADD COLUMN a int;\nSELECT pg_sleep(0.5);"},
		{Name: "0003_b.sql", Path: "0003_b.sql", SQL: "ALTER TABLE orders ADD COLUMN b int;\nSELECT pg_sleep(0.5);"},
	}
	w, err := insights.WatchLive(t.Context(), db.conn, db.watch, true)
	require.NoError(t, err)
	_, err = (&insights.SQLApplier{}).Apply(t.Context(), db.url, files)
	require.NoError(t, err)
	seen := w.Finish(t.Context(), files)
	require.Equal(t, []string{"orders", "orders"}, tablesOf(seen.Waits))
	first, second := seen.Waits[0], seen.Waits[1]
	if from, _ := first.Between(); from.After(func() (at time.Time) { at, _ = second.Between(); return }()) {
		first, second = second, first
	}
	_, ended := first.Between()
	began, _ := second.Between()
	require.WithinDuration(t, ended, began, 300*time.Millisecond, "one begins where the other ends")
	require.False(t, seen.Removes)
}

// The application can open a connection at any time, lock a table with it and change the schema.
func TestWatchLive_OnlySessionsOfTheMigrationCount(t *testing.T) {
	for name, c := range map[string]struct {
		files            []insights.Migration
		others           []string
		waits            []string
		removes          bool
		session          string
		claimed, strange int
	}{
		"SQL files": {files: []insights.Migration{{Name: "a.sql", SQL: "ALTER TABLE users DROP COLUMN email"}},
			session: insights.MigrationSession, waits: []string{"users"}, removes: true, claimed: 1, strange: 1},
		"SQL files that name their session": {files: []insights.Migration{{Name: "a.sql", SQL: "SET application_name = 'x'"}},
			session: "x", others: []string{"orders", "users"}, strange: 2},
		"a command that takes the name":    {session: insights.MigrationSession, waits: []string{"users"}, others: []string{"orders"}, removes: true, claimed: 1, strange: 1},
		"a command with a name of its own": {session: "alembic", others: []string{"orders", "users"}, strange: 2},
	} {
		t.Run(name, func(t *testing.T) {
			db, done := requireDatabase(t, "live_"+strings.ToLower(strings.ReplaceAll(name, " ", "_")))
			defer done()
			w, err := insights.WatchLive(t.Context(), db.conn, db.watch, true)
			require.NoError(t, err)
			for session, sql := range map[string]string{
				c.session: "BEGIN; ALTER TABLE users DROP COLUMN email; SELECT pg_sleep(0.3); COMMIT",
				"shop":    "BEGIN; ALTER TABLE orders RENAME COLUMN note TO words; SELECT pg_sleep(0.3); COMMIT",
			} {
				config, err := pgx.ParseConfig(db.url.Reveal())
				require.NoError(t, err)
				config.RuntimeParams["application_name"] = session
				conn, err := pgx.ConnectConfig(t.Context(), config)
				require.NoError(t, err)
				_, err = conn.Exec(t.Context(), sql)
				require.NoError(t, err)
				require.NoError(t, conn.Close(context.Background()))
			}
			seen := w.Finish(t.Context(), c.files)
			require.ElementsMatch(t, c.waits, tablesOf(seen.Waits))
			require.ElementsMatch(t, c.others, tablesOf(seen.Others))
			require.Equal(t, []int{c.claimed, c.strange}, []int{seen.Commands, seen.Unclaimed})
			require.Equal(t, c.removes, seen.Removes)
		})
	}
}

// A project's own command gets the name through its environment.
func TestTheMigrationCommandIsToldItsName(t *testing.T) {
	a := &insights.ContainerApplier{}
	require.Contains(t, a.Environment(secrets.New("postgres://u:p@127.0.0.1/shop")), "PGAPPNAME="+insights.MigrationSession)
	a.Env = map[string]secrets.Value{"PGAPPNAME": secrets.New("theirs")}
	require.Contains(t, a.Environment(secrets.New("postgres://u:p@127.0.0.1/shop")), "PGAPPNAME=theirs")
}

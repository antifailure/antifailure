package insights_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	afgate "github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	afreport "github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

func TestLive_RehearsalInterruption(t *testing.T) {
	const disk = "DO $$ BEGIN RAISE EXCEPTION USING ERRCODE='53100', MESSAGE='No space left on device'; END $$;"
	for _, tc := range []struct {
		name, sql string
		shipped   bool
	}{
		{"pending", disk, false},
		{"shipped", disk, true},
		{"raised", "DO $$ BEGIN RAISE EXCEPTION 'No space left on device'; END $$;", false},
		{"own_limit", "SET LOCAL statement_timeout='50ms'; SELECT pg_sleep(2);", false},
		{"reset_limit", "SET LOCAL statement_timeout='5s'; RESET statement_timeout; DO $$ BEGIN RAISE EXCEPTION USING ERRCODE='57014', MESSAGE='canceling statement due to statement timeout'; END $$;", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			files := map[string]string{"0002_change.sql": tc.sql}
			var base map[string]string
			if tc.shipped {
				base = files
			}
			full := tested(t, "interruption_"+tc.name, "", files, base, "")
			require.False(t, full.IsBlocked(), full.Explain())
			require.True(t, full.Rehearsal.Broke())
			require.Equal(t, afreport.MayMergeNo, migrationAnswer(full))
			if tc.name == "own_limit" {
				require.Equal(t, "statement_timeout", full.Rehearsal.OwnTimeout)
			}
		})
	}

	for _, tc := range []struct{ name, first, prefix, answer string }{
		{"terminated", "SELECT 1;", "", afreport.MayMergeUnknown},
		{"prior_loss", "DELETE FROM orders WHERE id=1;", "", afreport.MayMergeNo},
		{"partial", "DELETE FROM orders WHERE id=1;", "BEGIN; DELETE FROM orders WHERE id=3; COMMIT; ", afreport.MayMergeUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, done := requireDatabase(t, "interruption_"+tc.name)
			defer done()
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			admin, err := pgx.Connect(ctx, db.url.Reveal())
			require.NoError(t, err)
			defer admin.Close(context.Background())
			killed := make(chan error, 1)
			go func() {
				killed <- stopSleepingMigration(ctx, admin)
			}()
			r := rehearse(t, db, map[string]string{
				"0001.sql": tc.first,
				"0002.sql": tc.prefix + "SET LOCAL application_name='af_interruption_fixture'; DELETE FROM orders WHERE id=2; SELECT pg_sleep(30);",
			})
			require.NoError(t, <-killed)
			full := insights.Full{Rehearsal: &r}.Measured()
			require.True(t, full.IsBlocked(), full.Explain())
			require.False(t, r.Broke())
			if tc.prefix == "" {
				require.Equal(t, 1, r.CommittedFiles)
				require.False(t, r.RecordsSkipped)
			} else {
				require.Zero(t, r.CommittedFiles)
				require.True(t, r.RecordsSkipped)
				require.Contains(t, r.Error, "Records were not compared")
			}
			require.Equal(t, tc.answer, migrationAnswer(full))
			require.Empty(t, full.PlanFindings)
			require.Empty(t, full.Plans)
			var kept, third bool
			require.NoError(t, db.conn.QueryRow(ctx, "SELECT EXISTS(SELECT FROM orders WHERE id=2), EXISTS(SELECT FROM orders WHERE id=3)").Scan(&kept, &third))
			require.True(t, kept)
			require.Equal(t, tc.prefix == "", third)
			if tc.answer == afreport.MayMergeNo {
				require.Len(t, r.Records, 1)
				require.Contains(t, r.Records[0].Detail, "lost 1 record")
			} else {
				require.Empty(t, r.Records)
				require.Contains(t, full.Explain(), "Could not tell")
			}
		})
	}
	t.Run("connections", func(t *testing.T) {
		db, done := requireDatabase(t, "interruption_connections")
		defer done()
		ctx := t.Context()
		login, err := url.Parse(db.url.Reveal())
		require.NoError(t, err)
		role := "af_limit_" + hex.EncodeToString(randomBytes(8))
		password := hex.EncodeToString(randomBytes(24))
		_, err = db.conn.Exec(ctx, "CREATE ROLE "+role+" LOGIN CONNECTION LIMIT 0 PASSWORD '"+password+"'")
		require.NoError(t, err)
		defer func() {
			_, err := db.conn.Exec(context.Background(), "DROP ROLE "+role)
			require.NoError(t, err)
		}()
		login.User = url.UserPassword(role, password)
		db.url = secrets.New(login.String())
		r := rehearse(t, db, map[string]string{"0001.sql": "SELECT 1;"})
		require.Equal(t, insights.Interruption("too_many_connections"), r.Interrupted)
		require.Equal(t, afreport.MayMergeUnknown, migrationAnswer(insights.Full{Rehearsal: &r}))
		require.Zero(t, r.RecordsCompared)
		require.Empty(t, r.Records)
	})
}

func randomBytes(n int) []byte {
	data := make([]byte, n)
	rand.Read(data)
	return data
}

func migrationAnswer(full insights.Full) string {
	findings, m := afgate.MigrationFindings(full, afreport.Configure(nil))
	return (afreport.Run{Findings: findings, Migration: m}).Answer().MayMerge
}

// Only the marked sleeper on this test's private database can be stopped.
func stopSleepingMigration(ctx context.Context, admin *pgx.Conn) error {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	for {
		var stopped bool
		err := admin.QueryRow(ctx, `SELECT pg_terminate_backend(pid)
FROM pg_stat_activity WHERE datname=current_database() AND application_name='af_interruption_fixture'
AND state='active' AND wait_event='PgSleep' AND query LIKE 'SELECT pg_sleep(30)%'`).Scan(&stopped)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if stopped {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(30 * time.Millisecond):
		}
	}
}

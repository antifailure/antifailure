package env

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// A table of numbers written with a plus could never be published: masking made
// another number that looked real, and the scan refused all of them.
func TestARefreshPublishesATableOfPhoneNumbers(t *testing.T) {
	requirePsql(t)
	const seed = `psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -c "` +
		`CREATE TABLE people (id int primary key, phone text, mobile_phone varchar(15), home_phone text); ` +
		`INSERT INTO people SELECT i, '+1415555' || lpad(i::text, 4, '0'), '4477009' || lpad(i::text, 5, '0'), ` +
		`'(415) 555-' || lpad(i::text, 4, '0') FROM generate_series(1, 200) i;"`
	for name, off := range map[string]bool{"masked": false, "masking of the column is off": true} {
		t.Run(name, func(t *testing.T) {
			url := seedCandidate(t)
			root := t.TempDir()
			o := refreshOrchestrator(t, root, seed)
			if off {
				require.NoError(t, os.WriteFile(filepath.Join(root, "masking.yaml"),
					[]byte("rules:\n  - {table: people, column: phone, transform: preserve, why: a test}\n"), 0o600))
				o.opts.Manifest.Database.MaskingRules = "masking.yaml"
			}
			hooks, _ := refreshHooks(t, o)
			ctx := context.Background()
			require.NoError(t, hooks.mask(ctx, secrets.New(url)))
			_, err := hooks.verify(ctx, secrets.New(url))
			if off {
				require.Equal(t, aferrors.AFMSK002, codeOf(err))
				require.ErrorContains(t, err, "people.phone")
				return
			}
			require.NoError(t, err)
			conn, err := pgx.Connect(ctx, url)
			require.NoError(t, err)
			defer func() { _ = conn.Close(ctx) }()
			var made int
			require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM people WHERE phone ~ '^\+1000\d{7}$'
				AND mobile_phone ~ '^1000\d{8}$' AND home_phone ~ '^\(000\) \d{3}-\d{4}$'`).Scan(&made))
			require.Equal(t, 200, made)
		})
	}
}

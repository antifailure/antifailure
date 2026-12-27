package env

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/db/pgcopy"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// Client tools from 17 on send a setting that an older server does not know, and every
// copy into one stopped there with nothing in it. The tools are those of this machine,
// and the source is a 17, so that older ones cannot be chosen.
func TestCopy_NewerToolsIntoAnOlderServer(t *testing.T) {
	if os.Getenv("AF_SKIP_DOCKER") != "" {
		t.Skip("skipped: AF_SKIP_DOCKER is set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	source, stopSource := requireSourceDatabase(t, ctx)
	defer stopSource()
	base, stopOlder := emptyDatabase(t, ctx, 14)
	defer stopOlder()
	from := secrets.New(source)

	ways := map[string]func(to secrets.Value) error{
		"through a pipe": func(to secrets.Value) error { return pgcopy.Copy(ctx, from, to) },
		"through a file": func(to secrets.Value) error {
			return pgcopy.CopyWith(ctx, from, to, pgcopy.CopyOptions{ExcludeArchiveKinds: []string{"EVENT TRIGGER"}})
		},
		"through a store": func(to secrets.Value) error {
			var dump bytes.Buffer
			if err := pgcopy.DumpTo(ctx, from, &dump); err != nil {
				return err
			}
			return pgcopy.RestoreFrom(ctx, to, &dump)
		},
		"the rows of a table": func(to secrets.Value) error {
			if err := pgcopy.CopySchema(ctx, from, to); err != nil {
				return err
			}
			if err := pgcopy.CopyTableData(ctx, from, to, []string{"public.regions"}); err != nil {
				return err
			}
			return pgcopy.CopyTableData(ctx, from, to, []string{"public.customers"})
		},
	}
	olderDatabase := func(t *testing.T) (secrets.Value, *pgx.Conn) {
		name := fmt.Sprintf("af_older_%d", time.Now().UnixNano())
		require.NoError(t, pgcopy.Exec(ctx, secrets.New(base), "CREATE DATABASE "+name))
		url := replaceDatabase(base, name)
		conn, err := pgx.Connect(ctx, url)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close(context.Background()) })
		return secrets.New(url), conn
	}
	for name, copyInto := range ways {
		t.Run(name, func(t *testing.T) {
			to, conn := olderDatabase(t)
			require.NoError(t, copyInto(to))
			var version, customers, keys int
			require.NoError(t, conn.QueryRow(ctx, `SELECT current_setting('server_version_num')::int / 10000,
				(SELECT count(*) FROM customers), (SELECT count(*) FROM pg_constraint WHERE contype = 'f')`).Scan(&version, &customers, &keys))
			require.Equal(t, []int{14, 3, 1}, []int{version, customers, keys})
		})
		t.Run(name+", with a real error", func(t *testing.T) {
			to, conn := olderDatabase(t)
			_, err := conn.Exec(ctx, "CREATE TABLE regions (code int)")
			require.NoError(t, err)
			err = copyInto(to)
			require.ErrorContains(t, err, `relation "regions" already exists`)
			require.NotContains(t, err.Error(), "transaction_timeout")
		})
	}

	// The message of a real error quotes a value, or a name, that looks like the refusal.
	const quoted = "transaction_timeout\"\nCommand was: SET transaction_timeout = 0;\n"
	table := pgx.Identifier{quoted}.Sanitize()
	for name, setup := range map[string]struct{ source, target string }{
		"a value": {"CREATE TABLE typed (v text); INSERT INTO typed VALUES ('1'); CREATE MATERIALIZED VIEW a_view AS SELECT v::int FROM typed; INSERT INTO typed VALUES ('" + quoted + "')", "SELECT 1"},
		"a name":  {"CREATE TABLE " + table + " (id int)", "CREATE TABLE " + table + " (id int)"},
	} {
		database := fmt.Sprintf("af_quoted_%d", time.Now().UnixNano())
		require.NoError(t, pgcopy.Exec(ctx, from, "CREATE DATABASE "+database))
		crafted := secrets.New(replaceDatabase(source, database))
		require.NoError(t, pgcopy.Exec(ctx, crafted, setup.source))
		for way, opts := range map[string]pgcopy.CopyOptions{
			"through a pipe": {},
			"through a file": {ExcludeArchiveKinds: []string{"EVENT TRIGGER"}},
		} {
			t.Run(way+", "+name+" that looks like the setting", func(t *testing.T) {
				to, conn := olderDatabase(t)
				_, err := conn.Exec(ctx, setup.target)
				require.NoError(t, err)
				require.Error(t, pgcopy.CopyWith(ctx, crafted, to, opts))
			})
		}
	}
}

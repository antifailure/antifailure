package cli

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
)

func TestPgurlPublicationFailureInJSON(t *testing.T) {
	ctx := t.Context()
	base := gateMaintenanceURL()
	admin, err := pgx.Connect(ctx, base)
	if err != nil && os.Getenv("AF_REQUIRE_DATABASE") == "" {
		t.Skip("Postgres unavailable")
	}
	require.NoError(t, err)
	defer func() { _ = admin.Close(ctx) }()
	role := "test_" + strings.ToLower(rand.Text())
	_, err = admin.Exec(ctx, "CREATE ROLE "+role+" CREATEDB")
	require.NoError(t, err)
	defer func() {
		rows, e := admin.Query(ctx, "SELECT datname FROM pg_database WHERE datdba=$1::regrole", role)
		require.NoError(t, e)
		names, e := pgx.CollectRows(rows, pgx.RowTo[string])
		require.NoError(t, e)
		for _, name := range names {
			id := pgx.Identifier{name}.Sanitize()
			_, e = admin.Exec(ctx, "ALTER DATABASE "+id+" IS_TEMPLATE false")
			require.NoError(t, e)
			_, e = admin.Exec(ctx, "DROP DATABASE "+id)
			require.NoError(t, e)
		}
		_, e = admin.Exec(ctx, "DROP ROLE "+role)
		require.NoError(t, e)
	}()
	u, err := url.Parse(base)
	require.NoError(t, err)
	q := u.Query()
	q.Set("options", "-crole="+role)
	u.RawQuery = q.Encode()
	var major int
	require.NoError(t, admin.QueryRow(ctx, "SELECT current_setting('server_version_num')::int / 10000").Scan(&major))
	e := testEnv()
	e.WorkDir = t.TempDir()
	e.Getenv = func(k string) string {
		return map[string]string{"PGURL_ADMIN_URL": u.String(), "TEST_STORE": e.WorkDir}[k]
	}
	manifest := fmt.Sprintf(`version: 1
name: testpublish
services:
  - {name: web, kind: web, port: 8000}
database:
  provider: pgurl
  version: %d
  golden: {storage: local, storage_url: $TEST_STORE}
checks:
  - {name: testcheck, command: echo, service: web}
`, major)
	require.NoError(t, os.WriteFile(filepath.Join(e.WorkDir, "antifailure.yaml"), []byte(manifest), 0600))
	for _, mode := range []string{"text", "json", "flag"} {
		t.Run(mode, func(t *testing.T) {
			var out bytes.Buffer
			e.Out = NewOutput(&out, &out)
			cmd := newGoldenRefreshCommand(e)
			args := []string{"--branch", "test"}
			if mode == "json" {
				e.Out.Format = FormatJSON
			}
			if mode == "flag" {
				args = append(args, "--json")
			}
			cmd.SetArgs(args)
			err := cmd.ExecuteContext(ctx)
			require.NoError(t, err, out.String())
			if mode == "text" {
				require.Contains(t, prose(out.String()), "could not be published")
				return
			}
			var doc struct {
				Verified     bool
				PublishError string `json:"publish_error"`
			}
			require.NoError(t, json.Unmarshal(out.Bytes(), &doc))
			require.True(t, doc.Verified)
			require.Contains(t, doc.PublishError, "may not create roles")
		})
	}
}

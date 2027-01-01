package mysql_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/datastore/mysql"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/testutil/branchowner"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

func TestABranchBelongsToTheCheckoutThatMadeIt(t *testing.T) {
	server := secrets.New(ownServer(t).URL.Reveal() + "?tls=false")
	root := admin(t, server, "")
	count := func(query string, args ...any) (n int) {
		require.NoError(t, root.QueryRow(query, args...).Scan(&n))
		return n
	}
	open := func(owner *dockerutil.Owner, address secrets.Value) branchowner.Store {
		p, err := mysql.New(mysql.Options{ServerURL: address, OwnUsers: true, Name: "shop", Owner: owner})
		require.NoError(t, err)
		t.Cleanup(func() { _ = p.Close() })
		return p
	}
	branchowner.Run(t, branchowner.Engine{
		Server: server, Open: open,
		Admin: func(statement string) { exec(t, root, statement) },
		Table: func(database, table string) string {
			return "CREATE TABLE " + database + "." + table + " (id INT PRIMARY KEY)"
		},
		Has: func(database, table string) bool {
			return count("SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = ? AND TABLE_NAME = ?", database, table) == 1
		},
		Run: func(branch secrets.Value, statement string) error {
			_, err := admin(t, branch, mysql.DatabaseOf(branch)).Exec(statement)
			return err
		},
		Tamper: []string{"SELECT meta FROM af_catalog.owned", "UPDATE af_catalog.owned SET meta = '{}' WHERE name = '%s'",
			"DELETE FROM af_catalog.owned WHERE name = '%s'", "REPLACE INTO af_catalog.owned VALUES ('%s', '{}')",
			"DROP DATABASE af_catalog"},
		Listing: "SELECT SCHEMA_NAME", BeforeDrop: "GET_LOCK", BeforeCreate: "GET_LOCK", BeforeFill: "CREATE TABLE `seed`", LetIn: "GET_LOCK", LetInNew: 2,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	defer cancel()
	p := open(&dockerutil.Owner{Hash: "o"}, server)
	golden, err := p.RefreshGolden(ctx, provider.GoldenSpec{RulesHash: "r", Provenance: "app",
		Verify: func(context.Context, secrets.Value) (string, error) { return "made up", nil }})
	require.NoError(t, err)
	b, err := p.Branch(ctx, golden.ID, "app")
	require.NoError(t, err)
	address, err := p.ConnString(ctx, b)
	require.NoError(t, err)

	t.Run("an application cannot keep its branch by a lock", func(t *testing.T) {
		app, err := admin(t, address, b.ProviderRef).Conn(ctx)
		require.NoError(t, err)
		defer func() { _ = app.Close() }()
		var got int
		require.NoError(t, app.QueryRowContext(ctx, "SELECT GET_LOCK(?, 0)", b.ProviderRef).Scan(&got))
		require.Equal(t, 1, got)
		// Waiting for a lock takes a minute and then fails.
		require.NoError(t, p.Destroy(ctx, b))
	})
	t.Run("an application that dropped its database leaves no user", func(t *testing.T) {
		_, err := p.Branch(ctx, golden.ID, "app")
		require.NoError(t, err)
		exec(t, admin(t, address, ""), "DROP DATABASE "+b.ProviderRef)
		require.NoError(t, open(&dockerutil.Owner{Hash: "another"}, server).Destroy(ctx, b), "there is no branch to refuse")
		require.Equal(t, 1, count("SELECT COUNT(*) FROM af_catalog.owned WHERE name = ?", b.ProviderRef), "it is not theirs to forget")
		require.NoError(t, p.Destroy(ctx, b))
		require.Zero(t, count("SELECT COUNT(*) FROM mysql.user WHERE user = ?", b.ProviderRef))
		require.Zero(t, count("SELECT COUNT(*) FROM af_catalog.owned WHERE name = ?", b.ProviderRef))
	})
}

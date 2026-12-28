package clickhouse_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/datastore/clickhouse"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/testutil/branchowner"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

func TestABranchBelongsToTheCheckoutThatMadeIt(t *testing.T) {
	server := ownServer(t).URL
	run := func(target secrets.Value, sql string) (string, error) {
		return request(context.Background(), target, sql, nil)
	}
	admin := func(sql string) string {
		out, err := run(server, sql)
		require.NoError(t, err, sql)
		return out
	}
	table := func(database, table string) string {
		return "CREATE TABLE " + database + "." + table + " (id UInt8) ENGINE = MergeTree ORDER BY id"
	}
	open := func(owner *dockerutil.Owner, address secrets.Value) branchowner.Store {
		p, err := clickhouse.New(clickhouse.Options{ServerURL: address, OwnUsers: true, Name: "events", Owner: owner})
		require.NoError(t, err)
		t.Cleanup(func() { _ = p.Close() })
		return p
	}
	branchowner.Run(t, branchowner.Engine{
		Server: server, Open: open,
		Admin: func(sql string) { admin(sql) },
		Table: table,
		Has: func(database, table string) bool {
			return admin("SELECT count() FROM system.tables WHERE database = '"+database+"' AND name = '"+table+"'") == "1\n"
		},
		Run: func(branch secrets.Value, sql string) error { _, err := run(branch, sql); return err },
		Tamper: []string{"ALTER DATABASE %s MODIFY COMMENT 'mine'", "DROP DATABASE %s",
			"CREATE DATABASE another", "RENAME DATABASE %s TO another"},
		Listing: "SELECT name, comment FROM system.databases", BeforeDrop: "DROP USER",
		BeforeCreate: "CREATE DATABASE", BeforeFill: "CREATE TABLE", LetIn: "CREATE USER", LetInNew: 1,
	})

	// One case leaves a user without a database, and removing that branch again takes it.
	require.Equal(t, "0\n", admin("SELECT count() FROM system.users WHERE name LIKE 'af_env_%'"))

	t.Run("a branch that is not empty is not filled", func(t *testing.T) {
		ctx := context.Background()
		p := open(nil, server)
		golden, err := p.RefreshGolden(ctx, provider.GoldenSpec{RulesHash: "r", Provenance: "stale",
			Verify: func(context.Context, secrets.Value) (string, error) { return "made up", nil }})
		require.NoError(t, err)
		b, err := p.Branch(ctx, golden.ID, "stale")
		require.NoError(t, err)
		require.NoError(t, p.Destroy(ctx, b))
		address := branchowner.Before(t, server, "DROP USER", 1, func() { admin(table(b.ProviderRef, "planted")) })
		_, err = open(nil, address).Branch(ctx, golden.ID, "stale")
		require.ErrorContains(t, err, "before it was filled")
		there, err := p.CheckBranch(ctx, "stale")
		require.NoError(t, err)
		require.False(t, there)
	})
	t.Run("an application sees no record but its own", func(t *testing.T) {
		ctx := context.Background()
		p := open(&dockerutil.Owner{Hash: "o"}, server)
		golden, err := p.RefreshGolden(ctx, provider.GoldenSpec{RulesHash: "r", Provenance: "seen",
			Verify: func(context.Context, secrets.Value) (string, error) { return "made up", nil }})
		require.NoError(t, err)
		one, err := p.Branch(ctx, golden.ID, "one")
		require.NoError(t, err)
		_, err = p.Branch(ctx, golden.ID, "two")
		require.NoError(t, err)
		address, err := p.ConnString(ctx, one)
		require.NoError(t, err)
		seen, err := run(address, "SELECT name FROM system.databases WHERE comment != ''")
		require.NoError(t, err)
		require.Equal(t, one.ProviderRef+"\n", seen)
	})
}

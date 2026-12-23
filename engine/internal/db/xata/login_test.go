package xata

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/db/pgcopy"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

func passwordOf(t *testing.T, conn secrets.Value) string {
	t.Helper()
	u, err := url.Parse(conn.Reveal())
	require.NoError(t, err)
	password, _ := u.User.Password()
	return password
}

func TestACopyOpensWithAPasswordNoBranchAboveItHas(t *testing.T) {
	admin := requirePostgres(t)
	f := newFakeXata(t, admin)
	p := providerOver(t, f)
	ctx := context.Background()
	root, err := p.parentBranch(ctx)
	require.NoError(t, err)
	gv, err := p.RefreshGolden(ctx, provider.GoldenSpec{Version: localMajor(t, admin), RulesHash: "login001"})
	require.NoError(t, err)
	b, err := p.Branch(ctx, gv.ID, "env_login")
	require.NoError(t, err)

	seen := map[string]string{}
	for name, id := range map[string]string{"production": root.ID, "golden": gv.ProviderRef, "copy": b.ProviderRef} {
		conn, err := p.client.ConnectionString(ctx, id)
		require.NoError(t, err)
		require.NoError(t, pgcopy.Ping(ctx, conn), "%s does not open with the password it reports", name)
		password := passwordOf(t, conn)
		require.Empty(t, seen[password], "%s and %s open with one password", name, seen[password])
		seen[password] = name
	}
	require.Equal(t, passwordOf(t, secrets.New(admin)), passwordOf(t, mustConn(t, p, root.ID)), "production's password was changed")
	for _, path := range f.PathsSeen() {
		require.False(t, strings.HasPrefix(path, "POST ") && strings.Contains(path, root.ID), "a write was sent to production: %s", path)
	}
}

func mustConn(t *testing.T, p *Provider, id string) secrets.Value {
	t.Helper()
	conn, err := p.client.ConnectionString(context.Background(), id)
	require.NoError(t, err)
	return conn
}

func TestAKeyThatMayNotRotateIsToldWhichScopeIsMissing(t *testing.T) {
	admin := requirePostgres(t)
	f := newFakeXata(t, admin)
	p := providerOver(t, f)
	f.FailOnce(http.MethodPost, "/credentials/rotate", http.StatusForbidden, "missing scope")
	_, err := p.RefreshGolden(context.Background(), provider.GoldenSpec{Version: localMajor(t, admin), RulesHash: "login002"})
	require.ErrorContains(t, err, "credentials:write")
	branches, err := p.client.ListBranches(context.Background())
	require.NoError(t, err)
	require.Len(t, branches, 1, "the candidate that opens with production's password was left behind")
}

func TestOnlyACopyThisProviderMadeIsGivenAPassword(t *testing.T) {
	f := newFakeXata(t, requirePostgres(t))
	p := providerOver(t, f)
	ctx := context.Background()
	root, err := p.parentBranch(ctx)
	require.NoError(t, err)
	require.ErrorContains(t, p.ownLogin(ctx, root.ID), "not a copy")
	p.discard(ctx, root.ID)
	_, err = p.client.GetBranch(ctx, root.ID)
	require.NoError(t, err, "production was deleted as a failed candidate")
}

func TestNoAddressIsHandedOutForACopyThatOpensProduction(t *testing.T) {
	f := newFakeXata(t, requirePostgres(t))
	p := providerOver(t, f)
	ctx := context.Background()
	root, err := p.parentBranch(ctx)
	require.NoError(t, err)
	// As an earlier version made it: created, and nothing more.
	old, err := p.client.CreateBranch(ctx, CreateBranchRequest{Name: PrefixEnv + "old", ParentID: root.ID, Description: "gv"})
	require.NoError(t, err)
	b := provider.Branch{EnvID: "old", ProviderRef: old.ID}
	_, err = p.ConnString(ctx, b, provider.ConnDirect)
	require.ErrorContains(t, err, "af up")
	b, err = p.Branch(ctx, "gv", "old")
	require.NoError(t, err)
	_, err = p.ConnString(ctx, b, provider.ConnDirect)
	require.NoError(t, err)
}

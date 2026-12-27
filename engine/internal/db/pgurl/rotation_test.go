package pgurl

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/golden"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// Rotate only the disposable admin role created by this test.
func rotatingAdmin(t *testing.T) (*Provider, func() *Provider) {
	t.Helper()
	root, ctx := newProvider(t)
	require.NoError(t, root.closeMaintenance(ctx))
	role := testRole()
	require.NoError(t, root.exec(ctx, "CREATE ROLE "+role+" LOGIN CREATEDB CREATEROLE PASSWORD "+testVerifier(t, "before")))
	t.Cleanup(func() { require.NoError(t, root.exec(ctx, "DROP ROLE "+role)) })
	u, err := url.Parse(root.admin.Reveal())
	require.NoError(t, err)
	if u.Path == "/postgres" {
		require.NoError(t, root.exec(ctx, "GRANT CONNECT ON DATABASE postgres TO "+role))
		t.Cleanup(func() { require.NoError(t, root.exec(ctx, "REVOKE CONNECT ON DATABASE postgres FROM "+role)) })
	}
	login := func(password string) *Provider {
		u.User = url.UserPassword(role, password)
		return loginProvider(t, u.String(), "CREATE TABLE test_rows(id int)")
	}
	return login("before"), func() *Provider {
		require.NoError(t, root.exec(ctx, "ALTER ROLE "+role+" PASSWORD "+testVerifier(t, "after")))
		return login("after")
	}
}

func TestRotationKeepsUnusedGolden(t *testing.T) {
	ctx := t.Context()
	p, rotate := rotatingAdmin(t)
	spec := testSpec()
	spec.Version = p.major
	spec.Provenance = testRole()
	publish := func() provider.GoldenVersion {
		g, err := p.RefreshGolden(ctx, spec)
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, p.DestroyGolden(context.Background(), g.ID)) })
		return g
	}
	old := publish()
	p = rotate()
	collect := func() {
		versions, err := p.ListGoldens(ctx)
		require.NoError(t, err)
		var own []golden.Version
		for _, g := range versions {
			if g.Provenance == spec.Provenance {
				own = append(own, golden.ForRetention(g))
			}
		}
		for _, d := range golden.Sweep(own, 1) {
			if d.Remove {
				require.NoError(t, p.DestroyGolden(ctx, d.Version.ID))
			}
		}
	}
	collect()
	_, found, err := p.lookup(ctx, old.ProviderRef)
	require.NoError(t, err)
	require.True(t, found, "collection removed the last sealed golden")
	_, err = p.Branch(ctx, old.ID, testRole())
	require.ErrorContains(t, err, "af golden refresh")
	fresh := publish()
	collect()
	_, found, err = p.lookup(ctx, old.ProviderRef)
	require.NoError(t, err)
	require.False(t, found)
	require.NoError(t, openAs(t, p, branchOf(t, p, fresh.ID, testRole())).Ping(ctx))
}

func TestRotationLeavesOrphanAndRefreshes(t *testing.T) {
	ctx := t.Context()
	p, rotate := rotatingAdmin(t)
	spec := testSpec()
	spec.Version = p.major
	g, err := p.RefreshGolden(ctx, spec)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, p.DestroyGolden(context.Background(), g.ID)) })
	b, err := p.Branch(ctx, g.ID, testRole())
	require.NoError(t, err)
	name := quoteIdent(b.ProviderRef)
	t.Cleanup(func() { require.NoError(t, p.exec(context.Background(), "DROP ROLE IF EXISTS "+name)) })
	require.NoError(t, p.stopRole(ctx, b.ProviderRef))
	require.NoError(t, p.exec(ctx, "DROP DATABASE "+name))
	p = rotate()
	var notes []string
	p.ReportProgressTo(func(line string) { notes = append(notes, line) })
	fresh, err := p.RefreshGolden(ctx, spec)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, p.DestroyGolden(context.Background(), fresh.ID)) })
	require.True(t, fresh.Verified)
	require.Contains(t, strings.Join(notes, " "), b.ProviderRef)
	var count int
	queryAdmin(t, p.admin.Reveal(), "SELECT count(*) FROM pg_roles WHERE rolname=$1", b.ProviderRef, &count)
	require.Equal(t, 1, count)
}

func TestUpgradeKeepsAttestedGolden(t *testing.T) {
	p, ctx := newProvider(t)
	old := refresh(t, p, ctx)
	row, _, err := p.lookup(ctx, old.ProviderRef)
	require.NoError(t, err)
	row.meta.Seal = ""
	require.NoError(t, p.comment(ctx, old.ProviderRef, row.meta))
	spec := testSpec()
	spec.Version = p.major
	spec.Verify = nil
	unchecked, err := p.RefreshGolden(ctx, spec)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, p.DestroyGolden(ctx, unchecked.ID)) })
	listed, err := p.ListGoldens(ctx)
	require.NoError(t, err)
	var versions []golden.Version
	for _, g := range listed {
		if g.ID == old.ID || g.ID == unchecked.ID {
			require.False(t, g.Verified)
			versions = append(versions, golden.ForRetention(g))
		}
	}
	require.Len(t, versions, 2)
	for _, d := range golden.Sweep(versions, 1) {
		if d.Remove {
			require.NoError(t, p.DestroyGolden(ctx, d.Version.ID))
		}
	}
	_, found, err := p.lookup(ctx, unchecked.ProviderRef)
	require.NoError(t, err)
	require.False(t, found)
	_, found, err = p.lookup(ctx, old.ProviderRef)
	require.NoError(t, err)
	require.True(t, found)
	_, err = p.Branch(ctx, old.ID, testRole())
	require.ErrorContains(t, err, "older version")
}

func TestOrphanProgressCountsUnexpectedNames(t *testing.T) {
	p, ctx := newProvider(t)
	name := branchPrefix + testRole() + "\nnot-a-note"
	require.NoError(t, p.exec(ctx, "CREATE ROLE "+quoteIdent(name)))
	t.Cleanup(func() { require.NoError(t, p.exec(ctx, "DROP ROLE "+quoteIdent(name))) })
	require.NoError(t, p.exec(ctx, "COMMENT ON ROLE "+quoteIdent(name)+" IS 'bad'"))
	var notes []string
	p.ReportProgressTo(func(s string) { notes = append(notes, s) })
	refresh(t, p, ctx)
	note := strings.Join(notes, " ")
	require.NotContains(t, note, "not-a-note")
	require.Contains(t, note, "1")
}

func TestRepeatedAdminQuery(t *testing.T) {
	raw, err := url.Parse(requirePostgres(t))
	require.NoError(t, err)
	q := raw.Query()
	q.Add("user", raw.User.Username())
	pass, _ := raw.User.Password()
	q.Set("password", pass)
	q.Set("dbname", strings.TrimPrefix(raw.Path, "/"))
	raw.RawQuery = q.Encode()
	p := loginProvider(t, raw.String(), "")
	g := refresh(t, p, t.Context())
	b := branchOf(t, p, g.ID, testRole())
	var login, db string
	require.NoError(t, openAs(t, p, b).QueryRow(t.Context(), "select current_user,current_database()").Scan(&login, &db))
	require.Equal(t, b.ProviderRef, login)
	require.Equal(t, b.ProviderRef, db)
	q.Add("user", "another")
	raw.RawQuery = q.Encode()
	_, _, err = normalize(secrets.New(raw.String()), "V")
	require.Error(t, err)
}

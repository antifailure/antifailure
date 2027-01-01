package pgurl

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// as is the same server, used by another checkout.
func as(p *Provider, hash string) *Provider {
	q := *p
	q.owner = &dockerutil.Owner{Hash: hash, Folder: func(h string) string {
		return map[string]string{"theirs": "/their/checkout"}[h]
	}}
	return &q
}

func TestCheckBranch_SaysWhoseDatabaseItIs(t *testing.T) {
	p, ctx := newProvider(t)
	gv := refresh(t, p, ctx)
	mine, theirs := as(p, "mine"), as(p, "theirs")
	const env = "env-owner-test"
	there, err := mine.CheckBranch(ctx, env)
	require.NoError(t, err)
	require.False(t, there)

	b, err := theirs.Branch(ctx, gv.ID, env)
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Destroy(context.Background(), provider.Branch{EnvID: env}) })
	_, err = theirs.CheckBranch(ctx, env)
	require.NoError(t, err)

	// Taking it over with af up does not make it ours.
	found, err := mine.Branch(ctx, gv.ID, env)
	require.NoError(t, err)
	require.Equal(t, b.ProviderRef, found.ProviderRef)
	there, err = mine.CheckBranch(ctx, env)
	require.True(t, there)
	require.ErrorContains(t, err, "/their/checkout")

	// One that an older af made carries no owner.
	r, _, err := p.lookup(ctx, b.ProviderRef)
	require.NoError(t, err)
	r.meta.Labels = nil
	require.NoError(t, p.comment(ctx, b.ProviderRef, r.meta))
	_, err = mine.CheckBranch(ctx, env)
	require.ErrorContains(t, err, "an older af")
	var coded *aferrors.Error
	require.True(t, aferrors.As(err, &coded))
	require.Equal(t, aferrors.AFRUN058, coded.Code())

	// And one that no af made is not an app copy's at all.
	require.NoError(t, p.comment(ctx, b.ProviderRef, meta{}))
	_, err = mine.CheckBranch(ctx, env)
	require.True(t, aferrors.As(err, &coded))
	require.Equal(t, aferrors.AFDB036, coded.Code())
	require.NoError(t, p.comment(ctx, b.ProviderRef, r.meta))

	n, err := mine.Sessions(ctx, env)
	require.NoError(t, err)
	require.Zero(t, n)
	var url secrets.Value
	url, err = p.ConnString(ctx, b, provider.ConnDirect)
	require.NoError(t, err)
	conn, err := pgx.Connect(ctx, url.Reveal())
	require.NoError(t, err)
	n, err = mine.Sessions(ctx, env)
	require.NoError(t, err)
	require.Equal(t, 1, n)
	require.NoError(t, conn.Close(ctx))
}

func TestDestroy_LeavesADatabaseThatThisCheckoutDidNotMake(t *testing.T) {
	p, ctx := newProvider(t)
	gv := refresh(t, p, ctx)
	mine, theirs := as(p, "mine"), as(p, "theirs")
	const env = "env-down-test"
	t.Cleanup(func() { _ = p.Destroy(context.Background(), provider.Branch{EnvID: env}) })
	there := func(b provider.Branch) bool {
		_, found, err := p.lookup(ctx, b.ProviderRef)
		require.NoError(t, err)
		return found
	}
	plain := func(ctx context.Context) context.Context { return ctx }
	sweep, takeOver := dockerutil.AnyOwner, dockerutil.TakeOver
	for _, c := range []struct {
		name  string
		owner string
		as    func(context.Context) context.Context
		gone  bool
		says  string
	}{
		{"made here", "mine", plain, true, ""},
		{"made by another checkout", "theirs", plain, false, "/their/checkout"},
		{"another checkout's, take over", "theirs", takeOver, false, "/their/checkout"},
		{"another checkout's of this machine, a sweep", "theirs", sweep, true, ""},
		{"another machine's", "far", plain, false, "another machine"},
		{"another machine's, a sweep", "far", sweep, false, "another machine"},
		{"another machine's, take over", "far", takeOver, true, ""},
		{"an older af's", "", plain, false, "an older af"},
		{"an older af's, a sweep", "", sweep, false, "an older af"},
		{"an older af's, take over", "", takeOver, true, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			made, err := as(p, c.owner).Branch(ctx, gv.ID, env)
			require.NoError(t, err)
			// af up takes over the one that is there, and has its name from then on.
			b, err := mine.Branch(ctx, gv.ID, env)
			require.NoError(t, err)
			require.Equal(t, made.ProviderRef, b.ProviderRef)
			require.True(t, made.New)
			require.False(t, b.New)
			if !strings.Contains(c.name, ", ") && !c.gone {
				require.ErrorContains(t, mine.Reset(ctx, b), c.says)
			}
			err = mine.Destroy(c.as(ctx), b)
			require.Equal(t, c.gone, !there(b))
			if c.gone {
				require.NoError(t, err)
				return
			}
			require.ErrorContains(t, err, c.says)
			require.NoError(t, p.Destroy(ctx, b))
		})
	}
	// One that is gone is no reason to stop.
	require.NoError(t, theirs.Destroy(ctx, provider.Branch{EnvID: env}))
}

// Such a login sees that a session is there, and not what it is.
func TestSessions_CountsOneThatTheLoginMayNotRead(t *testing.T) {
	admin := requirePostgres(t)
	root := loginProvider(t, admin, "")
	role := testRole()
	require.NoError(t, root.exec(t.Context(), "CREATE ROLE "+role+" LOGIN CREATEDB CREATEROLE PASSWORD "+testVerifier(t, "pw")))
	t.Cleanup(func() { require.NoError(t, root.exec(context.Background(), "DROP ROLE "+role)) })
	in, err := url.Parse(admin)
	require.NoError(t, err)
	if in.Path == "/postgres" || in.Path == "" {
		require.NoError(t, root.exec(t.Context(), "GRANT CONNECT ON DATABASE postgres TO "+role))
		t.Cleanup(func() {
			require.NoError(t, root.exec(context.Background(), "REVOKE CONNECT ON DATABASE postgres FROM "+role))
		})
	}
	low := *in
	low.User = url.UserPassword(role, "pw")
	p := loginProvider(t, low.String(), "")
	env := testRole()
	b := branchOf(t, p, refresh(t, p, t.Context()).ID, env)
	n, err := p.Sessions(t.Context(), env)
	require.NoError(t, err)
	require.Zero(t, n)

	inside := *in
	inside.Path = "/" + b.ProviderRef
	conn, err := pgx.Connect(t.Context(), inside.String())
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	n, err = p.Sessions(t.Context(), env)
	require.NoError(t, err)
	require.Equal(t, 1, n)
}

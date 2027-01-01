package pgurl

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// The reference on an own server is a name, which the next database gets as well. The number
// that the server gives a database tells them apart, and it stays when one is renamed.
func TestBranchByRefTellsADatabaseFromTheNextOne(t *testing.T) {
	p, ctx := newProvider(t)
	gv := refresh(t, p, ctx)
	b, err := p.Branch(ctx, gv.ID, "env-byref-test")
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Destroy(ctx, provider.Branch{EnvID: "env-byref-test"}) })
	first, err := p.BranchByRef(ctx, b, "")
	require.NoError(t, err)
	require.True(t, first.There)
	require.False(t, first.Renamed)
	require.NotEmpty(t, first.ID)
	require.Contains(t, first.Account, "the server ")
	require.NotContains(t, first.Account, "@")

	db, err := p.open()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	other := b.ProviderRef + "_x"
	_, err = db.ExecContext(ctx, "ALTER DATABASE "+pgx.Identifier{b.ProviderRef}.Sanitize()+" RENAME TO "+pgx.Identifier{other}.Sanitize())
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = db.ExecContext(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{other}.Sanitize()+" WITH (FORCE)")
	})
	got, err := p.BranchByRef(ctx, b, first.ID)
	require.NoError(t, err)
	require.Equal(t, provider.BranchState{There: true, Name: other, Renamed: true, ID: first.ID, Account: first.Account}, got)

	_, err = db.ExecContext(ctx, "DROP DATABASE "+pgx.Identifier{other}.Sanitize()+" WITH (FORCE)")
	require.NoError(t, err)
	again, err := p.Branch(ctx, gv.ID, "env-byref-test")
	require.NoError(t, err)
	require.Equal(t, b.ProviderRef, again.ProviderRef, "the next one has the name")
	at, err := p.ConnString(ctx, again, provider.ConnDirect)
	require.NoError(t, err)
	conn, err := pgx.Connect(ctx, at.Reveal())
	require.NoError(t, err, "and a login that works")
	require.NoError(t, conn.Close(ctx))
	got, err = p.BranchByRef(ctx, b, first.ID)
	require.NoError(t, err)
	require.False(t, got.There)
	got, err = p.BranchByRef(ctx, b, "")
	require.NoError(t, err)
	require.True(t, got.There)
	require.NotEqual(t, first.ID, got.ID)
}

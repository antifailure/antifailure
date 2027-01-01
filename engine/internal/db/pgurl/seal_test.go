package pgurl

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

func TestGoldenRecordMustBeAuthenticated(t *testing.T) {
	p, ctx := newProvider(t)
	g := refresh(t, p, ctx)
	r, found, err := p.lookup(ctx, g.ProviderRef)
	require.NoError(t, err)
	require.True(t, found)
	verified := func(p *Provider, r row) bool { valid, _ := p.sealStatus(r); return valid }
	require.True(t, verified(p, r))
	replaced := r
	replaced.oid++
	require.False(t, verified(p, replaced))
	other := *p
	other.admin = secrets.New("postgres://test:other@localhost/postgres")
	require.False(t, verified(&other, r))
	p.clock = clock.NewFake(g.CreatedAt.Add(60*24*time.Hour - time.Nanosecond))
	require.True(t, verified(p, r))
	p.clock = clock.NewFake(g.CreatedAt.Add(60 * 24 * time.Hour))
	require.False(t, verified(p, r))
	p.clock = clock.NewFake(g.CreatedAt.Add(-time.Second))
	require.False(t, verified(p, r))
	p.clock = clock.New()
	r.meta.Attestation = "untrusted"
	require.NoError(t, p.comment(ctx, r.name, r.meta))
	listed, err := p.ListGoldens(ctx)
	require.NoError(t, err)
	for _, v := range listed {
		if v.ID == g.ID {
			require.False(t, v.Verified, "changed record listed as verified")
		}
	}
	env := testRole()
	name, err := branchName(env)
	require.NoError(t, err)
	_, exists, err := p.lookup(ctx, name)
	require.NoError(t, err)
	require.False(t, exists)
	created, err := p.Branch(ctx, g.ID, env)
	if created.ProviderRef == name && created.From == g.ID {
		t.Cleanup(func() { require.NoError(t, p.Destroy(ctx, created)) })
	}
	require.ErrorContains(t, err, "af golden refresh")
}

func TestLoginCannotBeOverriddenByQuery(t *testing.T) {
	for _, query := range []string{"user=other", "password=other", "host=other", "port=123", "dbname=other", "service=other", "USER=test&user=other"} {
		_, _, err := normalize(secrets.New("postgres://test@localhost/postgres?"+query), "V")
		require.Error(t, err)
	}
}

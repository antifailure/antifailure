package env

import (
	"context"
	"crypto/rand"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/personas"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestPgurlRegistersBarePassword(t *testing.T) {
	o := orchestrator(t, &schema.Database{Provider: schema.DBPgURL}, map[string]string{"PGURL_ADMIN_URL": pgurlTestServer(t)})
	p, err := o.newDatabaseProvider(t.Context())
	require.NoError(t, err)
	defer func() { _ = p.Close() }()
	g, err := p.RefreshGolden(t.Context(), provider.GoldenSpec{Version: p.Capabilities().SupportedVersions[0], RulesHash: "abcdef01", Verify: func(context.Context, secrets.Value) (string, error) { return "test", nil }})
	require.NoError(t, err)
	defer func() { require.NoError(t, p.DestroyGolden(t.Context(), g.ID)) }()
	b, err := p.Branch(t.Context(), g.ID, "test-"+rand.Text()[:12])
	require.NoError(t, err)
	defer func() { require.NoError(t, p.Destroy(t.Context(), b)) }()
	isolateGuardRegistry(t)
	f := newGuardFixture(t, newGuardWorld(t), t.TempDir())
	f.o.envID = b.EnvID
	f.s.dbProv = p
	version, _, _, _, err := f.o.branchFrom(t.Context(), f.s, "gv_second", "test")
	require.NoError(t, err)
	require.Equal(t, g.ID, version)
	conn, err := connectSession(t.Context(), f.o, f.s)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	_, err = conn.Exec(t.Context(), "CREATE TABLE test_rows(n int); INSERT INTO test_rows VALUES(1); ALTER TABLE test_rows ENABLE ROW LEVEL SECURITY; ALTER TABLE test_rows FORCE ROW LEVEL SECURITY")
	require.NoError(t, err)
	_, err = conn.Exec(t.Context(), "SELECT count(*) FROM test_rows")
	require.ErrorContains(t, err, "test_rows")
	stored, _, err := f.o.branchGolden(t.Context(), f.s)
	require.NoError(t, err)
	require.Equal(t, g.ID, stored)
	raw, err := p.ConnString(t.Context(), b, provider.ConnDirect)
	require.NoError(t, err)
	u, err := url.Parse(raw.Reveal())
	require.NoError(t, err)
	pass, ok := u.User.Password()
	require.True(t, ok)
	require.True(t, o.opts.Redactor.String(pass) != pass, "bare password not redacted")
}

func TestPgurlContainerMustMatch(t *testing.T) {
	expected, err := url.Parse("postgres://test:example@host/copy")
	require.NoError(t, err)
	good := "DATABASE_URL=postgres://test:example@relay/copy"
	require.True(t, sameCopyLogin([]string{good}, expected))
	for _, bad := range [][]string{nil, {good, good}, {"DATABASE_URL=postgres://test:other@relay/copy"}, {"DATABASE_URL=postgres://test:example@relay/different"}, {good + "?user=other"}} {
		require.False(t, sameCopyLogin(bad, expected))
	}
}

func TestPgurlCheckUsesRequestedSource(t *testing.T) {
	o := orchestrator(t, &schema.Database{Provider: schema.DBPgURL}, map[string]string{"PGURL_ADMIN_URL": pgurlTestServer(t)})
	ctx := t.Context()
	p, err := o.newDatabaseProvider(ctx)
	require.NoError(t, err)
	defer func() { _ = p.Close() }()
	makeGolden := func(source string) provider.GoldenVersion {
		g, err := p.RefreshGolden(ctx, provider.GoldenSpec{Version: p.Capabilities().SupportedVersions[0], Provenance: source, RulesHash: "abcdef01", Verify: func(context.Context, secrets.Value) (string, error) { return "test", nil }})
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, p.DestroyGolden(context.Background(), g.ID)) })
		return g
	}
	a, b := makeGolden("first"), makeGolden("second")
	id := "test-" + rand.Text()[:12] + "-verify"
	s := &session{dbProv: p}
	first, err := o.scratchBranch(ctx, s, a.ID, id, nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, p.Destroy(ctx, first)) }()
	second, err := o.scratchBranch(ctx, s, b.ID, id, nil)
	require.NoError(t, err)
	defer func() { require.NoError(t, p.Destroy(ctx, second)) }()
	require.Equal(t, b.ID, second.From)
	_, err = o.scratchBranch(ctx, s, "missing", id, nil)
	require.Error(t, err)
}

func TestExpiredPgurlGolden(t *testing.T) {
	ctx := t.Context()
	o := orchestrator(t, &schema.Database{Provider: schema.DBPgURL, SourceURLEnv: "TEST_SOURCE"}, map[string]string{"PGURL_ADMIN_URL": pgurlTestServer(t), "TEST_SOURCE": "postgres://reader@source/db"})
	fake := clock.NewFake(time.Now())
	o.opts.Clock = fake
	p, err := o.newDatabaseProvider(ctx)
	require.NoError(t, err)
	defer func() { _ = p.Close() }()
	o.opts.Manifest.Database.Version = p.Capabilities().SupportedVersions[0]
	identity, err := o.GoldenIdentity()
	require.NoError(t, err)
	g, err := p.RefreshGolden(ctx, provider.GoldenSpec{Version: o.opts.Manifest.Database.Version, Provenance: identity, RulesHash: "abcdef01", Verify: func(context.Context, secrets.Value) (string, error) { return "test", nil }})
	require.NoError(t, err)
	defer func() { require.NoError(t, p.DestroyGolden(ctx, g.ID)) }()
	check := func(t *testing.T, reason string) {
		t.Run("up", func(t *testing.T) {
			_, _, _, _, _, err := o.database(ctx, &session{dbProv: p})
			require.ErrorContains(t, err, reason)
		})
		t.Run("verify", func(t *testing.T) {
			b, err := p.Branch(ctx, g.ID, "test-"+rand.Text())
			if b.ProviderRef != "" {
				defer func() { _ = p.Destroy(ctx, b) }()
			}
			var coded *aferrors.Error
			require.ErrorAs(t, err, &coded)
			require.Contains(t, coded.Message(), reason)
			require.Contains(t, coded.NextStep(), "af golden refresh")
		})
	}
	fake.Advance(61 * 24 * time.Hour)
	check(t, "expired")
	t.Run("legacy", func(t *testing.T) {
		admin, err := pgx.Connect(ctx, pgurlTestServer(t))
		require.NoError(t, err)
		defer func() { _ = admin.Close(ctx) }()
		var stmt string
		require.NoError(t, admin.QueryRow(ctx, `SELECT format('COMMENT ON DATABASE %I IS %L', datname, shobj_description(oid,'pg_database')::jsonb - 'seal') FROM pg_database WHERE datname=$1`, g.ProviderRef).Scan(&stmt))
		_, err = admin.Exec(ctx, stmt)
		require.NoError(t, err)
		check(t, "older version")
	})
}

func TestPgurlVerificationLeavesOtherRunAlive(t *testing.T) {
	ctx := t.Context()
	o := orchestrator(t, &schema.Database{Provider: schema.DBPgURL}, map[string]string{"PGURL_ADMIN_URL": pgurlTestServer(t)})
	o.envID = "test-" + rand.Text()[:12]
	p, err := o.newDatabaseProvider(ctx)
	require.NoError(t, err)
	defer func() { _ = p.Close() }()
	g, err := p.RefreshGolden(ctx, provider.GoldenSpec{Version: p.Capabilities().SupportedVersions[0], RulesHash: "abcdef01", Verify: func(context.Context, secrets.Value) (string, error) { return "test", nil }})
	require.NoError(t, err)
	defer func() { require.NoError(t, p.DestroyGolden(ctx, g.ID)) }()
	b, err := p.Branch(ctx, g.ID, o.envID+"-verify")
	require.NoError(t, err)
	defer func() { require.NoError(t, p.Destroy(ctx, b)) }()
	u, err := p.ConnString(ctx, b, provider.ConnDirect)
	require.NoError(t, err)
	first, err := pgx.Connect(ctx, u.Reveal())
	require.NoError(t, err)
	defer func() { _ = first.Close(ctx) }()
	_, err = o.VerifyGolden(ctx, g.ID)
	require.NoError(t, err)
	require.NoError(t, first.Ping(ctx))
}

func TestCopyServiceTLS(t *testing.T) {
	raw := secrets.New("postgres://test@db/app?sslcert=a&sslkey=b&SSLPASSWORD=fake&sslpassword=other")
	app, migration, _, err := relayDatabaseURLs(raw, raw, nil, false)
	require.NoError(t, err)
	for _, v := range []secrets.Value{app, migration} {
		require.NotContains(t, v.Reveal(), "fake")
		require.NotContains(t, v.Reveal(), "other")
		require.Contains(t, v.Reveal(), "sslcert=a&sslkey=b")
	}
	require.Contains(t, raw.Reveal(), "sslpassword=other")
}

func TestRehearsalServiceTLS(t *testing.T) {
	cmd := &insights.ContainerApplier{}
	got := cmd.Environment(secrets.New("postgres://test@db/app?sslkey=b&SSLPassword=fake"))
	require.Equal(t, []string{"DATABASE_URL=postgres://test@db/app?sslkey=b", "PGAPPNAME=" + insights.MigrationSession}, got)
}

func TestRollingServiceTLS(t *testing.T) {
	ctx := t.Context()
	c := confinedOrchestrator(t, newFakeDB("acmedb"), builtManifest, builtFiles)
	s, err := c.o.open(ctx, "test")
	require.NoError(t, err)
	defer s.close()
	in := previousRelease{envID: c.o.envID + rollingControlSuffix, tree: c.o.opts.Root, manifest: c.o.opts.Manifest}
	prev := c.o.previousOrchestrator(in.envID, in.tree, in.manifest)
	spec, err := c.o.previousSpec(ctx, s, prev, in, provider.Branch{EnvID: in.envID}, secrets.New("postgres://test@db/app?sslkey=b&SSLPassword=fake"))
	require.NoError(t, err)
	require.Equal(t, "postgres://test@db/app?sslkey=b", spec.DatabaseURL.Reveal())
}

type certificateDB struct{ fakeProvider }

func (certificateDB) ConnString(context.Context, provider.Branch, provider.ConnMode) (secrets.Value, error) {
	return secrets.New("postgres://test@host/copy?sslcert=client.pem&sslpassword=example"), nil
}

// The project's own command gets the same address as its services.
func TestSeedCommandGetsTheAddressOfAService(t *testing.T) {
	o := orchestrator(t, &schema.Database{Provider: schema.DBPgURL}, nil)
	o.opts.Root = t.TempDir()
	o.opts.Manifest.Auth = &schema.Auth{Adapter: schema.AuthSeed, Seed: `printf '%s' "$DATABASE_URL" > address`}
	adapter, done, err := o.personaAdapter(t.Context(), &session{dbProv: &certificateDB{}})
	require.NoError(t, err)
	defer done()
	_, err = adapter.Provision(t.Context(), schema.Persona{Name: "buyer"}, personas.Credentials{})
	require.NoError(t, err)
	got, err := os.ReadFile(filepath.Join(o.opts.Root, "address"))
	require.NoError(t, err)
	require.Contains(t, string(got), "sslcert=client.pem")
	require.NotContains(t, string(got), "sslpassword")
}

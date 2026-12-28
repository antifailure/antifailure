package env

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// twoCopies is the copy of the app copy itself, and that of the previous release.
type twoCopies struct {
	provider.Database
	t             *testing.T
	own, previous secret.Value
}

func (d twoCopies) ConnString(_ context.Context, b provider.Branch, _ provider.ConnMode) (secret.Value, error) {
	if strings.HasSuffix(b.EnvID, rollingSuffix) {
		require.NotEmpty(d.t, b.ProviderRef, "it was asked for without the reference of the copy just made")
		return d.previous, nil
	}
	return d.own, nil
}

type lookingStart struct {
	provider.Runtime
	look func()
}

func (s lookingStart) Up(ctx context.Context, spec provider.EnvSpec) (provider.Env, error) {
	s.look()
	return s.Runtime.Up(ctx, spec)
}

// The project's own migration command runs on the copy for the previous release, and then
// that release starts, also when nobody can sign in. Neither may meet a real session, and
// the app copy that is running beside it keeps its own.
func TestTheRollingCommandFindsNoRealSession(t *testing.T) {
	const copied = "CREATE TABLE seen AS SELECT * FROM logins"
	for name, production := range map[string]func(previous string) string{
		"a copy":               func(string) string { return "" },
		"nobody signs in":      func(string) string { return "" },
		"it may be production": func(previous string) string { return previous },
	} {
		t.Run(name, func(t *testing.T) {
			previous, own := newUnderRig(t), newUnderRig(t)
			o, ctx := previous.env.o, t.Context()
			count := func(c *pgx.Conn, table string) (n int) {
				t.Helper()
				require.NoError(t, c.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n))
				return n
			}
			for _, c := range []*pgx.Conn{previous.conn, own.conn} {
				_, err := c.Exec(ctx, "CREATE TABLE logins (token text); INSERT INTO logins VALUES ('a session')")
				require.NoError(t, err)
			}
			previous.s.dbProv = twoCopies{previous.s.dbProv, t, own.up.direct, previous.up.direct}
			started := false
			previous.s.runtime = lookingStart{previous.s.runtime, func() {
				started = true
				require.Zero(t, count(previous.conn, "logins"), "the previous release starts on a real session")
			}}
			o.opts.Manifest.Services[0].Migrate = `psql "$DATABASE_URL" -v ON_ERROR_STOP=1 -c "` + copied + `" -c "INSERT INTO logins VALUES ('brought back')"`
			if name != "nobody signs in" {
				o.opts.Manifest.Personas = []schema.Persona{{Name: "owner", Login: schema.LoginPassword}}
			}
			o.opts.Manifest.Auth = &schema.Auth{Adapter: schema.AuthAuto, Sessions: []string{"public.logins"}}
			if url := production(previous.up.direct.Reveal()); url != "" {
				o.opts.Manifest.Database.SourceURLEnv = "PRODUCTION"
				o.opts.Secrets = secrets.NewChain(secrets.NewProvidedSource("production", map[string]string{"PRODUCTION": url}))
			}

			specs, err := o.buildPreviousRelease(ctx, previous.s, o.opts.Root, o.opts.Manifest, nil)
			require.NoError(t, err)
			up, release, err := o.bringUpPreviousRelease(ctx, previous.s, previousRelease{
				envID: o.envID + rollingSuffix, tree: o.opts.Root, manifest: o.opts.Manifest, golden: "same", specs: specs,
				command: &rollingInputs{Set: insights.MigrationSet{Tool: insights.ToolCommand}, Statements: []insights.Statement{{SQL: copied}}},
			})
			if release != nil {
				defer release()
			}
			require.Equal(t, 1, count(own.conn, "logins"), "the app copy beside it was emptied")
			if name == "it may be production" {
				require.Equal(t, aferrors.AFDB053, codeOf(err))
				require.False(t, started)
				require.Equal(t, 1, count(previous.conn, "logins"), "nothing in it was touched")
				_, err = previous.conn.Exec(ctx, "SELECT FROM seen")
				require.Error(t, err, "the command ran on what may be production")
				return
			}
			require.NoError(t, err)
			require.Equal(t, name == "a copy", up.visitorOnly)
			require.True(t, started)
			require.Zero(t, count(previous.conn, "seen"), "the command met a real session")
			require.Zero(t, count(previous.conn, "logins"))
		})
	}
}

// Without a users table the sessions are emptied once more. That asks as well whether the
// database may be production.
func TestNamedSessionsOfWhatMayBeProductionAreLeftAlone(t *testing.T) {
	url := maskEventsDatabase(t, `CREATE TABLE logins (token text); INSERT INTO logins VALUES ('a real one');`)
	o := maskEventsOrchestrator(t)
	o.opts.Manifest = &schema.Manifest{
		Name: "shop", Database: &schema.Database{SourceURLEnv: "PRODUCTION"},
		Personas: []schema.Persona{{Name: "owner", Login: schema.LoginPassword}},
		Auth:     &schema.Auth{Adapter: schema.AuthAuto, Sessions: []string{"public.logins"}},
	}
	o.opts.Secrets = secrets.NewChain(secrets.NewProvidedSource("production", map[string]string{"PRODUCTION": url.Reveal()}))
	s := maskPolicySession(t, o)
	s.dbProv = oneDatabase{fakes.NewInMemoryDatabase(), url}
	_, err := o.provisionPersonas(t.Context(), s)
	require.Equal(t, aferrors.AFDB053, codeOf(err))
	require.Equal(t, 1, askDB[int](t, url, "SELECT count(*) FROM logins"))
}

type askedFor struct {
	oneDatabase
	refs *[]string
}

func (d askedFor) ConnString(ctx context.Context, b provider.Branch, m provider.ConnMode) (secret.Value, error) {
	*d.refs = append(*d.refs, b.ProviderRef)
	return d.oneDatabase.ConnString(ctx, b, m)
}

// For the previous release that is its own copy, also when the log could not record it.
func TestNamedSessionsOfThePreviousReleaseAreThoseOfItsOwnCopy(t *testing.T) {
	url := maskEventsDatabase(t, `CREATE TABLE logins (token text); INSERT INTO logins VALUES ('a real one');`)
	o := maskEventsOrchestrator(t)
	o.opts.Manifest = &schema.Manifest{
		Name: "shop", Personas: []schema.Persona{{Name: "owner", Login: schema.LoginPassword}},
		Auth: &schema.Auth{Adapter: schema.AuthAuto, Sessions: []string{"public.logins"}},
	}
	o.rollingBranch = &provider.Branch{EnvID: o.envID + rollingSuffix, ProviderRef: "the-copy"}
	s := maskPolicySession(t, o)
	var refs []string
	s.dbProv = askedFor{oneDatabase{fakes.NewInMemoryDatabase(), url}, &refs}
	_, err := o.provisionPersonas(t.Context(), s)
	require.NoError(t, err)
	require.Zero(t, askDB[int](t, url, "SELECT count(*) FROM logins"))
	require.NotEmpty(t, refs)
	for _, ref := range refs {
		require.Equal(t, "the-copy", ref)
	}
}

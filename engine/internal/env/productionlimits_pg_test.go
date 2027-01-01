package env

import (
	"context"
	"crypto/rand"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/verify"
)

// loginRole makes a login with the password "reader" and no rights. It is removed over a
// connection of its own: the one of the test is closed by then, and a login that stays
// behind with a limit changes what every later test reads.
func loginRole(t *testing.T, admin *pgx.Conn) string {
	t.Helper()
	name := "af_login_" + strings.ToLower(rand.Text()[:10])
	_, err := admin.Exec(t.Context(), "CREATE ROLE "+name+" LOGIN PASSWORD 'reader'")
	require.NoError(t, err)
	t.Cleanup(func() {
		ctx := context.Background()
		c, err := pgx.Connect(ctx, pgurlTestServer(t))
		require.NoError(t, err)
		defer func() { _ = c.Close(ctx) }()
		_, err = c.Exec(ctx, "DROP ROLE "+name)
		require.NoError(t, err)
	})
	return name
}

// What a login without any extra right reads, for each place that Postgres keeps a limit.
func TestTheLimitsOfProductionAreReadAsTheLoginGetsThem(t *testing.T) {
	ctx := t.Context()
	source := seedCandidate(t)
	admin, err := pgx.Connect(ctx, source)
	require.NoError(t, err)
	defer func() { _ = admin.Close(context.Background()) }()
	do := func(sql string) {
		t.Helper()
		_, err := admin.Exec(ctx, sql)
		require.NoError(t, err)
	}
	db := pgx.Identifier{admin.Config().Database}.Sanitize()
	role := loginRole(t, admin)
	u, err := url.Parse(source)
	require.NoError(t, err)
	u.User = url.UserPassword(role, "reader")
	read := func(query string) verify.ProductionLimits {
		t.Helper()
		at := *u
		at.RawQuery = query
		l, err := readProductionLimits(ctx, secrets.New(at.String()))
		require.NoError(t, err)
		return *l
	}

	before := read("")
	require.Zero(t, before.Statement.MS, "this server has a limit of its own, so the test cannot tell")

	do("ALTER DATABASE " + db + " SET statement_timeout = '15s'")
	do("ALTER DATABASE " + db + " SET lock_timeout = 2500")
	no := false
	want := verify.ProductionLimits{Statement: verify.TimeLimit{MS: 15_000, Source: "database", SomeLonger: &no},
		Lock: verify.TimeLimit{MS: 2500, Source: "database", SomeLonger: &no}}
	require.Equal(t, want, read(""))
	require.Equal(t, want, read("statement_timeout=0&lock_timeout=0"), "a limit of the connection string is not production's")
	require.Equal(t, want, read("options=-c%20statement_timeout%3D0"))

	do("ALTER ROLE " + role + " SET statement_timeout = 0")
	got := read("").Statement
	require.Equal(t, "user", got.Source)
	require.Zero(t, got.MS)
	require.NotNil(t, got.OthersMS, "the login has its own limit, and the one of the database is hidden behind it")
	require.EqualValues(t, 15_000, *got.OthersMS)
}

func TestALimitThatCannotBeReadIsNoFailure(t *testing.T) {
	o := orchestrator(t, nil, nil)
	var said []string
	o.progress = func(line string) { said = append(said, line) }
	require.Nil(t, o.productionLimits(t.Context(), secrets.Value{}))
	require.Empty(t, said, "without a production database there is nothing to say")
	require.Nil(t, o.productionLimits(t.Context(), secrets.New("postgres://reader:hidden-word@127.0.0.1:1/shop")))
	require.Len(t, said, 1)
	require.NotContains(t, said[0], "hidden-word")
}

func TestATimeoutIsReadTheWayPostgresDoes(t *testing.T) {
	for text, want := range map[string]int64{"15s": 15_000, "2500": 2500, "1.5min": 90_000, "250 ms": 250, "1h": 3_600_000, "0": 0} {
		got, ok := timeoutMS(text)
		require.True(t, ok, text)
		require.Equal(t, want, got, text)
	}
	for _, text := range []string{"", "soon", "3 weeks"} {
		_, ok := timeoutMS(text)
		require.False(t, ok, text)
	}
}

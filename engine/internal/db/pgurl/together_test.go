package pgurl

import (
	"context"
	"errors"
	"io"
	"net"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/require"
)

// Two runs on one server remove the same copy, or one tears down while another
// cleans up. Each looks first and acts second, and these tests put the other
// run exactly in between.

// meanwhile is a provider whose connections pass through a relay. The first
// time it sends a statement that holds the words, the relay runs the other
// run's statements to the end, and only then lets it through.
type meanwhile struct {
	*Provider
	admin string

	mu    sync.Mutex
	steps []string
	other []string
	err   error
}

func newMeanwhile(t *testing.T) *meanwhile {
	t.Helper()
	m := &meanwhile{admin: requirePostgres(t)}
	u, err := url.Parse(m.admin)
	require.NoError(t, err)
	server := u.Host
	if u.Port() == "" {
		server = net.JoinHostPort(u.Hostname(), "5432")
	}
	relay, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = relay.Close() })
	go func() {
		for {
			client, err := relay.Accept()
			if err != nil {
				return
			}
			go m.pass(client, server)
		}
	}()
	u.Host = relay.Addr().String()
	m.Provider = loginProvider(t, u.String(), "")
	return m
}

func (m *meanwhile) pass(client net.Conn, server string) {
	defer func() { _ = client.Close() }()
	up, err := net.Dial("tcp", server)
	if err != nil {
		return
	}
	defer func() { _ = up.Close() }()
	go func() { _, _ = io.Copy(client, up); _ = client.Close() }()
	buf := make([]byte, 1<<16)
	for {
		n, err := client.Read(buf)
		if n > 0 {
			m.interrupt(string(buf[:n]))
			if _, err := up.Write(buf[:n]); err != nil {
				return
			}
		}
		if err != nil {
			return
		}
	}
}

// before arms the relay. With more than one step, each has to be sent before
// the next one counts.
func (m *meanwhile) before(steps []string, other ...string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.steps, m.other, m.err = steps, other, nil
}

func (m *meanwhile) interrupt(sent string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.steps) == 0 || !strings.Contains(sent, m.steps[0]) {
		return
	}
	if m.steps = m.steps[1:]; len(m.steps) > 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	c, err := pgx.Connect(ctx, m.admin)
	if err != nil {
		m.err = err
		return
	}
	defer func() { _ = c.Close(ctx) }()
	for _, stmt := range m.other {
		if _, err := c.Exec(ctx, stmt); err != nil {
			m.err = errors.Join(m.err, err)
		}
	}
}

// happened proves that the other run did come in between.
func (m *meanwhile) happened(t *testing.T) {
	t.Helper()
	m.mu.Lock()
	defer m.mu.Unlock()
	require.Empty(t, m.steps, "the statement to come in front of was never sent")
	require.NoError(t, m.err, "the other run failed")
}

func (m *meanwhile) copyWithLogin(t *testing.T) (env, name string) {
	t.Helper()
	env = testRole()
	name, err := branchName(env)
	require.NoError(t, err)
	t.Cleanup(func() {
		require.NoError(t, m.exec(context.Background(), "DROP DATABASE IF EXISTS "+quoteIdent(name)))
		require.NoError(t, m.exec(context.Background(), "DROP ROLE IF EXISTS "+quoteIdent(name)))
	})
	require.NoError(t, m.createDatabase(t.Context(), name, ""))
	require.NoError(t, m.comment(t.Context(), name, meta{Antifailure: marker, Kind: "branch", EnvID: env, CreatedAt: m.clock.Now()}))
	require.NoError(t, m.closeMaintenance(t.Context()))
	require.NoError(t, m.makeRole(t.Context(), name))
	return env, name
}

// loginAlone is what a run that died after dropping the database leaves.
func (m *meanwhile) loginAlone(t *testing.T) string {
	t.Helper()
	_, name := m.copyWithLogin(t)
	require.NoError(t, m.exec(t.Context(), "DROP DATABASE "+quoteIdent(name)))
	return name
}

func (m *meanwhile) count(t *testing.T, catalog, name string) (n int) {
	t.Helper()
	column := map[string]string{"pg_roles": "rolname", "pg_database": "datname"}[catalog]
	queryAdmin(t, m.admin, "SELECT count(*) FROM "+catalog+" WHERE "+column+" = $1", name, &n)
	return n
}

func TestALoginRemovedBetweenTheLookAndTheDrop(t *testing.T) {
	m := newMeanwhile(t)
	name := m.loginAlone(t)
	m.before([]string{"DROP ROLE"}, "DROP ROLE "+quoteIdent(name))
	require.NoError(t, m.dropRole(t.Context(), name))
	m.happened(t)
	require.Zero(t, m.count(t, "pg_roles", name))
}

func TestALoginRemovedBetweenTheLookAndTheStop(t *testing.T) {
	m := newMeanwhile(t)
	name := m.loginAlone(t)
	m.before([]string{"ALTER ROLE"}, "DROP ROLE "+quoteIdent(name))
	require.NoError(t, m.stopRole(t.Context(), name))
	m.happened(t)
}

func TestACopyRemovedByAnotherRunDuringItsTeardown(t *testing.T) {
	m := newMeanwhile(t)
	_, name := m.copyWithLogin(t)
	m.before([]string{"IS_TEMPLATE false"}, "DROP DATABASE "+quoteIdent(name), "DROP ROLE "+quoteIdent(name))
	require.NoError(t, m.dropDatabase(t.Context(), name))
	m.happened(t)
	require.Zero(t, m.count(t, "pg_database", name)+m.count(t, "pg_roles", name))
}

func TestALoginRemovedWhileItIsMadeReadyAgain(t *testing.T) {
	m := newMeanwhile(t)
	_, name := m.copyWithLogin(t)
	role := quoteIdent(name)
	m.before([]string{"ALTER ROLE"}, "REVOKE ALL ON DATABASE "+role+" FROM "+role, "DROP ROLE "+role)
	require.NoError(t, m.giveLogin(t.Context(), name))
	m.happened(t)
	require.Equal(t, 1, m.count(t, "pg_roles", name))
}

func TestAnOlderCopyRemovedWhileItIsClosed(t *testing.T) {
	m := newMeanwhile(t)
	revoke := func(name string) string { return "REVOKE ALL ON DATABASE " + quoteIdent(name) + " FROM PUBLIC" }
	for when, steps := range map[string]func(name string) []string{
		"before it is closed":  func(name string) []string { return []string{revoke(name)} },
		"before the last look": func(name string) []string { return []string{revoke(name), "SELECT NOT EXISTS"} },
	} {
		t.Run(when, func(t *testing.T) {
			_, name := m.copyWithLogin(t)
			require.NoError(t, m.exec(t.Context(), "GRANT CONNECT ON DATABASE "+quoteIdent(name)+" TO PUBLIC"))
			m.before(steps(name), "DROP DATABASE "+quoteIdent(name))
			require.NoError(t, m.closeOlder(t.Context()))
			m.happened(t)
		})
	}
}

// The other run has not finished when this one starts, so Postgres makes this
// one wait and then answers with an internal error.
func TestALoginIsChangedByTwoRunsAtOnce(t *testing.T) {
	m := newMeanwhile(t)
	for what, c := range map[string]struct {
		other, waiting string
		do             func(ctx context.Context, name string) error
	}{
		"both remove it":             {"DROP ROLE %", "DROP ROLE", m.dropRole},
		"one stops, the other drops": {"DROP ROLE %", "ALTER ROLE", m.stopRole},
		"both stop it":               {"ALTER ROLE % NOLOGIN", "ALTER ROLE", m.stopRole},
		"one stops, another alters":  {"ALTER ROLE % CONNECTION LIMIT 5", "ALTER ROLE", m.stopRole},
	} {
		t.Run(what, func(t *testing.T) {
			name := m.loginAlone(t)
			require.NoError(t, m.exec(t.Context(), "ALTER ROLE "+quoteIdent(name)+" LOGIN"))
			other, err := pgx.Connect(t.Context(), m.admin)
			require.NoError(t, err)
			defer func() { _ = other.Close(context.Background()) }()
			tx, err := other.Begin(t.Context())
			require.NoError(t, err)
			_, err = tx.Exec(t.Context(), strings.ReplaceAll(c.other, "%", quoteIdent(name)))
			require.NoError(t, err)

			done := make(chan error, 1)
			go func() { done <- c.do(t.Context(), name) }()
			for end := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
				var n int
				queryAdmin(t, m.admin, `SELECT count(*) FROM pg_stat_activity
					WHERE wait_event_type = 'Lock' AND query LIKE $1`, c.waiting+" "+quoteIdent(name)+"%", &n)
				if n == 1 {
					break
				}
				select {
				case err := <-done:
					require.FailNow(t, "this run ended without waiting for the other one", "it returned: %v", err)
				default:
				}
				if time.Now().After(end) {
					var seen string
					queryAdmin(t, m.admin, `SELECT coalesce(string_agg(concat_ws(' ', state, wait_event_type, wait_event, left(query, 90)), '; '), 'nothing')
						FROM pg_stat_activity WHERE query LIKE $1`, "%"+name+"%", &seen)
					require.FailNow(t, "this run never waited for the other one", "Postgres shows: %s", seen)
				}
			}
			require.NoError(t, tx.Commit(t.Context()))
			require.NoError(t, <-done)
			var mayOpen int
			queryAdmin(t, m.admin, "SELECT count(*) FROM pg_roles WHERE rolname = $1 AND rolcanlogin", name, &mayOpen)
			require.Zero(t, mayOpen)
		})
	}
}

// Done means that the login is gone. One that still owns something is not.
func TestALoginThatStillOwnsSomethingIsTold(t *testing.T) {
	m := newMeanwhile(t)
	name := m.loginAlone(t)
	schema := quoteIdent(testRole())
	execAdmin(t, m.admin, "CREATE SCHEMA "+schema+" AUTHORIZATION "+quoteIdent(name))
	t.Cleanup(func() { execAdmin(t, m.admin, "DROP SCHEMA IF EXISTS "+schema) })
	err := m.dropRole(t.Context(), name)
	require.ErrorContains(t, err, "remove the login "+name)
	var refused *pgconn.PgError
	require.ErrorAs(t, err, &refused)
	require.Equal(t, "2BP01", refused.Code)
	require.Equal(t, 1, m.count(t, "pg_roles", name))
	execAdmin(t, m.admin, "DROP SCHEMA "+schema)
	require.NoError(t, m.dropRole(t.Context(), name))
}

func TestOnlyWhatAnotherRunCausesIsAskedAgain(t *testing.T) {
	for _, code := range []string{"42704", "3D000", "XX000"} {
		asked := 0
		err := askAgain(changedMeanwhile, func() error { asked++; return &pgconn.PgError{Code: code} })
		require.Error(t, err, code)
		require.Equal(t, 3, asked, code)
	}
	for _, code := range []string{"2BP01", "42501", "57014", "08006", "XX001", "58P01"} {
		asked := 0
		err := askAgain(changedMeanwhile, func() error { asked++; return &pgconn.PgError{Code: code} })
		require.Error(t, err, code)
		require.Equal(t, 1, asked, code)
	}
}

package clickhouse_test

import (
	"context"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	dockerclient "github.com/moby/moby/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/conformance"
	"github.com/antifailure/antifailure/engine/internal/datastore/clickhouse"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// ownServer starts a server for one test. The machine's own can be one that an
// older af made, which has none of what is tested here.
func ownServer(t *testing.T) clickhouse.LocalServer {
	t.Helper()
	if os.Getenv("AF_SKIP_DOCKER") != "" {
		t.Skip("skipped: AF_SKIP_DOCKER is set, and this needs a server of its own")
	}
	if cli, err := dockerutil.Client(); os.Getenv("AF_REQUIRE_DOCKER") == "" {
		if err == nil {
			_, err = cli.Ping(context.Background(), dockerclient.PingOptions{})
		}
		if err != nil {
			t.Skipf("skipped: Docker does not answer: %v", err)
		}
	}
	opts := clickhouse.LocalServerOptions{Name: fmt.Sprintf("af-test-clickhouse-%d", time.Now().UnixNano())}
	t.Cleanup(func() { removeContainer(t, opts.Name) })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	// Two at the same moment, as two projects do on a new machine.
	var got [2]clickhouse.LocalServer
	var errs [2]error
	var wg sync.WaitGroup
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], errs[i] = clickhouse.EnsureLocalServer(ctx, opts)
		}()
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	require.True(t, got[0].URL.Reveal() == got[1].URL.Reveal(), "the two do not agree on the server")
	require.False(t, got[0].Public)
	require.Empty(t, got[0].Warning)
	return got[0]
}

func removeContainer(t *testing.T, name string) {
	cli, err := dockerutil.Client()
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	if t.Failed() {
		// A server that died under the test says why only here.
		if insp, err := cli.ContainerInspect(context.Background(), name, dockerclient.ContainerInspectOptions{}); err == nil {
			t.Logf("%s was started again %d times, state %+v", name, insp.Container.RestartCount, insp.Container.State)
		}
		if logs, err := cli.ContainerLogs(context.Background(), name,
			dockerclient.ContainerLogsOptions{ShowStdout: true, ShowStderr: true, Tail: "40"}); err == nil {
			said, _ := io.ReadAll(logs)
			_ = logs.Close()
			t.Logf("the last lines of %s:\n%s", name, said)
		}
	}
	_, err = cli.ContainerRemove(context.Background(), name,
		dockerclient.ContainerRemoveOptions{Force: true, RemoveVolumes: true})
	require.NoError(t, err)
}

func ownUsers(t *testing.T, server secrets.Value) *clickhouse.Provider {
	t.Helper()
	p, err := clickhouse.New(clickhouse.Options{ServerURL: server, OwnUsers: true})
	require.NoError(t, err)
	return p
}

func TestAnEnvironmentSeesItsOwnDatabaseAlone(t *testing.T) {
	server := ownServer(t).URL
	ctx := context.Background()
	conformance.RunDatastore(t, func(t *testing.T) provider.Datastore { return ownUsers(t, server) },
		conformance.DatastoreOptions{Timeout: 3 * time.Minute})

	src := newScratch(t, server, "production")
	src.exec("CREATE TABLE notes (id UInt32, note String) ENGINE = MergeTree ORDER BY id")
	src.exec("INSERT INTO notes VALUES (1, 'a')")
	// Tables of production that stand for another one. A copy of them would point
	// out of the branch, so there is none, and the refresh names them.
	src.exec("CREATE TABLE waiting AS notes ENGINE = Buffer(currentDatabase(), 'notes', 1, 9, 9, 9, 9, 9, 9)")
	src.exec("CREATE TABLE gathered AS notes ENGINE = Merge(currentDatabase(), 'notes')")
	src.exec("CREATE TABLE spread AS notes ENGINE = Distributed('default', currentDatabase(), 'notes')")
	var said []string
	p, err := clickhouse.New(clickhouse.Options{ServerURL: server, OwnUsers: true,
		Progress: func(line string) { said = append(said, line) }})
	require.NoError(t, err)
	spec := provider.GoldenSpec{
		SourceURL: src.url, RulesHash: "r", Provenance: "p",
		Mask:   func(context.Context, secrets.Value) error { return nil },
		Verify: func(context.Context, secrets.Value) (string, error) { return "attested", nil },
	}
	gv, err := p.RefreshGolden(ctx, spec)
	require.NoError(t, err)
	for name, engine := range map[string]string{"waiting": "Buffer", "gathered": "Merge", "spread": "Distributed"} {
		require.Contains(t, strings.Join(said, "\n"), "the database copy does not hold "+name+": its engine is "+engine+",")
	}

	branches := make([]provider.Branch, 2)
	for round := range 2 {
		var wg sync.WaitGroup
		for i, env := range []string{"one", "two"} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				b, err := ownUsers(t, server).Branch(ctx, gv.ID, env)
				require.NoError(t, err)
				if round == 1 {
					require.Equal(t, branches[i].ProviderRef, b.ProviderRef)
				}
				branches[i] = b
			}()
		}
		wg.Wait()
	}
	envs := make([]*scratch, 2)
	passwords := make([]string, 2)
	for i, b := range branches {
		address, err := p.ConnString(ctx, b)
		require.NoError(t, err)
		envs[i] = &scratch{t: t, name: b.ProviderRef, base: address, url: address}
		passwords[i] = passwordOf(t, address)
	}
	require.True(t, passwords[0] != passwords[1] && passwords[0] != passwordOf(t, server), "a password is shared")
	app, other := envs[0], envs[1]
	root := &scratch{t: t, base: server, url: server}

	require.Equal(t, []string{"notes"}, app.column("SELECT name FROM system.tables WHERE database = currentDatabase()"))

	// What a migration does.
	for _, stmt := range []string{
		"ALTER TABLE notes UPDATE note = 'mine' WHERE 1",
		"ALTER TABLE notes ADD COLUMN extra String DEFAULT 'x', ADD INDEX by_note note TYPE minmax",
		"CREATE TABLE total (n UInt64) ENGINE = SummingMergeTree ORDER BY tuple()",
		"CREATE VIEW mine AS SELECT note FROM notes",
		"CREATE MATERIALIZED VIEW counted TO total AS SELECT count() AS n FROM notes",
		"CREATE TABLE " + app.name + ".lookup (id UInt64, name String) ENGINE = MergeTree ORDER BY id",
		"INSERT INTO lookup VALUES (7, 'seven')",
		"CREATE DICTIONARY words (id UInt64, name String) PRIMARY KEY id SOURCE(CLICKHOUSE(TABLE 'lookup' DB '" +
			app.name + "' USER '" + app.name + "' PASSWORD '" + passwords[0] + "')) LAYOUT(FLAT()) LIFETIME(0)",
		"CREATE TABLE kept (n UInt8) ENGINE = Memory", "RENAME TABLE kept TO moved", "OPTIMIZE TABLE notes FINAL",
		"INSERT INTO notes (id, note) VALUES (2, 'b')",
	} {
		app.exec(stmt)
	}
	_, err = request(ctx, app.url, "CREATE TEMPORARY TABLE t (n Int8)", map[string]string{"session_id": app.name})
	require.NoError(t, err)
	require.Equal(t, []string{"1"}, app.column("SELECT n FROM total"))
	require.Equal(t, []string{"mine", "b"}, app.column("SELECT note FROM mine ORDER BY note DESC"))
	require.Equal(t, []string{"seven"}, app.column("SELECT dictGet('words', 'name', toUInt64(7))"))
	require.Equal(t, []string{"2"}, app.column(
		"SELECT toString(count()) FROM system.columns WHERE table = 'lookup' AND database = currentDatabase()"))
	// Views with a table of their own, one of them filled only when it is asked to.
	app.exec("CREATE MATERIALIZED VIEW held ENGINE = MergeTree ORDER BY id AS SELECT id FROM lookup")
	app.exec("CREATE MATERIALIZED VIEW asked REFRESH EVERY 1 YEAR ENGINE = MergeTree ORDER BY id EMPTY AS SELECT id FROM lookup")
	app.exec("INSERT INTO lookup VALUES (8, 'eight')")
	app.exec("SYSTEM REFRESH VIEW asked")
	app.exec("SYSTEM WAIT VIEW asked")
	require.Equal(t, []string{"8"}, app.column("SELECT toString(id) FROM held"))
	require.Equal(t, []string{"7", "8"}, app.column("SELECT toString(id) FROM asked ORDER BY id"))
	app.exec("ALTER TABLE lookup DELETE WHERE id = 8 SETTINGS mutations_sync = 1")
	for _, stmt := range []string{"DROP VIEW held", "DROP VIEW asked", "DROP DICTIONARY words", "DROP VIEW counted", "DROP VIEW mine",
		"TRUNCATE TABLE notes", "DROP TABLE notes"} {
		app.exec(stmt)
	}

	for engine, rest := range map[string]string{
		"MergeTree": "ORDER BY n", "ReplacingMergeTree": "ORDER BY n", "SummingMergeTree": "ORDER BY n",
		"AggregatingMergeTree": "ORDER BY n", "CollapsingMergeTree(s)": "ORDER BY n",
		"VersionedCollapsingMergeTree(s, n)": "ORDER BY n", "GraphiteMergeTree('graphite_rollup')": "",
		"Memory": "", "Log": "", "TinyLog": "", "StripeLog": "", "Null": "", "Set": "", "Join(ANY, LEFT, n)": "",
	} {
		_, err := request(ctx, app.url, "CREATE TABLE kind (n UInt64, s Int8) ENGINE = "+engine+" "+rest, nil)
		if err == nil {
			app.exec("DROP TABLE kind")
			continue
		}
		// The server has no settings for this one, and says so after the right.
		require.Contains(t, engine, "Graphite")
		require.NotContains(t, err.Error(), "ACCESS_DENIED")
	}
	// Every other engine that the server has, so that one of a later server is not
	// let in unread. A replicated table needs a keeper, which this server has not.
	for _, engine := range root.column("SELECT name FROM system.table_engines WHERE name NOT IN ('MergeTree', " +
		"'ReplacingMergeTree', 'SummingMergeTree', 'AggregatingMergeTree', 'CollapsingMergeTree', " +
		"'VersionedCollapsingMergeTree', 'GraphiteMergeTree', 'Memory', 'Log', 'TinyLog', 'StripeLog', 'Null', " +
		"'Set', 'Join', 'View', 'MaterializedView')") {
		_, err := request(ctx, app.url, "CREATE TABLE kind (n UInt64) ENGINE = "+engine, nil)
		require.ErrorContains(t, err, "TABLE ENGINE ON "+engine)
	}

	// What it may not do.
	golden := root.column("SELECT name FROM system.databases WHERE name LIKE 'af_golden_%'")
	require.Len(t, golden, 1)
	refused := func(address secrets.Value, stmt string) {
		t.Helper()
		_, err := request(ctx, address, stmt, nil)
		require.Error(t, err, stmt)
		assert.Regexp(t, `ACCESS_DENIED|AUTHENTICATION_FAILED|REQUIRED_PASSWORD`, err.Error(), stmt)
	}
	for _, db := range []string{other.name, golden[0]} {
		for _, stmt := range []string{
			"SELECT * FROM %s.notes", "INSERT INTO %s.notes VALUES (3, 'c')", "ALTER TABLE %s.notes DELETE WHERE 1",
			"DROP TABLE %s.notes", "CREATE TABLE %s.mine (i Int8) ENGINE = Memory", "DROP DATABASE %s",
			"CREATE VIEW peek AS SELECT * FROM %s.notes", "SELECT * FROM remote('127.0.0.1', '%s', 'notes', 'default', '')",
		} {
			refused(app.url, fmt.Sprintf(stmt, db))
		}
		// merge() sees no table to read, where the admin gets the row.
		merged := "SELECT note FROM merge('" + db + "', 'notes')"
		_, err := request(ctx, app.url, merged, nil)
		require.ErrorContains(t, err, "CANNOT_EXTRACT_TABLE_STRUCTURE")
		require.Equal(t, []string{"a"}, root.column(merged))
	}
	for _, stmt := range []string{
		"CREATE DATABASE af_env_mine", "CREATE USER x", "GRANT ALL ON *.* TO " + app.name,
		"SELECT * FROM system.query_log", "SELECT * FROM system.processes", "SELECT * FROM system.text_log",
		"SELECT * FROM url('http://127.0.0.1/', 'CSV', 'a String')",
		"SELECT * FROM file('x', 'CSV', 'a String')",
		"CREATE VIEW v DEFINER = default SQL SECURITY DEFINER AS SELECT * FROM " + golden[0] + ".notes",
	} {
		refused(app.url, stmt)
	}
	require.Equal(t, []string{app.name}, app.column("SELECT name FROM system.databases WHERE name LIKE 'af%'"))
	require.Empty(t, app.column("SELECT name FROM system.tables WHERE database = '"+other.name+"'"))
	// What tools read to follow a change, which the server filters by itself. The
	// other's has a table, a partition and a mutation that say theirs.
	for _, stmt := range []string{
		"CREATE TABLE theirs_table (n UInt8, p String) ENGINE = MergeTree PARTITION BY p ORDER BY n",
		"INSERT INTO theirs_table VALUES (1, 'theirs_part')",
		"ALTER TABLE theirs_table DELETE WHERE p = 'theirs_text'",
	} {
		other.exec(stmt)
	}
	app.exec("CREATE TABLE own_table (n UInt8) ENGINE = MergeTree ORDER BY n")
	app.exec("CREATE TABLE notes_like (id UInt32, note String) ENGINE = MergeTree ORDER BY id")
	app.exec("INSERT INTO notes_like VALUES (9, 'own')")
	app.exec("INSERT INTO own_table VALUES (1)")
	app.exec("ALTER TABLE own_table DELETE WHERE n = 7")
	system := func(s *scratch, table string) (string, error) {
		return request(ctx, s.url, "SELECT * FROM system.`"+table+"` LIMIT 20000 FORMAT TSV", nil)
	}
	for table, words := range map[string][]string{
		"parts": {"theirs_table", "theirs_part"}, "mutations": {"theirs_table", "theirs_text"},
	} {
		all, err := system(root, table)
		require.NoError(t, err)
		for _, word := range words {
			require.Contains(t, all, word, table)
		}
		own, err := system(app, table)
		require.NoError(t, err)
		require.Contains(t, own, "own_table", table)
	}
	// Every table of the server that it may read, not only those two.
	readable := 0
	for _, table := range root.column("SELECT name FROM system.tables WHERE database = 'system' " +
		"AND name NOT LIKE 'numbers%' AND name NOT LIKE 'zeros%' AND name != 'primes'") {
		seen, err := system(app, table)
		if err != nil {
			continue
		}
		readable++
		for _, word := range []string{"theirs", other.name, golden[0]} {
			assert.NotContains(t, seen, word, "system.%s", table)
		}
	}
	require.Greater(t, readable, 5)
	for _, password := range []string{"", "antifailure-local-only", passwords[1]} {
		for _, user := range []string{"default", app.name} {
			u, err := url.Parse(app.url.Reveal())
			require.NoError(t, err)
			u.User = url.UserPassword(user, password)
			refused(secrets.New(u.String()), "SELECT 1")
		}
	}

	// Tables that stand for another table cannot be made, whether or not that one
	// is there.
	for i, db := range []string{other.name, golden[0]} {
		for _, engine := range []string{
			"Merge('" + db + "', 'notes')", "Merge(REGEXP('" + db + "'), 'notes')",
			"Buffer('" + db + "', 'notes', 1, 0, 0, 0, 0, 0, 0)", "Buffer('" + db + "', 'later', 1, 0, 0, 0, 0, 0, 0)",
			"Distributed('default', '" + db + "', 'notes')", "Dictionary('" + db + ".words')",
		} {
			refused(app.url, "CREATE TABLE far (id UInt32, note String) ENGINE = "+engine)
			refused(app.url, "ATTACH TABLE far (id UInt32, note String) ENGINE = "+engine)
			refused(app.url, "CREATE MATERIALIZED VIEW far ENGINE = "+engine+" AS SELECT toUInt32(n) AS id, 'theirs' AS note FROM own_table")
		}
		for _, stmt := range []string{
			"CREATE TABLE far AS remote('127.0.0.1', '" + db + "', 'notes')",
			"CREATE TABLE far AS loop('" + db + "', 'notes')",
			"CREATE MATERIALIZED VIEW far TO " + db + ".notes AS SELECT toUInt32(n) AS id, 'theirs' AS note FROM own_table",
			"CREATE MATERIALIZED VIEW far REFRESH EVERY 1 SECOND TO " + db + ".later AS SELECT toUInt32(n) AS id FROM own_table",
			"CREATE VIEW far SQL SECURITY NONE AS SELECT * FROM " + db + ".notes",
		} {
			refused(app.url, stmt)
		}
		// A table function that is kept as a table shows the rows of its reader.
		// The admin sees the other's row in it, which says that it is the right
		// that is missing and not the table.
		kept := fmt.Sprintf("kept_%d", i)
		app.exec("CREATE TABLE " + kept + " AS merge(REGEXP('" + app.name + "|" + db + "'), '^(notes_like|notes)$')")
		require.Equal(t, []string{"own"}, app.column("SELECT note FROM "+kept))
		require.Equal(t, []string{"a", "own"}, root.column("SELECT note FROM "+app.name+"."+kept+" ORDER BY note"))
		for _, into := range []string{kept, "FUNCTION merge('" + db + "', 'notes')",
			"FUNCTION merge('" + db + "', 'notes', 'notes')", "FUNCTION merge('" + db + "', 'notes', '" + db + ".notes')"} {
			_, err := request(ctx, app.url, "INSERT INTO "+into+" VALUES (66, 'theirs')", nil)
			require.Error(t, err, into)
		}
		require.Equal(t, []string{"a"}, root.column("SELECT note FROM "+db+".notes"))
		for j, user := range []string{"", "USER 'default' "} {
			words := fmt.Sprintf("words_%d_%d", i, j)
			app.exec("CREATE DICTIONARY " + words + " (id UInt64, note String) PRIMARY KEY id SOURCE(CLICKHOUSE(" +
				user + "DB '" + db + "' TABLE 'notes')) LAYOUT(FLAT()) LIFETIME(0)")
			refused(app.url, "SELECT * FROM "+words)
		}
	}
	// af says what the branch holds itself. The server counts the rows of the
	// others in the kept ones, and in one that the admin made.
	root.exec("CREATE TABLE " + app.name + ".by_admin (id UInt32, note String) ENGINE = Merge('" + other.name + "', 'notes')")
	all, err := p.Inventory(ctx)
	require.NoError(t, err)
	for _, r := range all {
		if r.ID == app.name {
			require.Equal(t, "5", r.Labels["tables"])
			require.Equal(t, "4", r.Labels["rows"])
		}
	}

	// A branch cannot call itself a golden, in one session or by single requests.
	marker := root.column("SELECT comment FROM system.databases WHERE name = '" + golden[0] + "'")[0]
	for _, stmt := range []string{
		"DROP DATABASE " + app.name + " SYNC", "DETACH DATABASE " + app.name,
		"CREATE DATABASE IF NOT EXISTS " + app.name + " COMMENT '" + marker + "'",
		"RENAME DATABASE " + app.name + " TO af_golden_mine",
	} {
		refused(app.url, stmt)
	}
	// Not even when the admin writes the label there.
	root.exec("CREATE DATABASE af_env_forged COMMENT '" + marker + "'")
	root.exec("DROP DATABASE " + golden[0] + " SYNC SETTINGS check_table_dependencies = 0")
	listed, err := p.ListGoldens(ctx)
	require.NoError(t, err)
	require.Empty(t, listed)
	_, err = p.Branch(ctx, gv.ID, "three")
	require.Error(t, err)
	root.exec("DROP DATABASE af_env_forged SYNC")
	gv, err = p.RefreshGolden(ctx, spec)
	require.NoError(t, err)

	require.Equal(t, []string{"a"}, other.column("SELECT note FROM notes"))

	// A dictionary that names a table of another environment does not hold it back.
	three, err := p.Branch(ctx, gv.ID, "three")
	require.NoError(t, err)
	app.exec("CREATE DICTIONARY hold (id UInt64, note String) PRIMARY KEY id SOURCE(CLICKHOUSE(DB '" +
		three.ProviderRef + "' TABLE 'notes')) LAYOUT(FLAT()) LIFETIME(0)")
	require.NoError(t, p.Destroy(ctx, three))
	require.Empty(t, root.column("SELECT name FROM system.databases WHERE name = '"+three.ProviderRef+"'"))

	// An af up that ended before the user was made, and an af down that ended
	// after either half.
	users := func(like string) []string {
		return root.column("SELECT name FROM system.users WHERE name LIKE '" + like + "'")
	}
	require.Len(t, users(app.name), 1)
	// A user from before loses the right when its branch is asked for again.
	root.exec("GRANT CREATE DATABASE, DROP DATABASE ON " + app.name + ".* TO " + app.name)
	_, err = p.Branch(ctx, gv.ID, "one")
	require.NoError(t, err)
	refused(app.url, "DROP DATABASE "+app.name)
	root.exec("DROP USER " + app.name)
	_, err = p.Branch(ctx, gv.ID, "one")
	require.NoError(t, err)
	app.exec("SELECT 1")
	root.exec("DROP DATABASE " + app.name)
	require.NoError(t, p.Destroy(ctx, branches[0]))
	require.Empty(t, users(app.name))
	require.NoError(t, p.Destroy(ctx, branches[0]))
	root.exec("DROP USER " + other.name)
	require.NoError(t, p.Destroy(ctx, branches[1]))
	require.Empty(t, users("af_env_%"))
	require.Empty(t, root.column("SELECT name FROM system.databases WHERE name LIKE 'af_env_%'"))

	t.Run("an older server", theOlderServerIsNamed)
}

func passwordOf(t *testing.T, address secrets.Value) string {
	t.Helper()
	u, err := url.Parse(address.Reveal())
	require.NoError(t, err)
	password, ok := u.User.Password()
	require.True(t, ok)
	return password
}

// The server also works by itself, after a statement has ended. So what counts is
// what the other environment holds afterwards, and not only that a statement is
// refused. This has a server of its own to say so in either case.
func TestNothingArrivesInAnotherEnvironmentLater(t *testing.T) {
	ctx := context.Background()
	p := ownUsers(t, ownServer(t).URL)
	gv, err := p.RefreshGolden(ctx, provider.GoldenSpec{
		RulesHash: "r", Provenance: "p", Mask: func(context.Context, secrets.Value) error { return nil },
		Verify: func(context.Context, secrets.Value) (string, error) { return "attested", nil },
	})
	require.NoError(t, err)
	envs := map[string]*scratch{}
	branches := map[string]provider.Branch{}
	for _, env := range []string{"writer", "reader"} {
		b, err := p.Branch(ctx, gv.ID, env)
		require.NoError(t, err)
		address, err := p.ConnString(ctx, b)
		require.NoError(t, err)
		branches[env], envs[env] = b, &scratch{t: t, name: b.ProviderRef, base: address, url: address}
	}
	app, other := envs["writer"], envs["reader"]
	tables := map[string]string{"soon": "1, 1, 1, 1, 1, 1, 1", "at_the_end": "1, 9000, 9000, 1000000, 1000000, 100000000, 100000000"}
	for table, when := range tables {
		for _, stmt := range []string{
			"CREATE TABLE " + table + " (n UInt64) ENGINE = Buffer('" + other.name + "', '" + table + "', " + when + ")",
			"INSERT INTO " + table + " VALUES (666)",
		} {
			_, err := request(ctx, app.url, stmt, nil)
			assert.Error(t, err, stmt)
		}
	}
	for table := range tables {
		other.exec("CREATE TABLE " + table + " (n UInt64) ENGINE = MergeTree ORDER BY n")
	}
	// The server runs a view that refreshes itself as the user that made it, and
	// nobody stops the one of another environment.
	other.exec("CREATE TABLE ticks (n UInt64) ENGINE = MergeTree ORDER BY n")
	other.exec("CREATE MATERIALIZED VIEW tick REFRESH EVERY 1 SECOND APPEND TO ticks AS SELECT toUInt64(1) AS n")
	app.exec("SYSTEM STOP VIEWS")
	app.exec("SYSTEM STOP MERGES")
	other.exec("TRUNCATE TABLE ticks")
	time.Sleep(4 * time.Second)
	assert.NotEmpty(t, other.column("SELECT n FROM ticks"))
	other.exec("OPTIMIZE TABLE ticks FINAL")
	assert.Empty(t, other.column("SELECT n FROM soon"), "rows arrived while both were up")
	require.NoError(t, p.Destroy(ctx, branches["writer"]))
	assert.Empty(t, other.column("SELECT n FROM at_the_end"), "rows arrived when the environment went")
	require.NoError(t, p.Destroy(ctx, branches["reader"]))
}

// A server from before is used as it is, and named.
func theOlderServerIsNamed(t *testing.T) {
	for password, want := range map[string]string{
		"antifailure-local-only": "with a password that is public. ",
		"a-password-of-its-own":  "without a limit on the kinds of table. ",
	} {
		t.Run(want, func(t *testing.T) { olderServer(t, password, want) })
	}
}

func olderServer(t *testing.T, password, want string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cli, err := dockerutil.Client()
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	name := fmt.Sprintf("af-test-clickhouse-old-%d", time.Now().UnixNano())
	_, err = cli.ContainerCreate(ctx, dockerclient.ContainerCreateOptions{Name: name,
		Config: &container.Config{
			Image: clickhouse.LocalServerImage, Labels: dockerutil.Managed("clickhouse-server", "", time.Now()),
			Env: []string{"CLICKHOUSE_PASSWORD=" + password},
		},
		HostConfig: &container.HostConfig{PortBindings: network.PortMap{
			network.MustParsePort("8123/tcp"): {{HostIP: netip.MustParseAddr("127.0.0.1")}},
		}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { removeContainer(t, name) })
	server, err := clickhouse.EnsureLocalServer(ctx, clickhouse.LocalServerOptions{Name: name})
	require.NoError(t, err)
	require.Equal(t, password == "antifailure-local-only", server.Public)
	require.Contains(t, server.Warning, " was started by an older af, "+want)
	require.Contains(t, server.Warning, "docker rm -fv "+name)
}

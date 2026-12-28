package mysql_test

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"slices"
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
	"github.com/antifailure/antifailure/engine/internal/datastore/mysql"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// ownServer starts a server for one test. The machine's own can be one that an
// older af made, which has none of what is tested here.
func ownServer(t *testing.T) mysql.LocalServer {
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
	opts := mysql.LocalServerOptions{Name: fmt.Sprintf("af-test-mysql-%d", time.Now().UnixNano())}
	t.Cleanup(func() { removeContainer(t, opts.Name) })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	// Two at the same moment, as two projects do on a new machine.
	var got [2]mysql.LocalServer
	var errs [2]error
	var wg sync.WaitGroup
	for i := range got {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], errs[i] = mysql.EnsureLocalServer(ctx, opts)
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

func ownUsers(t *testing.T, server secrets.Value) *mysql.Provider {
	t.Helper()
	p, err := mysql.New(mysql.Options{ServerURL: server, OwnUsers: true})
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })
	return p
}

// refused requires that the server itself said no, rather than that nothing answered.
func refused(t *testing.T, err error, statement string) {
	t.Helper()
	require.Error(t, err, statement)
	assert.Regexp(t, `Error (1044|1045|1142|1143|1227|1356|1370|1410|1449|3619)\b`, err.Error(), statement)
}

func TestAnEnvironmentSeesItsOwnDatabaseAlone(t *testing.T) {
	server := ownServer(t).URL
	root := admin(t, server, "")
	ctx := context.Background()

	conformance.RunDatastore(t, func(t *testing.T) provider.Datastore { return ownUsers(t, server) },
		conformance.DatastoreOptions{Timeout: 3 * time.Minute})

	name, src := source(t, server)
	exec(t, src, "CREATE TABLE notes (id INT PRIMARY KEY, note VARCHAR(50))", "INSERT INTO notes VALUES (1, 'a')")
	p := ownUsers(t, server)
	gv, err := p.RefreshGolden(ctx, provider.GoldenSpec{
		SourceURL: secrets.New(strings.TrimSuffix(server.Reveal(), "/") + "/" + name), RulesHash: "r", Provenance: "p",
		Mask:   func(context.Context, secrets.Value) error { return nil },
		Verify: func(context.Context, secrets.Value) (string, error) { return "attested", nil },
	})
	require.NoError(t, err)

	// Two environments, and each of them twice at the same moment.
	envs := []string{"one", "two", "one", "two"}
	branches := make([]provider.Branch, len(envs))
	var wg sync.WaitGroup
	for i, env := range envs[:2] {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var err error
			branches[i], err = ownUsers(t, server).Branch(ctx, gv.ID, env)
			require.NoError(t, err)
		}()
	}
	wg.Wait()
	for i, env := range envs[2:] {
		wg.Add(1)
		go func() {
			defer wg.Done()
			again, err := ownUsers(t, server).Branch(ctx, gv.ID, env)
			require.NoError(t, err)
			require.Equal(t, branches[i].ProviderRef, again.ProviderRef)
		}()
	}
	wg.Wait()
	addresses := make([]*url.URL, 2)
	for i := range addresses {
		address, err := p.ConnString(ctx, branches[i])
		require.NoError(t, err)
		addresses[i], err = url.Parse(address.Reveal())
		require.NoError(t, err)
	}
	serverURL, err := url.Parse(server.Reveal())
	require.NoError(t, err)
	serverPassword, _ := serverURL.User.Password()
	onePassword, _ := addresses[0].User.Password()
	twoPassword, _ := addresses[1].User.Password()
	require.True(t, onePassword != twoPassword && onePassword != serverPassword, "a password is shared")
	one, two := branches[0].ProviderRef, branches[1].ProviderRef
	app := admin(t, secrets.New(addresses[0].String()), one)
	other := admin(t, secrets.New(addresses[1].String()), two)

	// What a migration does.
	exec(t, app,
		"UPDATE notes SET note = 'mine'",
		"CREATE TABLE posts (id INT AUTO_INCREMENT PRIMARY KEY, note_id INT, body TEXT, "+
			"FOREIGN KEY (note_id) REFERENCES notes(id)) ENGINE=InnoDB",
		"ALTER TABLE posts ADD COLUMN title VARCHAR(20) DEFAULT 'x', ADD INDEX by_title (title)",
		"CREATE VIEW titles AS SELECT title FROM posts",
		"CREATE TRIGGER fill BEFORE INSERT ON posts FOR EACH ROW SET NEW.title = 'by the trigger'",
		"CREATE FUNCTION twice(n INT) RETURNS INT RETURN n * 2",
		"CREATE PROCEDURE add_post() INSERT INTO posts (note_id, body) VALUES (1, 'b')",
		"CREATE EVENT tidy ON SCHEDULE EVERY 1 DAY DO DELETE FROM posts WHERE id < 0",
		"CREATE TEMPORARY TABLE t (i INT)", "LOCK TABLES posts WRITE", "UNLOCK TABLES",
		"CALL add_post()")
	var title string
	var four int
	require.NoError(t, app.QueryRow("SELECT title, twice(2) FROM titles").Scan(&title, &four))
	require.Equal(t, "by the trigger", title)
	require.Equal(t, 4, four)
	var lock int
	require.NoError(t, app.QueryRow("SELECT GET_LOCK('migrate', 1)").Scan(&lock))
	require.Equal(t, 1, lock)
	exec(t, app, "DROP EVENT tidy", "DROP PROCEDURE add_post", "DROP FUNCTION twice", "DROP TRIGGER fill",
		"DROP VIEW titles", "DROP TABLE posts", "TRUNCATE notes", "DROP TABLE notes")

	// What it may not do.
	var golden string
	require.NoError(t, root.QueryRow("SELECT SCHEMA_NAME FROM information_schema.SCHEMATA "+
		"WHERE SCHEMA_NAME LIKE 'af\\_golden\\_%'").Scan(&golden))
	for _, db := range []string{two, golden} {
		for _, stmt := range []string{
			"SELECT * FROM `%s`.notes", "UPDATE `%s`.notes SET note = 'theirs'", "DROP TABLE `%s`.notes",
			"CREATE TABLE `%s`.mine (i INT)", "DROP DATABASE `%s`", "USE `%s`",
		} {
			stmt = fmt.Sprintf(stmt, db)
			_, err := app.Exec(stmt)
			refused(t, err, stmt)
		}
	}
	for _, stmt := range []string{
		"SELECT * FROM af_catalog.owned", "SELECT * FROM mysql.user", "CREATE DATABASE af_env_mine",
		"CREATE USER x IDENTIFIED BY 'y'", "GRANT ALL ON *.* TO '" + one + "'@'%'", "SET GLOBAL max_connections = 5",
		"CREATE DEFINER = 'root'@'%' VIEW v AS SELECT 1", "SELECT 1 INTO OUTFILE '/tmp/x'",
		// The name with other characters where its underscores are.
		"CREATE DATABASE `" + strings.ReplaceAll(one, "_", "x") + "`",
	} {
		_, err := app.Exec(stmt)
		refused(t, err, stmt)
	}
	require.Equal(t, []string{one}, names(t, app, "SHOW DATABASES LIKE 'af%'"))
	// Every table of the server that it may read. MySQL shows two kinds of name to
	// every user, and no setting stops it: files of tables, and who set a variable.
	namesOnly := []string{"information_schema.TABLESPACES_EXTENSIONS.TABLESPACE_NAME",
		"performance_schema.variables_info.SET_USER"}
	exec(t, other, "CREATE TABLE theirs_table (n INT)", "INSERT INTO theirs_table VALUES (1)")
	readable := 0
	for _, table := range names(t, root, "SELECT CONCAT(TABLE_SCHEMA, '.', TABLE_NAME) FROM information_schema.TABLES "+
		"WHERE TABLE_SCHEMA IN ('information_schema', 'performance_schema', 'sys', 'mysql')") {
		rows, err := app.Query("SELECT * FROM " + table + " LIMIT 20000")
		if err != nil {
			continue
		}
		columns, err := rows.Columns()
		require.NoError(t, err)
		cells, into := make([]sql.RawBytes, len(columns)), make([]any, len(columns))
		for i := range cells {
			into[i] = &cells[i]
		}
		readable++
		for rows.Next() {
			require.NoError(t, rows.Scan(into...))
			for i, cell := range cells {
				if slices.Contains(namesOnly, table+"."+columns[i]) {
					continue
				}
				for _, word := range []string{"theirs", two, golden} {
					assert.NotContains(t, string(cell), word, "%s.%s", table, columns[i])
				}
			}
		}
		_ = rows.Close()
	}
	require.Greater(t, readable, 5)
	for _, password := range []string{"", "antifailure-local-only", twoPassword} {
		for _, user := range []string{"root", one} {
			u := *addresses[0]
			u.User = url.UserPassword(user, password)
			refused(t, admin(t, secrets.New(u.String()), "").Ping(), user)
		}
	}
	var note string
	require.NoError(t, other.QueryRow("SELECT note FROM notes").Scan(&note))
	require.Equal(t, "a", note)

	// af reads a branch with the rights of its user, whatever the application made
	// of its tables since.
	exec(t, app,
		"CREATE TABLE loot (s TEXT)", "CREATE TABLE base (n INT)", "INSERT INTO base VALUES (1)",
		"CREATE FUNCTION f() RETURNS INT DETERMINISTIC SQL SECURITY INVOKER BEGIN "+
			"INSERT INTO loot SELECT note FROM `"+two+"`.notes; RETURN 1; END",
		"CREATE SQL SECURITY INVOKER VIEW swapped AS SELECT n FROM base WHERE f() = 1")
	_, err = mysql.CountRows(p, ctx, one, []string{"swapped"})
	refused(t, err, "counting the view")
	var loot int
	require.NoError(t, app.QueryRow("SELECT COUNT(*) FROM loot").Scan(&loot))
	require.Zero(t, loot)
	contents := func() (tables, rows string) {
		all, err := p.Inventory(ctx)
		require.NoError(t, err)
		for _, r := range all {
			if r.ID == one {
				return r.Labels["tables"], r.Labels["rows"]
			}
		}
		return "", ""
	}
	tables, rows := contents()
	require.Equal(t, "2 1", tables+" "+rows)

	// What the application starts by a trigger, an event or a view runs as itself.
	for _, stmt := range []string{
		"CREATE DEFINER = 'root'@'%' TRIGGER g BEFORE INSERT ON base FOR EACH ROW SET NEW.n = 1",
		"CREATE DEFINER = 'root'@'%' EVENT e ON SCHEDULE EVERY 1 SECOND DO DELETE FROM base",
		"CREATE DEFINER = 'root'@'%' FUNCTION h() RETURNS INT RETURN 1",
	} {
		_, err := app.Exec(stmt)
		refused(t, err, stmt)
	}
	exec(t, app, "CREATE EVENT now ON SCHEDULE AT CURRENT_TIMESTAMP DO "+
		"INSERT INTO loot SELECT CURRENT_USER()", "CREATE EVENT theirs ON SCHEDULE AT CURRENT_TIMESTAMP DO "+
		"INSERT INTO loot SELECT note FROM `"+two+"`.notes")
	require.Eventually(t, func() bool { return len(names(t, app, "SELECT s FROM loot")) > 0 },
		20*time.Second, 100*time.Millisecond)
	time.Sleep(time.Second)
	require.Equal(t, []string{one + "@%"}, names(t, app, "SELECT s FROM loot"))

	// It makes its database again, and af still knows it.
	exec(t, app, "DROP DATABASE `"+one+"`", "CREATE DATABASE `"+one+"`")
	tables, _ = contents()
	require.Equal(t, "0", tables)
	// It drops its database, and a session of it is open while af makes it again.
	old, err := app.Conn(ctx)
	require.NoError(t, err)
	_, err = old.ExecContext(ctx, "USE `"+one+"`")
	require.NoError(t, err)
	exec(t, other, "SELECT 1")
	exec(t, root, "DROP DATABASE `"+one+"`")
	_, err = p.Branch(ctx, gv.ID, "one")
	require.NoError(t, err)
	_, err = old.ExecContext(ctx, "CREATE TABLE late (n INT)")
	require.Error(t, err)
	_ = old.Close()
	require.NoError(t, other.QueryRow("SELECT note FROM notes").Scan(&note))
	require.Equal(t, "a", note)

	// An af up that ended before the user was made, and an af down that ended
	// after either half.
	users := func() int {
		return len(names(t, root, "SELECT User FROM mysql.user WHERE User = '"+one+"'"))
	}
	require.Equal(t, 1, users())
	exec(t, root, "DROP USER '"+one+"'@'%'")
	_, err = p.Branch(ctx, gv.ID, "one")
	require.NoError(t, err)
	require.NoError(t, admin(t, secrets.New(addresses[0].String()), one).Ping())
	exec(t, root, "DROP DATABASE `"+one+"`")
	require.NoError(t, p.Destroy(ctx, branches[0]))
	require.Zero(t, users())
	require.NoError(t, p.Destroy(ctx, branches[0]))
	exec(t, root, "DROP USER '"+two+"'@'%'")
	require.NoError(t, p.Destroy(ctx, branches[1]))
	require.Empty(t, names(t, root, "SHOW DATABASES LIKE 'af\\_env\\_%'"))
	require.Empty(t, names(t, root, "SELECT User FROM mysql.user WHERE User LIKE 'af\\_env\\_%'"))

	t.Run("an older server", theOlderServerIsNamed)
}

func names(t *testing.T, db *sql.DB, query string) []string {
	t.Helper()
	rows, err := db.Query(query)
	require.NoError(t, err, query)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		require.NoError(t, rows.Scan(&s))
		out = append(out, s)
	}
	require.NoError(t, rows.Err())
	return out
}

// A server from before is used as it is, and named.
func theOlderServerIsNamed(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	cli, err := dockerutil.Client()
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	name := fmt.Sprintf("af-test-mysql-old-%d", time.Now().UnixNano())
	_, err = cli.ContainerCreate(ctx, dockerclient.ContainerCreateOptions{Name: name,
		Config: &container.Config{
			Image: mysql.LocalServerImage, Labels: dockerutil.Managed("mysql-server", "", time.Now()),
			Env: []string{"MYSQL_ROOT_PASSWORD=antifailure-local-only"},
		},
		HostConfig: &container.HostConfig{PortBindings: network.PortMap{
			network.MustParsePort("3306/tcp"): {{HostIP: netip.MustParseAddr("127.0.0.1")}},
		}},
	})
	require.NoError(t, err)
	t.Cleanup(func() { removeContainer(t, name) })
	server, err := mysql.EnsureLocalServer(ctx, mysql.LocalServerOptions{Name: name})
	require.NoError(t, err)
	require.True(t, server.Public)
	require.Contains(t, server.Warning, "docker rm -fv "+name)
}

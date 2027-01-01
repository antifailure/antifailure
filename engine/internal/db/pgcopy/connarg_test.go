package pgcopy

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// The password of a database reaches pg_dump and pg_restore in their
// environment, which only the user running them can read, and not among their
// arguments. These are the strings a connection is written as, and for each one what
// may stay on the command line and what has to travel in the environment.
func TestSplitPassword_TakesThePasswordOutAndLeavesTheRestAsWritten(t *testing.T) {
	tests := []struct {
		name     string
		conn     string
		arg      string
		password string
	}{
		{
			"a url",
			"postgres://app:s3cret@db.internal:5432/shop?sslmode=require",
			"postgres://app@db.internal:5432/shop?sslmode=require", "s3cret",
		},
		{
			"the other spelling of the scheme",
			"postgresql://app:s3cret@db.internal/shop",
			"postgresql://app@db.internal/shop", "s3cret",
		},
		{
			"a password written with escapes is handed over decoded",
			"postgres://app:p%40ss%2Fw%3Ard%25@db/shop",
			"postgres://app@db/shop", "p@ss/w:rd%",
		},
		{
			"a colon in the password belongs to the password",
			"postgres://app:s3:cret@db/shop",
			"postgres://app@db/shop", "s3:cret",
		},
		{
			"several hosts",
			"postgres://app:s3cret@one:5432,two:5433/shop?target_session_attrs=primary",
			"postgres://app@one:5432,two:5433/shop?target_session_attrs=primary", "s3cret",
		},
		{
			"an address in brackets",
			"postgres://app:s3cret@[::1]:5432/shop",
			"postgres://app@[::1]:5432/shop", "s3cret",
		},
		{
			"a password given as a parameter",
			"postgres://app@db/shop?password=s3cret&sslmode=require",
			"postgres://app@db/shop?sslmode=require", "s3cret",
		},
		{
			"a parameter is read after the one beside the user and replaces it",
			"postgres://app:old@db/shop?sslmode=require&password=n%65w",
			"postgres://app@db/shop?sslmode=require", "new",
		},
		{
			"a password that was the only parameter takes the question mark with it",
			"postgres://app@db/shop?password=s3cret",
			"postgres://app@db/shop", "s3cret",
		},
		{
			"settings",
			"host=db.internal port=5432 user=app password=s3cret dbname=shop",
			"host='db.internal' port='5432' user='app' dbname='shop'", "s3cret",
		},
		{
			"a quoted setting, with the two characters a backslash protects",
			`host=db user=app password='it\'s a \\ secret' dbname=shop`,
			"host='db' user='app' dbname='shop'", `it's a \ secret`,
		},
		{
			"a backslash outside quotes keeps the blank after it",
			`host=db password=s3\ cret dbname=shop`,
			"host='db' dbname='shop'", "s3 cret",
		},
		{
			"blanks around the equals sign, and a quote that ends without one",
			"host = db password = 's3cret'dbname=shop",
			"host='db' dbname='shop'", "s3cret",
		},
		{
			"the other settings keep what they held, quoted again",
			`host=db application_name='nightly refresh' options='-c search_path=it\'s' password=s3cret`,
			`host='db' application_name='nightly refresh' options='-c search_path=it\'s'`, "s3cret",
		},
		{
			"the last of two passwords is the one that is used",
			"host=db password=first password=second",
			"host='db'", "second",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			arg, password := splitPassword(tc.conn)
			require.Equal(t, tc.arg, arg)
			require.Equal(t, tc.password, password)

			// What goes on the command line names no password of its own, or
			// the child would use that one and ignore the environment.
			again, left := splitPassword(arg)
			require.Equal(t, arg, again)
			require.Empty(t, left)
		})
	}
}

// A string is only rewritten when the child is certain to connect with what it
// connected with before. Everything here is handed over exactly as written, so
// the child says about it whatever it always said.
func TestSplitPassword_LeavesAStringAloneWhenItCannotBeSureWhatTheChildWouldRead(t *testing.T) {
	tests := []struct {
		name string
		conn string
	}{
		{"no password", "postgres://app@db/shop?sslmode=require"},
		{"an empty password, which is no password", "postgres://app:@db/shop"},
		{"no user at all", "postgres://db.internal:5432/shop"},
		{"an at sign after the first slash is not the end of a user", "postgres://db/shop?application_name=a:b@c"},
		{"an escape that is not one", "postgres://app:s3%zzcret@db/shop"},
		{"an escape cut short", "postgres://app:s3cret%4@db/shop"},
		{"an escaped zero byte", "postgres://app:s3%00cret@db/shop"},
		{"a blank inside a url", "postgres://app:s3 cret@db/shop"},
		{"a service, whose file is read before the environment", "postgres://app:s3cret@db/shop?service=prod"},
		{"a password parameter with no value sign", "postgres://app@db/shop?password"},
		{"a password parameter with two", "postgres://app@db/shop?password=a=b"},
		{"settings with no password", "host=db user=app dbname=shop"},
		{"settings that name a service", "service=prod password=s3cret"},
		{"a quote that never closes", "host=db password='s3cret"},
		{"a setting with no equals sign", "host=db password"},
		{"settings that would read as a url once written back", " postgres://x=1 password=s3cret"},
		{"a database name and nothing else", "shop"},
		{"nothing", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			arg, password := splitPassword(tc.conn)
			require.Equal(t, tc.conn, arg)
			require.Empty(t, password)
		})
	}
}

// Whatever it is given, the split returns, and what it puts on the command line
// has no password left in it to take out.
func FuzzSplitPassword(f *testing.F) {
	for _, seed := range []string{
		"postgres://app:s3cret@db.internal:5432/shop?sslmode=require",
		"postgresql://app:p%40ss@db/shop?password=x&password=y",
		"postgres://a:b@c:d@e/f?g=h",
		"postgres://app:%",
		"postgres://:@/?",
		"host=db password='it\\'s' dbname=shop",
		"password=\\",
		"password='\\",
		" = password = x",
		"",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, conn string) {
		arg, password := splitPassword(conn)
		if password == "" && arg != conn {
			// The only string rewritten with nothing to hand over is one whose
			// password setting was empty.
			_, again := splitPassword(arg)
			require.Empty(t, again)
			return
		}
		if arg == conn {
			require.Empty(t, password, "a password was taken and the string still carries it: %q", conn)
			return
		}
		again, left := splitPassword(arg)
		require.Equal(t, arg, again, "the string on the command line still had a password in it: %q", conn)
		require.Empty(t, left)
	})
}

func TestToolCommand_PutsTheDatabaseOnTheCommandLineAndThePasswordInTheEnvironment(t *testing.T) {
	ctx := context.Background()

	cmd := toolCommand(ctx, "pg_dump", secrets.New("postgres://app:s3cret@db/shop"), "--format=custom")
	require.Equal(t, []string{"pg_dump", "--format=custom", "--dbname=postgres://app@db/shop"}, cmd.Args)
	require.Equal(t, []string{"PGCONNECT_TIMEOUT=30", "PGPASSWORD=s3cret"}, cmd.Env)

	// With no password to hand over the variable is not set at all. Set and
	// empty would be read as no password, and so would a password file be
	// skipped, where leaving it out lets the child look one up as it always did.
	cmd = toolCommand(ctx, "pg_restore", secrets.New("postgres://app@db/shop"))
	require.Equal(t, []string{"pg_restore", "--dbname=postgres://app@db/shop"}, cmd.Args)
	require.Equal(t, []string{"PGCONNECT_TIMEOUT=30"}, cmd.Env)
}

// recordingTools installs a pg_dump and a pg_restore that write down what each
// real run was given: its arguments, and the password its environment held.
//
// version is what they answer --version with. A copy picks the install that
// matches the server it is reading, so a test against a real server has to make
// these claim that server's version to be the ones that are run.
func recordingTools(t *testing.T, version int) (dumpRecord, restoreRecord string) {
	t.Helper()
	dir := t.TempDir()
	dumpRecord = filepath.Join(dir, "dump.txt")
	restoreRecord = filepath.Join(dir, "restore.txt")
	answer := ""
	if version > 0 {
		answer = "printf '(PostgreSQL) " + strconv.Itoa(version) + ".0\\n'; "
	}
	record := func(path string) string {
		return `{
	printf 'PGPASSWORD=%s\n' "$PGPASSWORD"
	for a in "$@"; do printf 'arg=%s\n' "$a"; done
} >> ` + path + "\n"
	}
	dump := `#!/bin/sh
for a in "$@"; do
	case $a in
		--version) ` + answer + `exit 0;;
	esac
done
` + record(dumpRecord) + `for a in "$@"; do
	case $a in
		--file=*) printf 'dump\n' > "${a#--file=}";;
	esac
done
printf 'dump\n'
exit 0
`
	restore := `#!/bin/sh
for a in "$@"; do
	case $a in
		--version) ` + answer + `exit 0;;
		--list) printf '1; 0 0 TABLE DATA public t1 postgres\n'; exit 0;;
	esac
done
` + record(restoreRecord) + `cat > /dev/null
exit 0
`
	fakeTools(t, dump, restore)
	return dumpRecord, restoreRecord
}

// requireOffTheCommandLine reads what a recorded tool was given and fails if a
// run had the password among its arguments or did not have it in its
// environment.
func requireOffTheCommandLine(t *testing.T, record, password, database string) {
	t.Helper()
	data, err := os.ReadFile(record)
	require.NoError(t, err, "the tool was never run")
	runs := 0
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if value, ok := strings.CutPrefix(line, "PGPASSWORD="); ok {
			runs++
			require.Equal(t, password, value, "the run was not handed the password in its environment")
			continue
		}
		require.NotContains(t, line, password, "the password was on the command line")
	}
	require.Positive(t, runs)
	require.Contains(t, string(data), "arg=--dbname="+database, "the run was not told which database")
}

func TestNoCopyPutsAPasswordOnACommandLine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binaries are shell scripts")
	}
	// Nothing listens on port 1, for the reason noDatabase gives. The two
	// passwords differ so that a run handed the other database's would show.
	source := secrets.New("postgres://reader:Pr0duction-Pass@127.0.0.1:1/shop?sslmode=disable")
	target := secrets.New("postgres://writer:G0lden-Pass@127.0.0.1:1/golden?sslmode=disable")
	const sourceArg = "postgres://reader@127.0.0.1:1/shop?sslmode=disable"
	const targetArg = "postgres://writer@127.0.0.1:1/golden?sslmode=disable"

	copies := []struct {
		name          string
		run           func(ctx context.Context) error
		dump, restore bool
	}{
		{"through a pipe", func(ctx context.Context) error {
			return copyThroughPipe(ctx, source, target, CopyOptions{})
		}, true, true},
		{"through an archive", func(ctx context.Context) error {
			return copyThroughArchive(ctx, source, target, CopyOptions{})
		}, true, true},
		{"a dump to a writer", func(ctx context.Context) error {
			return DumpTo(ctx, source, io.Discard)
		}, true, false},
		{"a restore from a reader", func(ctx context.Context) error {
			return RestoreFrom(ctx, target, strings.NewReader("dump\n"))
		}, false, true},
	}
	for _, tc := range copies {
		t.Run(tc.name, func(t *testing.T) {
			dumpRecord, restoreRecord := recordingTools(t, 0)
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			require.NoError(t, tc.run(ctx))
			if tc.dump {
				requireOffTheCommandLine(t, dumpRecord, "Pr0duction-Pass", sourceArg)
			}
			if tc.restore {
				requireOffTheCommandLine(t, restoreRecord, "G0lden-Pass", targetArg)
			}
		})
	}
}

// passwordOf is the password a test server's address carries. A server that
// takes none proves nothing about where a password travels, so the tests that
// ask are skipped against one.
func passwordOf(t *testing.T, conn secrets.Value) string {
	t.Helper()
	u, err := url.Parse(conn.Reveal())
	require.NoError(t, err)
	password, _ := u.User.Password()
	if password == "" {
		t.Skip("skipped: the test Postgres address carries no password")
	}
	return password
}

// CopyTableData asks the source which of the tables it has before it runs
// anything, so it is the one copy that needs a server to get as far as pg_dump.
func TestCopyTableData_KeepsThePasswordOffBothCommandLines(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binaries are shell scripts")
	}
	admin := testDatabaseURL(t)
	password := passwordOf(t, admin)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	db := scratchDatabase(t, admin, fmt.Sprintf("af_argv_%d", time.Now().UnixNano()))
	require.NoError(t, Exec(ctx, db, `CREATE TABLE public.argv_probe (id int PRIMARY KEY)`))

	dumpRecord, restoreRecord := recordingTools(t, serverMajor(ctx, db))
	require.NoError(t, CopyTableData(ctx, db, db, []string{"public.argv_probe"}))

	arg, _ := splitPassword(db.Reveal())
	requireOffTheCommandLine(t, dumpRecord, password, arg)
	requireOffTheCommandLine(t, restoreRecord, password, arg)
}

// The fakes show where the password went. This shows the real pg_dump and
// pg_restore still sign in with it there, for an address written either way.
func TestARealDumpAndRestoreSignInWithThePasswordFromTheEnvironment(t *testing.T) {
	admin := testDatabaseURL(t)
	password := passwordOf(t, admin)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()

	stamp := time.Now().UnixNano()
	source := scratchDatabase(t, admin, fmt.Sprintf("af_env_src_%d", stamp))
	require.NoError(t, Exec(ctx, source, `
		CREATE TABLE public.env_probe (id int PRIMARY KEY, name text NOT NULL);
		INSERT INTO public.env_probe VALUES (1, 'one'), (2, 'two');`))

	// settings writes an address as libpq settings, quoted the way a password
	// with a blank in it would have to be.
	settings := func(conn secrets.Value) secrets.Value {
		u, err := url.Parse(conn.Reveal())
		require.NoError(t, err)
		port := ""
		if u.Port() != "" {
			port = " port=" + u.Port()
		}
		return secrets.New(fmt.Sprintf("host=%s%s user=%s password='%s' dbname=%s sslmode=disable",
			u.Hostname(), port, u.User.Username(),
			strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(password),
			strings.TrimPrefix(u.Path, "/")))
	}

	forms := []struct {
		name string
		as   func(secrets.Value) secrets.Value
	}{
		{"a url", func(v secrets.Value) secrets.Value { return v }},
		{"settings", settings},
	}
	for n, form := range forms {
		t.Run(form.name, func(t *testing.T) {
			target := scratchDatabase(t, admin, fmt.Sprintf("af_env_tgt_%d_%d", stamp, n))

			var dump bytes.Buffer
			require.NoError(t, DumpTo(ctx, form.as(source), &dump))
			require.NoError(t, RestoreFrom(ctx, form.as(target), &dump))

			db := openForTest(t, target)
			defer func() { _ = db.Close() }()
			var rows int
			require.NoError(t, db.QueryRowContext(ctx, `SELECT count(*) FROM public.env_probe`).Scan(&rows))
			require.Equal(t, 2, rows)
		})
	}
}

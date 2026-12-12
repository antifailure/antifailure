package pgcopy

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// splitFakeTools installs a pg_dump and a pg_restore that record every call.
// The dump writes the archive file the restore reads; the restore records each
// non-listing invocation on its own line, so a test can count restores.
func splitFakeTools(t *testing.T) (dumpRecord, restoreRecord string) {
	t.Helper()
	dir := t.TempDir()
	dumpRecord = filepath.Join(dir, "dumps.txt")
	restoreRecord = filepath.Join(dir, "restores.txt")
	// toolMajor asks each binary for its version, so only a call that names an
	// output file is a dump, and only a call that names a toc is a restore.
	dump := `#!/bin/sh
for a in "$@"; do
	case $a in
		--file=*) f=${a#--file=}; printf 'dump\n' > "$f"; printf 'dump\n' >> ` + dumpRecord + `;;
	esac
done
exit 0
`
	restore := `#!/bin/sh
is_list=0
for a in "$@"; do
	case $a in
		--list) is_list=1;;
		--use-list=*) printf 'restore\n' >> ` + restoreRecord + `;;
	esac
done
if [ "$is_list" = "1" ]; then
	printf '1; 0 0 TABLE DATA public t1 postgres\n2; 0 0 EVENT TRIGGER - pgrst_drop_watch postgres\n'
fi
exit 0
`
	fakeTools(t, dump, restore)
	return dumpRecord, restoreRecord
}

func countLines(t *testing.T, path string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return 0
	}
	require.NoError(t, err)
	return len(strings.Split(strings.TrimSpace(string(data)), "\n"))
}

func TestArchiveCloseRemovesTheDirectoryAndIsIdempotent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binaries are shell scripts")
	}
	splitFakeTools(t)
	// Set after the fake tools are written, because their directory is made
	// in the temporary directory too and would be counted below.
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	ctx, source, _ := noDatabase(t)
	a, err := DumpArchive(ctx, source, CopyOptions{})
	require.NoError(t, err)

	entries, err := os.ReadDir(tmp)
	require.NoError(t, err)
	require.Len(t, entries, 1, "the archive should be the only thing in TMPDIR")
	require.FileExists(t, a.Path)

	require.NoError(t, a.Close())
	entries, err = os.ReadDir(tmp)
	require.NoError(t, err)
	require.Empty(t, entries, "Close must remove the archive's directory")

	// A second close, and several at once, must be harmless.
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			require.NoError(t, a.Close())
		}()
	}
	wg.Wait()
	require.NoError(t, a.Close())

	var nilArchive *Archive
	require.NoError(t, nilArchive.Close())
}

func TestPrefetchedArchiveCanBeRestoredTwice(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake binaries are shell scripts")
	}
	t.Setenv("TMPDIR", t.TempDir())
	dumpRecord, restoreRecord := splitFakeTools(t)

	ctx, source, target := noDatabase(t)
	opts := CopyOptions{ExcludeArchiveKinds: []string{"EVENT TRIGGER"}}
	a, err := DumpArchive(ctx, source, opts)
	require.NoError(t, err)
	t.Cleanup(func() { _ = a.Close() })

	require.NoError(t, RestoreArchive(ctx, source, target, a, opts))
	require.NoError(t, RestoreArchive(ctx, source, target, a, opts),
		"a second restore of the same archive must work, as a retried stage needs")

	require.Equal(t, 1, countLines(t, dumpRecord), "the archive was dumped once")
	require.Equal(t, 2, countLines(t, restoreRecord), "the archive was restored twice")
	require.FileExists(t, a.Path, "restoring must not consume the archive")

	// A closed archive is refused rather than restored from a missing file.
	require.NoError(t, a.Close())
	err = RestoreArchive(ctx, source, target, a, opts)
	require.Error(t, err)
	require.Contains(t, err.Error(), "closed")
	require.Equal(t, 2, countLines(t, restoreRecord))
}

// TestDumpArchiveThenRestoreArchiveEqualsCopyThroughArchive proves that the
// split is the same copy: a database copied in one call and one copied through
// a dump made first and restored after land the same tables and rows. Needs a
// real Postgres; it skips without one.
func TestDumpArchiveThenRestoreArchiveEqualsCopyThroughArchive(t *testing.T) {
	admin := testDatabaseURL(t)
	stamp := fmt.Sprintf("%d", time.Now().UnixNano())
	src := scratchDatabase(t, admin, "af_split_src_"+stamp)
	tgtOne := scratchDatabase(t, admin, "af_split_one_"+stamp)
	tgtTwo := scratchDatabase(t, admin, "af_split_two_"+stamp)

	db := openForTest(t, src)
	_, err := db.Exec(`CREATE TABLE public.split_probe (id integer PRIMARY KEY, name text NOT NULL);
		INSERT INTO public.split_probe VALUES (1, 'one'), (2, 'two');
		CREATE SEQUENCE public.split_seq START 40;
		SELECT nextval('public.split_seq');`)
	require.NoError(t, err)
	require.NoError(t, db.Close())

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	opts := CopyOptions{ExcludeArchiveKinds: []string{"EVENT TRIGGER"}}

	require.NoError(t, copyThroughArchive(ctx, src, tgtOne, opts))

	a, err := DumpArchive(ctx, src, opts)
	require.NoError(t, err)
	defer func() { _ = a.Close() }()
	require.NoError(t, RestoreArchive(ctx, src, tgtTwo, a, opts))

	require.Equal(t, snapshotOf(t, tgtOne), snapshotOf(t, tgtTwo))
	require.Equal(t, snapshotOf(t, src), snapshotOf(t, tgtTwo))
}

// scratchDatabase creates an empty database on the server admin names, drops
// it when the test ends, and returns its URL.
func scratchDatabase(t *testing.T, admin secrets.Value, name string) secrets.Value {
	t.Helper()
	db := openForTest(t, admin)
	_, err := db.Exec("CREATE DATABASE " + quoteIdent(name))
	require.NoError(t, err)
	require.NoError(t, db.Close())
	t.Cleanup(func() {
		c := openForTest(t, admin)
		defer func() { _ = c.Close() }()
		_, _ = c.Exec("DROP DATABASE IF EXISTS " + quoteIdent(name) + " WITH (FORCE)")
	})
	u, err := url.Parse(admin.Reveal())
	require.NoError(t, err)
	u.Path = "/" + name
	return secrets.New(u.String())
}

func openForTest(t *testing.T, conn secrets.Value) *sql.DB {
	t.Helper()
	db, err := OpenDB(conn)
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	return db
}

// snapshotOf describes the application's tables and their rows, in a stable
// order, so two databases can be compared as values.
func snapshotOf(t *testing.T, conn secrets.Value) string {
	t.Helper()
	db := openForTest(t, conn)
	defer func() { _ = db.Close() }()
	var out strings.Builder
	rows, err := db.Query(`SELECT table_name FROM information_schema.tables
		WHERE table_schema = 'public' ORDER BY table_name`)
	require.NoError(t, err)
	var names []string
	for rows.Next() {
		var n string
		require.NoError(t, rows.Scan(&n))
		names = append(names, n)
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	for _, n := range names {
		out.WriteString("table " + n + "\n")
	}
	data, err := db.Query(`SELECT id, name FROM public.split_probe ORDER BY id`)
	require.NoError(t, err)
	for data.Next() {
		var id int
		var name string
		require.NoError(t, data.Scan(&id, &name))
		fmt.Fprintf(&out, "row %d %s\n", id, name)
	}
	require.NoError(t, data.Err())
	require.NoError(t, data.Close())
	return out.String()
}

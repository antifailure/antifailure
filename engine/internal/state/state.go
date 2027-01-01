// Package state is the engine's crash safe local store.
//
// Everything the engine needs to survive a crash lives here: the journal of
// external resources it created, a checkpoints table for resumable work,
// environment records, and golden reference counts. Nothing writes a masking
// checkpoint to it yet, so an interrupted masking run starts from the
// beginning. It is SQLite in write ahead logging mode under .antifailure, opened
// with a pure Go driver so that the shipped binary needs no C toolchain and
// keeps CGO_ENABLED=0.
//
// The store is deliberately boring. It holds references, never secrets, and
// never customer data. If the file is lost the worst case is that the leak
// detector has to reconcile against provider inventory instead of a ledger,
// which is exactly why the leak detector exists.
package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite" // pure Go driver, no cgo

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/privatefs"
)

// DirName is the per repository state directory.
const DirName = ".antifailure"

// FileName is the state database inside DirName.
const FileName = "state.db"

// DB is an open state store.
type DB struct {
	db   *sql.DB
	path string
	// closed makes Close idempotent without clearing db.
	//
	// Clearing the handle would be tidier, and it would also turn every later
	// call into a nil pointer panic. That matters here more than anywhere
	// else: the calls that race Close are the journal writes during teardown,
	// so a panic would crash the process in the middle of deleting resources,
	// which is exactly when a crash is most expensive. Keeping the closed
	// handle means database/sql returns sql.ErrConnDone and the caller reports
	// it.
	closed bool
}

// Migration is one schema step. Migrations are append only and never edited
// once released, so that a database written by an older binary opens under a
// newer one.
type Migration struct {
	Version int
	Name    string
	SQL     string
}

// migrations is the full schema history.
var migrations = []Migration{
	{
		Version: 1,
		Name:    "initial",
		SQL: `
CREATE TABLE environments (
    id           TEXT PRIMARY KEY,
    branch       TEXT NOT NULL,
    repo         TEXT NOT NULL DEFAULT '',
    status       TEXT NOT NULL,
    golden       TEXT NOT NULL DEFAULT '',
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL,
    expires_at   INTEGER,
    last_seen_at INTEGER,
    url          TEXT NOT NULL DEFAULT '',
    manifest_sha TEXT NOT NULL DEFAULT ''
) STRICT;

CREATE INDEX environments_branch ON environments(branch);
CREATE INDEX environments_status ON environments(status);

-- The journal. Every external resource is written here as an intent before it
-- is created, so that a crash at any instant leaves a record to compensate.
CREATE TABLE journal (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    env           TEXT NOT NULL DEFAULT '',
    provider      TEXT NOT NULL,
    kind          TEXT NOT NULL,
    idem_key      TEXT NOT NULL,
    external_id   TEXT NOT NULL DEFAULT '',
    state         TEXT NOT NULL,
    compensation  TEXT NOT NULL DEFAULT '{}',
    attempts      INTEGER NOT NULL DEFAULT 0,
    last_error    TEXT NOT NULL DEFAULT '',
    created_at    INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL
) STRICT;

-- One live record per idempotency key. A retry after a timeout finds the
-- existing intent instead of creating a duplicate resource.
CREATE UNIQUE INDEX journal_idem ON journal(provider, kind, idem_key)
    WHERE state != 'compensated';
CREATE INDEX journal_env ON journal(env);
CREATE INDEX journal_state ON journal(state);

-- Golden versions and the environments that reference them. Reference counts
-- are transactional with branch creation so that collection can never remove a
-- version an environment is about to branch from.
CREATE TABLE goldens (
    version     TEXT PRIMARY KEY,
    provider    TEXT NOT NULL,
    created_at  INTEGER NOT NULL,
    size_bytes  INTEGER NOT NULL DEFAULT 0,
    verified    INTEGER NOT NULL DEFAULT 0,
    attestation TEXT NOT NULL DEFAULT '',
    rules_sha   TEXT NOT NULL DEFAULT ''
) STRICT;

CREATE TABLE golden_refs (
    version TEXT NOT NULL,
    env     TEXT NOT NULL,
    PRIMARY KEY (version, env)
) STRICT;

-- Resumable work, for a run that records its progress as it goes. Nothing
-- writes a masking checkpoint here yet, so an interrupted masking run starts
-- again from the beginning.
CREATE TABLE checkpoints (
    scope      TEXT NOT NULL,
    key        TEXT NOT NULL,
    value      TEXT NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (scope, key)
) STRICT;

-- Small opaque values: the last golden refresh time, the detected schema
-- fingerprint, the installed version. Never secrets.
CREATE TABLE meta (
    key   TEXT PRIMARY KEY,
    value TEXT NOT NULL
) STRICT;
`,
	},
	{
		Version: 2,
		Name:    "env_leases",
		SQL: `
-- An extension somebody asked for on one environment's lifetime.
--
-- Separate from the expiry stamped on the resources because a container's
-- labels cannot be changed after it is created. An environment's stated
-- lifetime is therefore whatever its resources say unless a row here says
-- otherwise, and the reaper consults both.
--
-- ceiling_at is what stops this from being a way to live forever. It is set
-- once, from the environment's creation time plus runtime.max_ttl, and every
-- later extension is clamped to it. Stored rather than recomputed so that the
-- bound is enforced by the reaper as well as by the command that takes the
-- lease: an environment cannot buy unbounded life by being extended through a
-- build whose manifest says something more generous, or by a hand-edited row.
CREATE TABLE env_leases (
    env        TEXT PRIMARY KEY,
    expires_at INTEGER NOT NULL,
    ceiling_at INTEGER NOT NULL,
    reason     TEXT NOT NULL DEFAULT '',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL
) STRICT;
`,
	},
	{
		Version: 3,
		Name:    "mcp_runs",
		SQL: `
-- One rehearsal a model asked for through the MCP server.
--
-- Durable rather than in memory because the whole point of submitting a run
-- and polling it is that the two halves are separate calls, and a server that
-- forgot everything when it restarted would answer the second half with "no
-- such run" for work that really did happen. A run outlives the process that
-- started it.
--
-- inputs_sha is the hash of the canonical arguments, and it is what makes an
-- idempotency key safe. A retry carrying the same key and the same inputs is
-- the same request and gets the same run back; the same key with different
-- inputs is a caller reusing a key by mistake, and answering it with the old
-- run would report one experiment's verdict for a different experiment.
CREATE TABLE mcp_runs (
    id               TEXT PRIMARY KEY,
    caller           TEXT NOT NULL,
    project          TEXT NOT NULL,
    tool             TEXT NOT NULL,
    idem_key         TEXT NOT NULL DEFAULT '',
    inputs_sha       TEXT NOT NULL,
    status           TEXT NOT NULL,
    phase            TEXT NOT NULL DEFAULT '',
    verdict          TEXT NOT NULL DEFAULT '',
    native_verdict   TEXT NOT NULL DEFAULT '',
    result           TEXT NOT NULL DEFAULT '',
    error_code       TEXT NOT NULL DEFAULT '',
    error_detail     TEXT NOT NULL DEFAULT '',
    cancel_requested INTEGER NOT NULL DEFAULT 0,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
) STRICT;

-- The idempotency index. Scoped to the caller, the project and the tool as
-- well as the key, so that two callers choosing the same key, or one caller
-- reusing a key across two different tools, are not silently merged into one
-- run. Partial, because a run submitted without a key is not part of the
-- idempotency scheme and must not collide with every other keyless run.
CREATE UNIQUE INDEX mcp_runs_idem
    ON mcp_runs(caller, project, tool, idem_key) WHERE idem_key != '';
CREATE INDEX mcp_runs_status ON mcp_runs(status);
CREATE INDEX mcp_runs_project ON mcp_runs(project);
`,
	},
	{
		Version: 4,
		Name:    "mcp_runs_owner",
		SQL: `
-- Which process is running a run.
--
-- Two af mcp processes on one checkout share this table, and until this
-- column existed a process starting up settled every run recorded as in
-- flight as "the server stopped", including the ones another live process was
-- in the middle of. The owner is what lets startup tell an interrupted run
-- from a running one: it settles a run only when the process that owns it is
-- gone, by the same liveness rule the branch lock uses.
--
-- A row written before this column carries a zero owner. Nothing can be
-- running it, because every build that writes rows records itself here, so a
-- zero owner is settled as interrupted.
ALTER TABLE mcp_runs ADD COLUMN owner_pid INTEGER NOT NULL DEFAULT 0;
ALTER TABLE mcp_runs ADD COLUMN owner_host TEXT NOT NULL DEFAULT '';
`,
	},
}

// ignoreItself writes a .gitignore inside the state directory that ignores
// everything in it, the file included.
//
// af init adds the directory to the repository's .gitignore, and that only
// helps somebody who ran af init. A manifest written by hand or by an agent
// goes straight to af up, which made this directory and left it showing as
// untracked in git status beside the user's own changes, one `git add .` away
// from committing a journal that describes another machine's resources. A
// design partner found it exactly that way. A file inside the directory needs
// no edit to anything the user owns, and works however the directory came to
// exist. Best effort: failing to write it is no reason to refuse to start.
func ignoreItself(dir string) {
	path := filepath.Join(dir, ".gitignore")
	if _, err := os.Lstat(path); err == nil {
		return
	}
	_ = os.WriteFile(path, []byte("# Antifailure local state. Never committed.\n*\n"), 0o600) //nolint:gosec // af's own directory
}

// SchemaVersion is the version a new database is created at.
func SchemaVersion() int { return migrations[len(migrations)-1].Version }

// Open opens or creates the state database under dir.
//
// The directory is created with mode 0700 because it holds the journal and
// local handles. A database that fails its integrity check is backed up and
// rebuilt rather than refused, because refusing to start leaves the user with
// resources they cannot tear down. The rebuild is reported through the
// function WithRebuildNotice put on ctx.
//
// A store that came with the repository is refused with AF-RUN-056, before
// anything in it is read or changed.
func Open(ctx context.Context, dir string) (*DB, error) {
	if err := CheckOwn(ctx, dir); err != nil {
		return nil, err
	}
	if err := privatefs.MkdirAll(dir); err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFRUN010, "path", dir, "needed", "the state directory")
	}
	// The directory itself, every time, and not only when this call made it.
	// It is af's own directory, so narrowing one an older release left open is
	// this function's decision in a way it is not for a folder somebody else
	// owns. It is also the only thing that covers the database's -wal and
	// -shm files: SQLite makes and remakes them as it pleases, and on Windows a
	// file takes its access from its directory, so the journal sat beside a
	// private database readable by every user the folder allowed.
	if err := privatefs.Restrict(dir); err != nil {
		return nil, aferrors.Wrap(err, aferrors.AFRUN010, "path", dir, "needed", "the state directory, private")
	}
	ignoreItself(dir)
	path := filepath.Join(dir, FileName)

	db, err := open(ctx, path)
	if err == nil {
		return db, nil
	}
	var corrupt *CorruptError
	if !errors.As(err, &corrupt) {
		return nil, err
	}
	backup, rebuildErr := rebuild(path)
	// Reported as soon as the file has moved, before anything else can fail.
	// The next command finds a healthy database, so this is the only moment
	// anybody can be told.
	if notice, ok := ctx.Value(rebuildNoticeKey{}).(func(path, backup string)); ok && backup != "" {
		notice(path, backup)
	}
	if rebuildErr != nil {
		return nil, rebuildErr
	}
	return open(ctx, path)
}

type rebuildNoticeKey struct{}

// WithRebuildNotice returns a context under which Open calls notice each time
// it moves a corrupt database aside, with the database's path and the path the
// old file was moved to.
//
// It travels on the context because the database is opened in several places,
// some of which must not fail and return no error. The command line sets it
// once, and every command is covered.
func WithRebuildNotice(ctx context.Context, notice func(path, backup string)) context.Context {
	return context.WithValue(ctx, rebuildNoticeKey{}, notice)
}

// CorruptError reports that the state database failed its integrity check.
type CorruptError struct {
	Path   string
	Detail string
}

// corruptionMarkers are the messages SQLite produces for a file that is not a
// usable database. Matching on the text is unpleasant, and the alternative,
// importing the driver's error type, would leak the driver choice into this
// package's interface for no gain.
var corruptionMarkers = []string{
	"file is not a database",
	"database disk image is malformed",
	"file is encrypted or is not a database",
	"database corruption",
	"malformed database schema",
}

func isCorruption(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	for _, m := range corruptionMarkers {
		if strings.Contains(msg, m) {
			return true
		}
	}
	return false
}

func (e *CorruptError) Error() string {
	return fmt.Sprintf("state: %s failed its integrity check: %s", e.Path, e.Detail)
}

func open(ctx context.Context, path string) (*DB, error) {
	// _txlock=immediate takes the write lock at BEGIN rather than on the first
	// write, which turns SQLITE_BUSY under concurrency into a clean wait
	// instead of a mid transaction failure.
	dsn := "file:" + uriPath(path) + "?_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)" +
		"&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(ON)&_txlock=immediate"
	sqldb, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("state: open %s: %w", path, err)
	}
	// SQLite tolerates one writer. Bounding the pool keeps contention inside
	// the driver's busy timeout rather than surfacing as random failures.
	sqldb.SetMaxOpenConns(1)
	sqldb.SetMaxIdleConns(1)
	sqldb.SetConnMaxLifetime(0)

	if err := sqldb.PingContext(ctx); err != nil {
		_ = sqldb.Close()
		// Corruption surfaces here as often as it does at the integrity check:
		// a file that is not a database at all fails on the first read, before
		// any pragma runs. Classifying it as corruption is what lets Open
		// rebuild rather than refuse, which matters because refusing leaves the
		// user holding resources they can no longer tear down.
		if isCorruption(err) {
			return nil, &CorruptError{Path: path, Detail: err.Error()}
		}
		return nil, fmt.Errorf("state: connect %s: %w", path, err)
	}

	var check string
	if err := sqldb.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&check); err != nil {
		_ = sqldb.Close()
		return nil, &CorruptError{Path: path, Detail: err.Error()}
	}
	if check != "ok" {
		_ = sqldb.Close()
		return nil, &CorruptError{Path: path, Detail: check}
	}

	db := &DB{db: sqldb, path: path}
	if err := db.migrate(ctx); err != nil {
		_ = sqldb.Close()
		if isCorruption(err) {
			return nil, &CorruptError{Path: path, Detail: err.Error()}
		}
		return nil, err
	}
	// Restrict permissions after creation; the file holds the journal, and so
	// do its sidecars. On Unix SQLite gives a new -wal the database's own
	// mode, which was the umask's until this line, so the first ones are
	// narrowed here too.
	for _, f := range []string{path, path + "-wal", path + "-shm"} {
		if err := privatefs.Restrict(f); err != nil && !os.IsNotExist(err) {
			_ = sqldb.Close()
			return nil, fmt.Errorf("state: secure %s: %w", f, err)
		}
	}
	return db, nil
}

// uriPath writes a file path the way SQLite reads one after "file:".
//
// SQLite is handed the whole name as a URI, and in a URI three characters of
// an ordinary path are syntax: a number sign ends the name, a question mark
// starts the options, and a percent sign followed by two hex digits is one
// escaped byte. A checkout under a folder called c# therefore kept its journal
// in a file called c beside that folder, shared with every other checkout
// under it and never narrowed to its owner, and one under my%20repo could not
// open its state at all. A folder name could also spell ../ in escapes and
// have the database created outside the repository that holds it. Escaping
// exactly those three is what makes the name SQLite opens the name this
// package reports and secures.
func uriPath(path string) string {
	return uriSyntax.Replace(path)
}

// The percent sign is first in the list only for the reader: a Replacer makes
// one pass over the input, so an escape it writes is never escaped again.
var uriSyntax = strings.NewReplacer("%", "%25", "?", "%3f", "#", "%23")

// rebuild moves a corrupt database aside and returns the backup path. The path
// is returned even beside an error once the file has moved, and is empty when
// there was no file left to move.
func rebuild(path string) (string, error) {
	backup := path + ".corrupt." + time.Now().UTC().Format("20060102T150405Z")
	if err := os.Rename(path, backup); os.IsNotExist(err) {
		backup = ""
	} else if err != nil {
		return "", fmt.Errorf("state: move the corrupt database aside: %w", err)
	}
	// The write ahead log and shared memory files belong to the old database.
	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.Remove(path + suffix); err != nil && !os.IsNotExist(err) {
			return backup, fmt.Errorf("state: remove %s: %w", path+suffix, err)
		}
	}
	return backup, nil
}

func (d *DB) migrate(ctx context.Context) error {
	if _, err := d.db.ExecContext(ctx, `
CREATE TABLE IF NOT EXISTS schema_migrations (
    version    INTEGER PRIMARY KEY,
    name       TEXT NOT NULL,
    applied_at INTEGER NOT NULL
) STRICT;`); err != nil {
		return fmt.Errorf("state: create the migration table: %w", err)
	}

	var current int
	if err := d.db.QueryRowContext(ctx,
		"SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&current); err != nil {
		return fmt.Errorf("state: read the schema version: %w", err)
	}
	if current > SchemaVersion() {
		return fmt.Errorf(
			"state: %s was written by a newer version of Antifailure (schema %d, this build understands %d)",
			d.path, current, SchemaVersion())
	}

	for _, m := range migrations {
		if m.Version <= current {
			continue
		}
		// Each migration is one transaction, so a failure leaves the schema at
		// the previous version rather than half applied.
		tx, err := d.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("state: begin migration %d: %w", m.Version, err)
		}
		if _, err := tx.ExecContext(ctx, m.SQL); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("state: apply migration %d (%s): %w", m.Version, m.Name, err)
		}
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, ?)",
			m.Version, m.Name, time.Now().UTC().UnixMilli()); err != nil {
			_ = tx.Rollback()
			return fmt.Errorf("state: record migration %d: %w", m.Version, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("state: commit migration %d: %w", m.Version, err)
		}
	}
	return nil
}

// Version reports the applied schema version.
func (d *DB) Version(ctx context.Context) (int, error) {
	var v int
	err := d.db.QueryRowContext(ctx, "SELECT COALESCE(MAX(version), 0) FROM schema_migrations").Scan(&v)
	if err != nil {
		return 0, fmt.Errorf("state: read the schema version: %w", err)
	}
	return v, nil
}

// Path returns the database file path.
func (d *DB) Path() string { return d.path }

// SQL exposes the underlying handle to packages in this module that own their
// own tables, such as journal. It is not part of any public interface.
func (d *DB) SQL() *sql.DB { return d.db }

// Close closes the database. It is idempotent, and calls made after it return
// an error rather than panicking; see the closed field.
func (d *DB) Close() error {
	if d.db == nil || d.closed {
		return nil
	}
	d.closed = true
	if err := d.db.Close(); err != nil {
		return fmt.Errorf("state: close %s: %w", d.path, err)
	}
	return nil
}

// Closed reports whether Close has been called.
func (d *DB) Closed() bool { return d.closed }

// Tx runs fn inside a transaction, committing on success and rolling back on
// any error or panic.
func (d *DB) Tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := d.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("state: begin: %w", err)
	}
	defer func() {
		if r := recover(); r != nil {
			_ = tx.Rollback()
			panic(r)
		}
	}()
	if err := fn(tx); err != nil {
		if rbErr := tx.Rollback(); rbErr != nil && !errors.Is(rbErr, sql.ErrTxDone) {
			// Both wrapped. A caller asking errors.Is about the original
			// failure has to get an answer even when the rollback also
			// failed, and it is the original that says what went wrong.
			return fmt.Errorf("state: rollback after %w: %w", err, rbErr)
		}
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("state: commit: %w", err)
	}
	return nil
}

// SetMeta stores a small opaque value. Never a secret.
func (d *DB) SetMeta(ctx context.Context, key, value string) error {
	_, err := d.db.ExecContext(ctx,
		"INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value",
		key, value)
	if err != nil {
		return fmt.Errorf("state: set meta %s: %w", key, err)
	}
	return nil
}

// SetMetaOnce stores value under a key that has none, and returns what is stored. Of
// several callers at the same moment the first one's value is kept, and all of them get it.
func (d *DB) SetMetaOnce(ctx context.Context, key, value string) (string, error) {
	if _, err := d.db.ExecContext(ctx,
		"INSERT INTO meta (key, value) VALUES (?, ?) ON CONFLICT(key) DO NOTHING", key, value); err != nil {
		return "", fmt.Errorf("state: set meta %s: %w", key, err)
	}
	return d.Meta(ctx, key)
}

// Meta reads a value stored by SetMeta. A missing key returns the empty string
// and no error, because absent and empty mean the same thing for these values.
func (d *DB) Meta(ctx context.Context, key string) (string, error) {
	var v string
	err := d.db.QueryRowContext(ctx, "SELECT value FROM meta WHERE key = ?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("state: get meta %s: %w", key, err)
	}
	return v, nil
}

// SetCheckpoint records resumable progress for a scope, for example a masking
// run's position in a table.
func (d *DB) SetCheckpoint(ctx context.Context, scope, key, value string, now time.Time) error {
	_, err := d.db.ExecContext(ctx, `
INSERT INTO checkpoints (scope, key, value, updated_at) VALUES (?, ?, ?, ?)
ON CONFLICT(scope, key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
		scope, key, value, now.UTC().UnixMilli())
	if err != nil {
		return fmt.Errorf("state: set checkpoint %s/%s: %w", scope, key, err)
	}
	return nil
}

// Checkpoint reads a checkpoint. The boolean reports whether one existed.
func (d *DB) Checkpoint(ctx context.Context, scope, key string) (string, bool, error) {
	var v string
	err := d.db.QueryRowContext(ctx,
		"SELECT value FROM checkpoints WHERE scope = ? AND key = ?", scope, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("state: get checkpoint %s/%s: %w", scope, key, err)
	}
	return v, true, nil
}

// ClearCheckpoints removes every checkpoint in a scope, which a completed run
// does so that the next run starts clean.
func (d *DB) ClearCheckpoints(ctx context.Context, scope string) error {
	if _, err := d.db.ExecContext(ctx, "DELETE FROM checkpoints WHERE scope = ?", scope); err != nil {
		return fmt.Errorf("state: clear checkpoints %s: %w", scope, err)
	}
	return nil
}

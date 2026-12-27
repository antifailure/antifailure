// Package pgcopy holds the Postgres operations every database provider needs.
//
// It exists because there was nearly a second copy of them. A provider has to
// wait for a database to answer, run a seed script, and copy a source database
// into a candidate, and the last of those is the most consequential operation
// in the product: the wire format, the ordering of dependent objects, extension
// handling, and large objects are all things a reimplementation gets subtly
// wrong. One implementation, used by every provider, is the only version of
// this worth having.
package pgcopy

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib" // registers the pgx driver

	"github.com/antifailure/antifailure/engine/internal/phasetime"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// Sleeper is the clock's sleep, injected so that waiting is not real time in a
// test.
type Sleeper func(ctx context.Context, d time.Duration) error

// pingWith runs one query using the given connection policy.
// A query rather than a ping, because Postgres accepts a connection before it
// will answer during recovery, and a database that connects but cannot read is
// not ready for what a caller is about to do with it.
// The connector already retries, and WaitReady is itself a retry loop, so we do
// not wrap in RetryRead here.
func pingWith(ctx context.Context, conn secrets.Value, p ConnectPolicy) error {
	db, err := OpenDBWith(conn, p)
	if err != nil {
		return fmt.Errorf("pgcopy: open a connection: %w", err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)

	var one int
	return db.QueryRowContext(ctx, "SELECT 1").Scan(&one)
}

// Ping runs one query using the default connection policy.
//
// A query rather than a ping, because Postgres accepts a connection before it
// will answer during recovery, and a database that connects but cannot read is
// not ready for what a caller is about to do with it.
func Ping(ctx context.Context, conn secrets.Value) error {
	return pingWith(ctx, conn, DefaultConnectPolicy())
}

// WaitReady polls until the database answers a query, or the deadline passes.
// It returns the last error seen, so the caller can wrap it in whichever coded
// error suits its own transport.
//
// Each attempt k uses a per-address timeout of DefaultConnectPolicy().TimeoutFor(k)
// and a context of 4x that timeout to allow for multiple resolved addresses plus
// the query. WaitReady itself is the retry loop, so the connection policy uses
// Attempts=1 and relies on WaitReady's own loop for retries.
func WaitReady(ctx context.Context, conn secrets.Value, timeout time.Duration, now func() time.Time, sleep Sleeper) error {
	deadline := now().Add(timeout)
	var last error
	attempt := 0
	for now().Before(deadline) {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		attempt++
		perAddr := DefaultConnectPolicy().TimeoutFor(attempt)
		attemptCtx, cancel := context.WithTimeout(ctx, 4*perAddr)
		err := pingWith(attemptCtx, conn, ConnectPolicy{Attempts: 1, PerAddress: perAddr, MaxPerAddress: perAddr})
		cancel()
		if err == nil {
			return nil
		}
		last = err
		if err := sleep(ctx, 250*time.Millisecond); err != nil {
			return err
		}
	}
	if last == nil {
		last = fmt.Errorf("pgcopy: the database did not answer within %s", timeout)
	}
	return last
}

// Exec runs a script. An empty script is not an error, because a provider with
// no seed configured is a normal configuration and not a broken one.
// It uses a single connection to avoid retries on write operations, which could
// cause duplicate execution of statements.
func Exec(ctx context.Context, conn secrets.Value, script string) error {
	if strings.TrimSpace(script) == "" {
		return nil
	}
	db, err := OpenDB(conn)
	if err != nil {
		return fmt.Errorf("pgcopy: open a connection: %w", err)
	}
	defer func() { _ = db.Close() }()

	// Use a single connection to prevent retries on write operations.
	// db.ExecContext retries on connection failure, which is unsafe for writes.
	singleConn, err := db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("pgcopy: get a single connection: %w", err)
	}
	defer func() { _ = singleConn.Close() }()

	if _, err := singleConn.ExecContext(ctx, script); err != nil {
		return fmt.Errorf("pgcopy: run the script: %w", err)
	}
	return nil
}

// CopyOptions narrows what a copy moves, for a target that is not a blank
// database.
//
// The zero value is the whole database into an empty one, which is what a
// container or a fresh branch of a project's own storage is. A managed platform
// is the case this exists for: it owns schemas and cluster wide objects in the
// source AND in the target, so copying everything fails on the first object
// that is already there.
type CopyOptions struct {
	// ExcludeSchemas are left out of the dump entirely, for schemas the target
	// already has and the platform owns.
	ExcludeSchemas []string
	// ExcludeArchiveKinds drops entries from the archive by their table of
	// contents description, such as "EVENT TRIGGER". It exists because some
	// objects have no pg_dump flag and cannot be restored into a target that
	// already has them: recreating one fails on ownership rather than on
	// existence, which no restore flag suppresses.
	//
	// Naming any kind changes how the copy runs. The archive has to exist as a
	// file before its contents can be listed, so a filtered copy is dump then
	// restore rather than dump piped into restore.
	ExcludeArchiveKinds []string
	// SchemaOnly copies the structure and none of the rows.
	//
	// It is what subsetting needs: the tables, the keys, the sequences, the
	// indexes and the constraints have to be there before a slice of the rows
	// can be loaded into them, and copying the rows as well would be copying
	// the thing the subset exists to avoid copying.
	SchemaOnly bool
	// Prefetched is an archive already dumped from the source with these same
	// options by DumpArchive. When it is set the copy restores it instead of
	// dumping again, and it is restored as many times as the caller repeats the
	// copy. CopyWith never closes it: the owner of the archive does.
	Prefetched *Archive
}

// Copy copies a source database into a target.
//
// It shells out to pg_dump and pg_restore rather than reimplementing them, for
// the reason in the package comment.
func Copy(ctx context.Context, source, target secrets.Value) error {
	return CopyWith(ctx, source, target, CopyOptions{})
}

// CopySchema copies a source database's structure and none of its rows.
//
// It is here rather than in the subsetting package for the reason in the
// package comment. The flags are the ones Copy uses and they were each chosen
// for a reason; a second invocation elsewhere would be a second place for one
// of them to be forgotten.
func CopySchema(ctx context.Context, source, target secrets.Value) error {
	return CopyWith(ctx, source, target, CopyOptions{SchemaOnly: true})
}

// pg_dump refuses outright to dump a server newer than itself: "aborting
// because of server version mismatch". That is not a nicety, it is a hard
// refusal, and it is the single most likely way the golden refresh fails on a
// machine that is otherwise set up correctly. Postgres 17 is three years old
// and Debian, Ubuntu and the GitHub runners still ship a 16 client by default,
// so "install the Postgres client tools" is advice that produces exactly this.
//
// Two things follow, and both are here rather than left to the operator.
// Distributions install every major version side by side under a predictable
// path and put only ONE of them on PATH, so the tool that can do the job is
// very often already on the machine and merely not first. And when it truly is
// not there, the error has to name the version needed and the package that
// carries it, because the message Postgres gives names neither.

// ServerMajor asks a database what major version it is, and answers zero when
// it could not ask.
//
// Exported for the one caller outside this package that needs the same
// question for a different reason: the docker provider lets a manifest name
// its own image, and an image decides its own Postgres version while the
// manifest declares one, so the two have to be compared against the running
// server rather than against a tag. Zero means "could not ask", never
// "version zero", and a caller must not read it as a mismatch.
func ServerMajor(ctx context.Context, conn secrets.Value) int {
	return serverMajor(ctx, conn)
}

// serverMajor asks a database what version it is, so the right client can be
// chosen before anything is spawned. A failure here is not fatal: it falls back
// to whatever is on PATH, which is the behaviour this had before.
func serverMajor(ctx context.Context, conn secrets.Value) int {
	var num int
	err := RetryRead(ctx, DefaultConnectPolicy(), func(ctx context.Context) error {
		db, err := OpenDB(conn)
		if err != nil {
			return fmt.Errorf("pgcopy: open a connection: %w", err)
		}
		defer func() { _ = db.Close() }()
		return db.QueryRowContext(ctx, "SHOW server_version_num").Scan(&num)
	})
	if err != nil {
		return 0
	}
	// 170011 is 17.11. Versions before 10 encoded the minor in the middle
	// digits, and none of those are supported here, so the division is safe.
	return num / 10000
}

// searchDirs are where distributions put the versions that are not on PATH.
// Debian and Ubuntu use the first, Homebrew the other two.
var searchDirs = []string{
	"/usr/lib/postgresql/*/bin",
	"/opt/homebrew/opt/postgresql@*/bin",
	"/usr/local/opt/postgresql@*/bin",
}

// toolFor finds a pg_dump or pg_restore new enough for the server.
//
// It returns the newest one it can find, and whether that one is new enough,
// so the caller can produce a message about the actual gap rather than a
// generic one.
// toolCandidate is one install of pg_dump or pg_restore this machine has.
type toolCandidate struct {
	path  string
	major int
}

// toolsFound is every install of name this machine has, in no order.
//
// Split out of toolFor so that a caller which wants the CEILING rather than a
// match can have it. toolFor answers "the oldest that is still new enough",
// which is the right question when a server version is known and the wrong one
// when nothing has connected yet: with no bar to clear, the oldest install is
// exactly the wrong answer.
func toolsFound(name string) ([]toolCandidate, error) {
	var found []toolCandidate
	if p, lookErr := exec.LookPath(name); lookErr == nil {
		found = append(found, toolCandidate{p, toolMajor(p)})
	}
	for _, pattern := range append(searchDirs, platformSearchDirs()...) {
		matches, _ := filepath.Glob(filepath.Join(pattern, name+exeSuffix))
		for _, m := range matches {
			found = append(found, toolCandidate{m, toolMajor(m)})
		}
	}
	if len(found) == 0 {
		return nil, fmt.Errorf(
			"pgcopy: %s is not on the path and is not installed anywhere this looked. "+
				"It is what copies a source database. Install the Postgres client tools, "+
				"or configure a seed command instead of a source", name)
	}
	return found, nil
}

// newest is the highest major among the candidates, which is the highest
// server version they can read.
func newest(found []toolCandidate) toolCandidate {
	best := found[0]
	for _, c := range found[1:] {
		if c.major > best.major {
			best = c
		}
	}
	return best
}

func toolFor(name string, wantMajor int) (path string, haveMajor int, err error) {
	found, err := toolsFound(name)
	if err != nil {
		return "", 0, err
	}
	chosen := bestFor(found, wantMajor)
	return chosen.path, chosen.major, nil
}

// bestFor picks the oldest candidate that is still new enough for the server,
// so a machine with several installed uses the one that matches rather than
// the newest for its own sake. With nothing new enough it returns the newest,
// which is what makes the refusal name the actual gap.
//
// Pure, and separate from the search, because it and [newest] answer different
// questions and the wrong one of the two reads as correct. bestFor with no bar
// to clear returns the OLDEST install on the machine, which as an answer to
// "what could this machine read" is exactly backwards.
func bestFor(found []toolCandidate, wantMajor int) toolCandidate {
	chosen := newest(found)
	for _, c := range found {
		if c.major >= wantMajor && (chosen.major < wantMajor || c.major < chosen.major) {
			chosen = c
		}
	}
	return chosen
}

// toolMajor asks a binary its version. Zero when it will not say, which sorts
// it below everything that will.
func toolMajor(path string) int {
	out, err := exec.Command(path, "--version").Output()
	if err != nil {
		return 0
	}
	// "pg_dump (PostgreSQL) 17.2" and "pg_restore (PostgreSQL) 16.15 (Ubuntu ...)".
	fields := strings.Fields(string(out))
	for i := len(fields) - 1; i >= 0; i-- {
		major, _, _ := strings.Cut(fields[i], ".")
		if n, convErr := strconv.Atoi(major); convErr == nil && n >= 8 {
			return n
		}
	}
	return 0
}

// tooOld renders the refusal Postgres gives with the parts it leaves out: what
// is needed, what is here, and the package that closes the gap.
func tooOld(name string, have, want int) error {
	return fmt.Errorf(
		"pgcopy: the source database is Postgres %d and the newest %s on this machine is %d. "+
			"pg_dump refuses to read a server newer than itself, so this cannot be worked around. "+
			"Install the matching client tools: on Debian or Ubuntu, "+
			"apt-get install postgresql-client-%d; on macOS, brew install libpq or postgresql@%d; "+
			"on Windows, winget install --id PostgreSQL.PostgreSQL.%d -e",
		want, name, have, want, want, want)
}

// CopyWith copies a source database into a target, narrowed by opts.
//
// The subprocess environment is constructed explicitly rather than inherited,
// so that the workstation's own credentials cannot reach the child, and each
// connection string reaches its child with the password in that environment and
// the rest on the command line (toolCommand), with PGCONNECT_TIMEOUT set so
// that an unreachable source fails rather than hangs.
func CopyWith(ctx context.Context, source, target secrets.Value, opts CopyOptions) error {
	// The roles the source's policies and grants name have to exist in the
	// target before the restore runs, or every CREATE POLICY in the dump fails,
	// and before the first migration runs against a branch, or the first GRANT
	// in it fails.
	//
	// This is the other half of keeping row level security. The dump preserves
	// policies on purpose, because a schema that depends on them restores into
	// a database where every query returns nothing without them. But a policy
	// says `TO some_role`, pg_dump does not carry roles (they are cluster-wide
	// objects, not database ones), and `--no-owner --no-privileges` correctly
	// drops ownership and grants without touching the role a policy names. So
	// the restore reached `CREATE POLICY ... TO "antifailure_app"` and stopped
	// with `role "antifailure_app" does not exist`, and a database using the
	// pattern this product recommends could not be copied at all.
	//
	// Grants are the same failure one step later. The dump drops them, so the
	// restore never mentions a role that is only granted to, and the copy
	// succeeds. The migration ledger travelled with it, so the migration that
	// created the role is recorded as applied, and a later migration that
	// grants to the role fails in every branch with the same "does not exist".
	// That is how this repository's own twin stopped coming up: a role that no
	// policy names on purpose, because it exists to bypass them.
	//
	// It sits here rather than in either path because both restore, and a
	// requirement that holds for one holds for the other.
	names, err := ensureRoles(ctx, source, target, opts.ExcludeSchemas)
	if err != nil {
		return err
	}

	if len(opts.ExcludeArchiveKinds) > 0 || opts.Prefetched != nil {
		err = copyThroughArchive(ctx, source, target, opts)
	} else {
		err = copyThroughPipe(ctx, source, target, opts)
	}
	if err != nil {
		return err
	}

	// The roles are in the target and so are the objects. What is not is any
	// privilege the one held on the other: the dump was taken with
	// --no-privileges, so every table, sequence, function, type and schema
	// arrived owned by whoever ran the restore and with an empty ACL. A role
	// the source granted DELETE on sessions to exists in the copy and cannot
	// delete from sessions, and a role the source granted nothing to is
	// entered from a superuser connection that owns everything. The copy ran
	// the application with a different privilege shape than production in
	// both directions. See ensureGrants for what travels and what does not.
	if err := ensureGrants(ctx, source, target, names, opts.ExcludeSchemas); err != nil {
		return err
	}

	// A restore loads rows and leaves the planner with no statistics at all.
	// Anything that reads the copy afterwards, including the masking run's own
	// chunked updates, plans against a database that looks empty.
	//
	// A schema-only copy has no rows to describe, so there is nothing for a
	// pass over it to learn.
	if opts.SchemaOnly {
		return nil
	}
	return phasetime.Stage(ctx, "analyze", func() error {
		return analyzeTables(ctx, target)
	})
}

func copyThroughPipe(ctx context.Context, source, target secrets.Value, opts CopyOptions) error {
	want := serverMajor(ctx, source)
	dumpPath, dumpMajor, err := toolFor("pg_dump", want)
	if err != nil {
		return err
	}
	if want > 0 && dumpMajor < want {
		return tooOld("pg_dump", dumpMajor, want)
	}
	restorePath, _, err := toolFor("pg_restore", want)
	if err != nil {
		return err
	}

	dump := toolCommand(ctx, dumpPath, source, dumpArgs(opts)...)
	restore := toolCommand(ctx, restorePath, target, restoreArgs()...)

	// runPipeline waits for both sides of the pipe and reports whichever
	// fails first. Waiting for the dump first hangs when pg_restore exits
	// early, because the parent keeps the read end of the dump's stdout pipe
	// open and pg_dump blocks in write() forever with nobody reading it.
	return phasetime.Stage(ctx, "dump-restore", func() error {
		return runPipeline(ctx, source, dump, restore)
	})
}

// dumpArgs builds pg_dump's flags, which are the same however the copy is
// wired up.
func dumpArgs(opts CopyOptions) []string {
	args := []string{
		"--format=custom",
		"--no-owner", "--no-privileges", "--no-acl",
		// Row level security policies are preserved rather than dropped,
		// because a Supabase schema depends on them and restoring without them
		// produces a database where every query returns nothing.
		"--quote-all-identifiers",
		// A subscription holds the connection string of the server it follows,
		// password included, and once enabled it fetches that server's rows into
		// the copy, where nothing masks them.
		"--no-subscriptions",
	}
	if opts.SchemaOnly {
		args = append(args, "--schema-only")
	}
	if len(opts.ExcludeSchemas) > 0 {
		// Publications and subscriptions are cluster wide rather than owned by
		// a schema, so excluding a platform's schemas does not exclude the
		// publication it created, and a restore fails on one the target already
		// has. This follows ExcludeSchemas rather than being its own option
		// because the two are the same case: a target the platform has already
		// furnished. A database with no platform behind it has neither, so
		// nothing is lost by the pairing.
		args = append(args, "--no-publications")
	}
	for _, schema := range opts.ExcludeSchemas {
		args = append(args, "--exclude-schema="+schema)
	}
	return args
}

// restoreArgs builds pg_restore's flags.
func restoreArgs() []string {
	return []string{
		"--no-owner", "--no-privileges",
		// A restore that stops at the first error leaves a half loaded
		// database that looks complete. Exiting on error is what makes a
		// failed refresh fail rather than publish something partial. It is not
		// a nicety: a foreign key that could not be validated is reported and
		// skipped by default, so without this a copy can land the rows and
		// silently omit the constraint.
		"--exit-on-error",
	}
}

// numCPU is the machine's CPU count, a variable rather than a direct call so a
// test can pretend this machine has any number of them.
var numCPU = runtime.NumCPU

// restoreJobs is how many concurrent jobs pg_restore uses for an archive
// restore. pg_restore parallelizes index and constraint creation, which
// dominates restoring the 63 tables a golden holds, so more than four jobs is
// contention rather than speed. It never returns less than 1. The jobs flag is
// for archive restores only: the pipe path runs pg_restore without it, and
// single transaction mode is incompatible with the jobs flag so neither is used
// there.
func restoreJobs() int {
	n := numCPU()
	if n < 1 {
		n = 1
	}
	if n > 4 {
		n = 4
	}
	return n
}

// copyThroughArchive dumps to a file, filters the archive's table of contents,
// and restores what is left. A prefetched archive is restored as it is.
//
// Slower than the pipe by one write of the dump to local disk, and the only way
// to leave out an object kind pg_dump has no flag for. The restore runs several
// jobs to recover some of that gap.
func copyThroughArchive(ctx context.Context, source, target secrets.Value, opts CopyOptions) error {
	if opts.Prefetched != nil {
		return RestoreArchive(ctx, source, target, opts.Prefetched, opts)
	}
	a, err := DumpArchive(ctx, source, opts)
	if err != nil {
		return err
	}
	// The archive holds the source's data, so it is removed whatever happens,
	// including when the restore fails and the caller is about to report why.
	defer func() { _ = a.Close() }()
	return RestoreArchive(ctx, source, target, a, opts)
}

// Archive is a dump of a source database, held in a private temporary
// directory until Close removes it.
type Archive struct {
	// Path is the dump file, in the custom format pg_restore reads.
	Path string

	dir         string
	restorePath string

	mu     sync.Mutex
	closed bool
}

// Close removes the archive's directory. It is safe to call more than once and
// from more than one goroutine: only the first call removes anything.
func (a *Archive) Close() error {
	if a == nil {
		return nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return nil
	}
	a.closed = true
	return os.RemoveAll(a.dir)
}

func (a *Archive) isClosed() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.closed
}

// DumpArchive dumps source into a new archive with the same pg_dump flags a
// copy through the archive uses, under the dump stage of ctx's recorder. The
// caller owns the result and must Close it. A failed dump leaves nothing behind.
//
// It is split from RestoreArchive so that a caller can start the dump early,
// while the target is still being made ready, and restore it later.
func DumpArchive(ctx context.Context, source secrets.Value, opts CopyOptions) (*Archive, error) {
	want := serverMajor(ctx, source)
	dumpPath, dumpMajor, err := toolFor("pg_dump", want)
	if err != nil {
		return nil, err
	}
	if want > 0 && dumpMajor < want {
		return nil, tooOld("pg_dump", dumpMajor, want)
	}
	restorePath, _, err := toolFor("pg_restore", want)
	if err != nil {
		return nil, err
	}

	dir, err := os.MkdirTemp("", "af-pgcopy-")
	if err != nil {
		return nil, fmt.Errorf("pgcopy: make a working directory: %w", err)
	}
	a := &Archive{Path: filepath.Join(dir, "source.dump"), dir: dir, restorePath: restorePath}

	dump := toolCommand(ctx, dumpPath, source, append(dumpArgs(opts), "--file="+a.Path)...)
	var dumpErr strings.Builder
	dump.Stderr = &dumpErr
	if err := phasetime.Stage(ctx, "dump", dump.Run); err != nil {
		_ = a.Close()
		return nil, transcriptError(ctx, source, "pg_dump", dumpErr.String())
	}
	return a, nil
}

// RestoreArchive reads an archive's table of contents, removes the entries
// opts excludes, and restores what is left into target, as one restore stage.
// It does not consume the archive: restoring it again is allowed, which is what
// a retried stage does. source is only used to scrub error transcripts.
func RestoreArchive(ctx context.Context, source, target secrets.Value, a *Archive, opts CopyOptions) error {
	if a == nil {
		return fmt.Errorf("pgcopy: restore: there is no archive to restore")
	}
	if a.isClosed() {
		return fmt.Errorf("pgcopy: restore: the archive was closed before it was restored")
	}
	// The table of contents read, the filter and the restore, as one stage.
	return phasetime.Stage(ctx, "restore", func() error {
		list := exec.CommandContext(ctx, a.restorePath, "--list", a.Path)
		var listing, listErr strings.Builder
		list.Stdout = &listing
		list.Stderr = &listErr
		if err := list.Run(); err != nil {
			return fmt.Errorf("pgcopy: read the archive's table of contents: %s", Tail(listErr.String()))
		}

		toc := filepath.Join(a.dir, "restore.toc")
		if err := os.WriteFile(toc, []byte(filterTOC(listing.String(), opts.ExcludeArchiveKinds)), 0o600); err != nil {
			return fmt.Errorf("pgcopy: write the filtered table of contents: %w", err)
		}

		restore := toolCommand(ctx, a.restorePath, target,
			append(restoreArgs(),
				"--jobs="+strconv.Itoa(restoreJobs()),
				"--use-list="+toc)...)
		// The archive is the one argument that is not an option, so it stays
		// last, after the database.
		restore.Args = append(restore.Args, a.Path)
		var restoreErr strings.Builder
		restore.Stderr = &restoreErr
		if err := restore.Run(); err != nil {
			return transcriptError(ctx, source, "pg_restore", scrub(restoreErr.String()))
		}
		return nil
	})
}

// tocEntry matches the identifying prefix of a table of contents line, which is
// a dump identifier, a catalog pair, and then the description.
//
// Parsed rather than searched, because a description is matched by position:
// looking for "EVENT TRIGGER" anywhere in the line would also match a table
// whose owner or name contained it, and dropping a table from a restore because
// of its name would be a data loss bug with no error message.
var tocEntry = regexp.MustCompile(`^[0-9]+; [0-9]+ [0-9]+ (.+)$`)

// filterTOC removes entries whose description begins with one of the kinds.
func filterTOC(listing string, kinds []string) string {
	var out strings.Builder
	for _, line := range strings.Split(listing, "\n") {
		if dropped(line, kinds) {
			continue
		}
		out.WriteString(line)
		out.WriteString("\n")
	}
	return out.String()
}

func dropped(line string, kinds []string) bool {
	m := tocEntry.FindStringSubmatch(strings.TrimSpace(line))
	if m == nil {
		return false
	}
	for _, kind := range kinds {
		if strings.HasPrefix(m[1], kind+" ") {
			return true
		}
	}
	return false
}

// CopyTableData copies the ROWS of named tables into a target that already has
// them.
//
// It exists for tables a platform owns and a copy therefore cannot create, but
// whose contents an application's own foreign keys point at. The tables are
// named schema qualified. One that does not exist in the source is skipped: a
// source that is a plain Postgres database rather than a managed one
// legitimately has none of them.
//
// The skipping is done here and not left to pg_dump, because pg_dump does not
// do it. `--table=auth.users` against a database with no auth schema exits 1
// with "no matching tables were found" and writes a zero byte file, so the
// restore then fails with "input file is too short" and the real reason is two
// errors back. Asking the source what it has is one round trip and turns that
// into nothing happening, which is the correct outcome.
func CopyTableData(ctx context.Context, source, target secrets.Value, tables []string) error {
	if len(tables) == 0 {
		return nil
	}
	tables, err := tablesThatExist(ctx, source, tables)
	if err != nil {
		return err
	}
	if len(tables) == 0 {
		return nil
	}
	want := serverMajor(ctx, source)
	dumpPath, dumpMajor, err := toolFor("pg_dump", want)
	if err != nil {
		return err
	}
	if want > 0 && dumpMajor < want {
		return tooOld("pg_dump", dumpMajor, want)
	}
	restorePath, _, err := toolFor("pg_restore", want)
	if err != nil {
		return err
	}

	args := []string{"--format=custom", "--data-only", "--quote-all-identifiers"}
	for _, t := range tables {
		args = append(args, "--table="+t)
	}
	dump := toolCommand(ctx, dumpPath, source, args...)
	restore := toolCommand(ctx, restorePath, target, append(restoreArgs(), "--data-only")...)

	// runPipeline waits for both sides of the pipe and reports whichever
	// fails first. Waiting for the dump first hangs when pg_restore exits
	// early, because the parent keeps the read end of the dump's stdout pipe
	// open and pg_dump blocks in write() forever with nobody reading it.
	return runPipeline(ctx, source, dump, restore)
}

// tablesThatExist narrows a list of schema qualified names to the ones the
// database actually has.
//
// to_regclass rather than a catalog join, because it answers null for a name in
// a schema that does not exist as readily as for a missing table in one that
// does, and those are the same answer for this purpose.
func tablesThatExist(ctx context.Context, conn secrets.Value, tables []string) ([]string, error) {
	var out []string
	err := RetryRead(ctx, DefaultConnectPolicy(), func(ctx context.Context) error {
		out = make([]string, 0, len(tables))
		db, err := OpenDB(conn)
		if err != nil {
			return fmt.Errorf("pgcopy: open a connection: %w", err)
		}
		defer func() { _ = db.Close() }()
		db.SetMaxOpenConns(1)

		for _, table := range tables {
			var present bool
			if err := db.QueryRowContext(ctx,
				`SELECT to_regclass($1) IS NOT NULL`, table).Scan(&present); err != nil {
				return fmt.Errorf("pgcopy: look for %s: %w", table, err)
			}
			if present {
				out = append(out, table)
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// DumpTo writes a database's dump to a writer.
//
// The custom format, the same one Copy pipes, because it is the one pg_restore
// can reorder: a plain SQL dump has to be replayed in the order it was written,
// and the order that loads cleanly is not always the order that dumped.
//
// It exists so that a golden can be published somewhere other than the machine
// that made it. The dump goes to an object store beside its attestation, and
// RestoreFrom is the other half.
func DumpTo(ctx context.Context, source secrets.Value, w io.Writer) error {
	want := serverMajor(ctx, source)
	dumpPath, dumpMajor, err := toolFor("pg_dump", want)
	if err != nil {
		return err
	}
	if want > 0 && dumpMajor < want {
		return tooOld("pg_dump", dumpMajor, want)
	}
	cmd := toolCommand(ctx, dumpPath, source,
		"--format=custom",
		"--no-owner", "--no-privileges", "--no-acl",
		"--quote-all-identifiers",
		// It belongs to the one copy the dump is taken from. See LoginProof.
		"--exclude-table=_antifailure.copy_login",
	)
	cmd.Stdout = w
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return transcriptError(ctx, source, "pg_dump", stderr.String())
	}
	return nil
}

// RestoreFrom loads a dump from a reader into a database.
//
// --exit-on-error for the reason Copy has it: a restore that stops at the
// first error leaves a half loaded database that looks complete, and a golden
// pulled from a store and silently half restored is the worst kind, because
// everything downstream treats it as verified.
func RestoreFrom(ctx context.Context, target secrets.Value, r io.Reader) error {
	restorePath, _, err := toolFor("pg_restore", serverMajor(ctx, target))
	if err != nil {
		return err
	}
	cmd := toolCommand(ctx, restorePath, target,
		"--no-owner", "--no-privileges",
		"--exit-on-error",
	)
	cmd.Stdin = r
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return transcriptError(ctx, secrets.Value{}, "pg_restore", scrub(stderr.String()))
	}
	return nil
}

// Analyze refreshes a database's planner statistics.
//
// It has to be run and nothing was running it, which is a quieter failure than
// it sounds. pg_restore loads rows and does not analyse, and masking then
// rewrites most of the columns it did load, so a golden arrives with reltuples
// at zero and no column statistics at all. Postgres does not fail on that. It
// plans as if every table were empty, which means a sequential scan for
// everything.
//
// Three things downstream are then measuring the wrong database. `af insights`
// compares query plans between main and a branch to find the index somebody
// stopped using, and every plan it reads is a sequential scan chosen because
// the planner is blind. `af load` measures a p95 against those plans. And the
// per-statement timings in a migration rehearsal are timings of a plan
// production would never choose.
//
// The cost is one pass over the sample, which is seconds on the databases this
// runs against and is what anybody does by hand after a restore.
func Analyze(ctx context.Context, conn secrets.Value) error {
	db, err := OpenDB(conn)
	if err != nil {
		return fmt.Errorf("pgcopy: open a connection to analyse: %w", err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)

	if _, err := db.ExecContext(ctx, "ANALYZE"); err != nil {
		return fmt.Errorf("pgcopy: analyse the database: %w", err)
	}
	return nil
}

// analyzeTables is Analyze for a copy that is not masked yet. The materialized
// views are left out: one that has no row after masking keeps the statistics it had
// before, real values with them, and not every role may delete those.
func analyzeTables(ctx context.Context, conn secrets.Value) error {
	db, err := OpenDB(conn)
	if err != nil {
		return fmt.Errorf("pgcopy: open a connection to analyse: %w", err)
	}
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)

	var tables sql.NullString
	if err := db.QueryRowContext(ctx, `
		SELECT string_agg(format('%I.%I', n.nspname, c.relname), ', ' ORDER BY c.oid)
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'p') AND c.relpersistence <> 't' AND n.nspname <> 'information_schema' AND n.nspname !~ '^pg_'`).
		Scan(&tables); err != nil {
		return fmt.Errorf("pgcopy: read the tables to analyse: %w", err)
	}
	if !tables.Valid {
		return nil
	}
	if _, err := db.ExecContext(ctx, "ANALYZE "+tables.String); err != nil {
		return fmt.Errorf("pgcopy: analyse the tables: %w", err)
	}
	return nil
}

// ensureRoles creates, in the target, every role the source names in a policy
// or in a grant on an object the copy carries.
//
// Deliberately the narrowest thing that works. Each role is created NOLOGIN and
// with no attributes, because the only job it has here is to be a name a later
// statement can resolve: `CREATE POLICY ... TO it` during the restore, or
// `GRANT ... TO it` in a migration that runs after the restore. Copying a
// role's password or its attributes would put a credential from production
// into a golden, which is the one thing a golden must never hold, and it would
// do so for a role nothing in the copy connects as. A source role with
// BYPASSRLS arrives without it for the same reason: the attribute is a standing
// exemption from every policy in the database, and the copy is not the place to
// hand it out. Memberships are carried only between the roles created here,
// never in a role the target already had, for the reason on createRoleShells.
//
// PUBLIC is skipped: it is not a role, it is the absence of one, and it appears
// in pg_policy and in an ACL as the zero OID rather than as a row. The role the
// copy connects to the source as is skipped too, because it is whoever runs the
// refresh rather than part of the schema, and the target already has whoever
// runs the restore. A role that exists in the target already is left exactly as
// it is.
//
// Only roles named by grants on objects in the schemas being copied are
// created, so a platform schema left out of the dump does not bring its
// platform's roles with it. Policies are read from every schema, as they always
// were: an unneeded shell role costs nothing, and a missing one stops the
// restore.
//
// It returns the names it made sure of, because the same list decides whose
// grants ensureGrants carries after the restore: the two are one decision
// about which roles are part of the schema, read once.
func ensureRoles(ctx context.Context, source, target secrets.Value, excludeSchemas []string) ([]string, error) {
	names, err := requiredRoles(ctx, source, excludeSchemas)
	if err != nil {
		return nil, err
	}
	members, err := requiredMemberships(ctx, source, names)
	if err != nil {
		return nil, err
	}
	if err := createRoleShells(ctx, target, names, members); err != nil {
		return nil, err
	}
	return names, nil
}

// membership is one row of pg_auth_members between two roles the copy
// carries: member may SET ROLE to role, and inherits its privileges or does
// not.
type membership struct {
	role, member string
	// inherit is whether the member holds the role's privileges without SET
	// ROLE. On a server before 16 it is the member's own INHERIT attribute,
	// because a membership had no setting of its own.
	inherit bool
	// set is whether the member may SET ROLE to it, always true before 16.
	set   bool
	admin bool
}

// createRoleShells makes each name a NOLOGIN role in the target, skipping the
// ones that already exist, and then grants each membership between two of
// those names that the target does not already have. Split from ensureRoles so
// a test on one cluster, where every source role already exists in the target,
// can still show what a role made by this code looks like.
//
// The memberships are the one thing about a role that is carried, and only
// between roles in this list. A membership between two NOLOGIN shells is not a
// credential: neither can be connected as, and neither holds a privilege until
// a migration grants one. What it is, is the shape a migration checks. 0041 in
// this repository asserts that the application's role may SET ROLE to the
// sweeper's and does not inherit from it, an arrangement 0024 made and the
// golden's ledger says is done. With the two roles present and the membership
// absent, every branch failed 0041 with "cannot SET ROLE antifailure_sweeper",
// one migration after the grant failure this file fixed.
//
// The INHERIT, SET and ADMIN options travel with each grant, because the
// inherit flag is precisely what the migration checks: a member that inherits
// the sweeper's privileges would put the sweep's cross tenant read on every
// ordinary request. A target older than 16 has no per grant options and gets
// the plain GRANT, with ADMIN OPTION when the source had it.
func createRoleShells(ctx context.Context, target secrets.Value, names []string, members []membership) error {
	if len(names) == 0 {
		return nil
	}

	// One statement, so a partially created set cannot be left behind, and
	// IF NOT EXISTS by hand because CREATE ROLE has no such clause. The name is
	// quoted through format(%I) rather than concatenated: it comes from the
	// source database, and a role called `x"; DROP` is a role somebody is
	// allowed to create.
	var b strings.Builder
	b.WriteString("DO $af$\nBEGIN\n")
	for _, name := range names {
		fmt.Fprintf(&b,
			"  IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = %s) THEN\n"+
				"    EXECUTE format('CREATE ROLE %%I NOLOGIN', %s);\n"+
				"  END IF;\n",
			quoteLiteral(name), quoteLiteral(name))
	}
	for _, m := range members {
		fmt.Fprintf(&b,
			"  IF NOT EXISTS (SELECT 1 FROM pg_auth_members am"+
				" JOIN pg_roles g ON g.oid = am.roleid JOIN pg_roles u ON u.oid = am.member"+
				" WHERE g.rolname = %[1]s AND u.rolname = %[2]s) THEN\n"+
				"    IF current_setting('server_version_num')::int >= 160000 THEN\n"+
				"      EXECUTE format('GRANT %%I TO %%I WITH INHERIT %[3]s, SET %[4]s, ADMIN %[5]s', %[1]s, %[2]s);\n"+
				"    ELSE\n"+
				"      EXECUTE format('GRANT %%I TO %%I%[6]s', %[1]s, %[2]s);\n"+
				"    END IF;\n"+
				"  END IF;\n",
			quoteLiteral(m.role), quoteLiteral(m.member),
			sqlBool(m.inherit), sqlBool(m.set), sqlBool(m.admin),
			map[bool]string{true: " WITH ADMIN OPTION", false: ""}[m.admin])
	}
	b.WriteString("END\n$af$;")

	if err := Exec(ctx, target, b.String()); err != nil {
		return fmt.Errorf(
			"pgcopy: create the roles the source's policies and grants name (%s): %w",
			strings.Join(names, ", "), err)
	}
	return nil
}

func sqlBool(b bool) string {
	if b {
		return "TRUE"
	}
	return "FALSE"
}

// requiredMemberships reads the memberships between the named roles.
//
// Both ends have to be in the list. A membership in a role the copy does not
// carry, the source's superuser say, is left where it is: the target's own
// administrator is not the source's, and a shell that could SET ROLE to it
// would be the copy handing out more than the schema needs.
//
// The per grant options arrived in Postgres 16. They are read through the row
// as JSON so that one query serves every version this package copies from: on
// an older server the keys are absent, the member's INHERIT attribute stands in
// for the inherit option, and SET is always allowed.
func requiredMemberships(ctx context.Context, conn secrets.Value, names []string) ([]membership, error) {
	if len(names) == 0 {
		return nil, nil
	}
	var out []membership
	err := RetryRead(ctx, DefaultConnectPolicy(), func(ctx context.Context) error {
		out = nil
		db, err := OpenDB(conn)
		if err != nil {
			return connectError(err, "the address in database.source_url_env")
		}
		defer func() { _ = db.Close() }()
		db.SetMaxOpenConns(1)

		rows, err := db.QueryContext(ctx, `
			SELECT g.rolname, u.rolname,
			       COALESCE((to_jsonb(am) ->> 'inherit_option')::bool, u.rolinherit),
			       COALESCE((to_jsonb(am) ->> 'set_option')::bool, true),
			       am.admin_option
			FROM pg_auth_members am
			JOIN pg_roles g ON g.oid = am.roleid
			JOIN pg_roles u ON u.oid = am.member
			WHERE g.rolname = ANY ($1::text[]) AND u.rolname = ANY ($1::text[])
			ORDER BY 1, 2`, names)
		if err != nil {
			return fmt.Errorf("pgcopy: read the memberships between the roles the source names: %w", err)
		}
		defer func() { _ = rows.Close() }()

		for rows.Next() {
			var m membership
			if err := rows.Scan(&m.role, &m.member, &m.inherit, &m.set, &m.admin); err != nil {
				return fmt.Errorf("pgcopy: read a membership: %w", err)
			}
			out = append(out, m)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("pgcopy: read the memberships between the roles the source names: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// requiredRoles reads the roles the source names in row level security
// policies and in grants on the objects the copy carries.
//
// It used to read only policies, on the reasoning that ownership and grants
// are dropped by the flags on the dump, so the roles they mention are not
// needed. That is true of the restore and false of what runs after it. A
// migration ledger travels with the copy, so a role created by an earlier
// migration is recorded as already made, and the first later migration to say
// `GRANT ... TO that_role` fails with "role does not exist" in every
// environment branched from the golden. The role that broke this repository's
// own twin was one that no policy names on purpose, because it exists to
// bypass them; it existed in the source only through grants.
//
// Owners are still left out. Ownership is dropped by the same flags and
// nothing that runs later can need an owner's name in the way it needs a
// grantee's: a migration that alters a table alters it as whoever runs the
// migration, which is a role the target has. An ACL always carries the owner
// as a grantee of its own object, so that one entry is removed per object
// rather than the owner's name being removed everywhere, because a role that
// owns one table and is granted on another is needed for the second.
//
// The grants read are the ones pg_dump would have carried had it been asked:
// relations of every kind (tables, sequences, views, materialized views,
// foreign tables), functions and procedures, types and domains, the schemas
// themselves, and default privileges, which name a role before any object
// exists for it to be granted on.
func requiredRoles(ctx context.Context, conn secrets.Value, excludeSchemas []string) ([]string, error) {
	var names []string
	err := RetryRead(ctx, DefaultConnectPolicy(), func(ctx context.Context) error {
		names = nil
		db, err := OpenDB(conn)
		if err != nil {
			return connectError(err, "the address in database.source_url_env")
		}
		defer func() { _ = db.Close() }()
		db.SetMaxOpenConns(1)

		// Never nil. The driver sends a nil slice as NULL, `= ANY (NULL)` is NULL
		// for every row, and NOT NULL is NULL too, so a copy with nothing excluded
		// would read no schemas at all and create no roles.
		excluded := make([]string, 0, len(excludeSchemas))
		excluded = append(excluded, excludeSchemas...)

		rows, err := db.QueryContext(ctx, `
			WITH copied AS (
				SELECT oid, nspname
				FROM pg_namespace
				WHERE nspname NOT IN ('pg_catalog', 'information_schema')
				  AND nspname NOT LIKE 'pg\_toast%'
				  AND nspname NOT LIKE 'pg\_temp\_%'
				  AND NOT (nspname = ANY ($1::text[]))
			),
			granted AS (
				SELECT a.grantee
				FROM pg_class c
				JOIN copied s ON s.oid = c.relnamespace
				CROSS JOIN LATERAL aclexplode(c.relacl) a
				WHERE a.grantee <> c.relowner
				UNION
				SELECT a.grantee
				FROM pg_proc p
				JOIN copied s ON s.oid = p.pronamespace
				CROSS JOIN LATERAL aclexplode(p.proacl) a
				WHERE a.grantee <> p.proowner
				UNION
				SELECT a.grantee
				FROM pg_type t
				JOIN copied s ON s.oid = t.typnamespace
				CROSS JOIN LATERAL aclexplode(t.typacl) a
				WHERE a.grantee <> t.typowner
				UNION
				SELECT a.grantee
				FROM pg_namespace n
				JOIN copied s ON s.oid = n.oid
				CROSS JOIN LATERAL aclexplode(n.nspacl) a
				WHERE a.grantee <> n.nspowner
				UNION
				SELECT a.grantee
				FROM pg_default_acl d
				CROSS JOIN LATERAL aclexplode(d.defaclacl) a
				WHERE a.grantee <> d.defaclrole
				  AND (d.defaclnamespace = 0 OR d.defaclnamespace IN (SELECT oid FROM copied))
			),
			named AS (
				SELECT grantee AS oid FROM granted
				UNION
				SELECT unnest(p.polroles) FROM pg_policy p
			)
			SELECT DISTINCT r.rolname
			FROM named x
			JOIN pg_roles r ON r.oid = x.oid
			WHERE r.rolname <> current_user
			ORDER BY 1`, excluded)
		if err != nil {
			// A source that cannot be asked is not a source that has no policies.
			// Saying which is which matters: the first is a connection problem and
			// the second is a schema that needs nothing done.
			//
			// This is the first statement any copy sends, so it is where a typo in
			// the connection string is met. It used to arrive as the driver's own
			// account of four failed dial attempts under the words "read the roles
			// the source's policies name", which describes the query rather than
			// the problem and sends the reader to look at their policies.
			return connectError(err, "the address in database.source_url_env")
		}
		defer func() { _ = rows.Close() }()

		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				return fmt.Errorf("pgcopy: read a role name: %w", err)
			}
			names = append(names, name)
		}
		if err := rows.Err(); err != nil {
			return fmt.Errorf("pgcopy: read the roles the source's policies and grants name: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return names, nil
}

// quoteLiteral renders a string as a Postgres literal.
//
// Used for values passed to format(%I) inside the DO block above. The block is
// one statement with no parameters, so the names are in its text, and a name
// that came from another database is not a name this code chose.
func quoteLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// Tail returns the last few lines of output, which is where the actual error
// is. Printing the whole stream buries it under progress notices.
func Tail(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) > 6 {
		lines = lines[len(lines)-6:]
	}
	return strings.Join(lines, "; ")
}

// ClientTools reports the newest pg_dump and pg_restore this machine can find,
// and the major version they can read up to.
//
// It exists so that `af doctor` can answer the question a refresh answers far
// too late. Copying a source shells out to these two, and a machine with
// neither, or with a client older than the server, fails at the one step that
// comes after everything else: the repository has been read, the manifest
// written, the images built, and only then does the copy stop. pg_dump refuses
// a server newer than itself outright and that cannot be worked around, so
// knowing the ceiling in advance is the difference between a five second
// correction and a twenty minute one.
//
// It runs the binaries to ask their versions and touches no database, so it is
// safe in a check that promises to change nothing.
// lookupTools is toolsFound, injected so that a test can present a machine with
// several clients installed. The distinction this function turns on only shows
// up when there is more than one, and a test that skips unless the machine
// happens to have three is a test that runs nowhere.
var lookupTools = toolsFound

func ClientTools() (path string, major int, err error) {
	// The newest rather than the one a copy would choose. A copy picks the
	// oldest client that still clears the server's version, which is right
	// when a server has been asked and wrong here, where nothing has
	// connected: the question is what this machine COULD read, and that is
	// the ceiling.
	dumps, err := lookupTools("pg_dump")
	if err != nil {
		return "", 0, err
	}
	// Both, because a copy runs both and a machine with only one of them fails
	// halfway through with the archive already written.
	if _, restoreErr := lookupTools("pg_restore"); restoreErr != nil {
		return "", 0, restoreErr
	}
	best := newest(dumps)
	return best.path, best.major, nil
}

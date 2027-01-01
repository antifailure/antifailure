package insights

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
)

// LockSampleInterval is how often the sampler asks what is locked.
//
// It is also about how much a lock's time can fall short, because nobody saw the
// lock being taken, so a lock just over a limit can read as just under it. At
// 250 milliseconds that was too much: of twenty locks held for 2.1 seconds, only
// seven would have been over a limit of two.
//
// A look takes about 14ms while 3,000 tables are locked. In 92 rounds that took
// turns, a transaction that locks that many was not measurably slower with a
// look every 50 milliseconds than with none. Half of the rounds lay between 11
// percent faster and 8 percent slower, so a smaller cost would not have shown.
const LockSampleInterval = 50 * time.Millisecond

// WideGap is how long there may be no look before the report says so. A shorter time
// is normal, however low the project's limit for a lock is.
const WideGap = 5 * LockSampleInterval

// LockHold is the strongest lock one table was seen under, and for how long.
type LockHold struct {
	Table string `json:"table"`
	// Mode is the strongest lock mode observed, using Postgres's own names.
	Mode string `json:"mode"`
	// HeldMS is how long transactions are proven to have held the table, at any
	// mode and not at Mode alone: the time between looks that saw the same one
	// hold it. It is up to about one interval short for each transaction, because
	// nobody saw the lock being taken, so many short ones can add up to nothing.
	// It is 0 for a table that no two looks saw one transaction hold.
	HeldMS float64 `json:"held_ms"`
	// Blocking is whether another session was ever seen waiting on it. A lock
	// nothing waited for cost nothing, whatever its mode.
	Blocking bool `json:"blocking"`
	// Statement is what held it, when pg_stat_activity had one.
	Statement string `json:"statement,omitempty"`
}

// lockStrength orders Postgres's lock modes from weakest to strongest. The
// order is the one in the documentation's conflict table, and it is what makes
// "the strongest mode held" a well defined thing to report.
var lockStrength = map[string]int{
	"AccessShareLock":          1,
	"RowShareLock":             2,
	"RowExclusiveLock":         3,
	"ShareUpdateExclusiveLock": 4,
	"ShareLock":                5,
	"ShareRowExclusiveLock":    6,
	"ExclusiveLock":            7,
	"AccessExclusiveLock":      8,
}

// sampler watches what a migration locks while it runs.
type sampler struct {
	conn *pgx.Conn
	// exclude is the backends that are not the migration: the sampler's own
	// and the rehearsal's bookkeeping connection.
	//
	// Excluding rather than including is the correction to an earlier version
	// that watched one named backend. The applier opens its own connection,
	// and an applier that runs the project's migrate command in a container
	// opens one we never see at all, so naming the backend to watch means
	// watching the wrong one and reporting no locks on a migration that held
	// an ACCESS EXCLUSIVE lock for ninety seconds. A rehearsal branch is a
	// fresh database nothing else uses, so everything left after the
	// exclusions is the migration.
	exclude []int32

	mu    sync.Mutex
	holds map[string]*LockHold
	err   error

	// last is the newest look that read pg_locks. asked is since when a
	// migration waits before a COMMIT, and ours how long one has waited since
	// that look: that time is the sampler's and not the migration's.
	last  look
	asked time.Time
	ours  time.Duration

	// failed says that the last look did, and cutOff that no look could come after
	// it and that it was not the end of the run anyway.
	failed, cutOff bool
	// widest is the longest time without a look that saw both the locks and who waits,
	// also before the first and after the last. good is when the last such look was sent,
	// and idle how long a migration has waited for a look since. That is not in widest: it
	// runs nothing then, so no lock of its own goes unseen.
	widest time.Duration
	good   time.Time
	idle   time.Duration

	// looks counts the samples that read pg_locks, and refused the looks before
	// a COMMIT that did not.
	looks, refused int
	// waited is how long migrations stood before a COMMIT for a look.
	waited time.Duration
	// stands is since when one stands there now.
	stands time.Time

	// waits looks at the same moments for who has to wait.
	waits *waitLog

	fileTables map[string]bool
	// file is when the newest migration file began, with waited as it was then, and
	// longest how long one file ran without its waits.
	file       time.Time
	waitedThen time.Duration
	longest    time.Duration

	// ask is how an applier has the sampler look before a COMMIT.
	ask  chan chan struct{}
	stop chan struct{}
	done chan struct{}
}

// look is one read of pg_locks.
type look struct {
	// sent and done are this process's clock around the read. began and read
	// are the server's: pg_locks was read no earlier than the one and no later
	// than the other.
	sent, done, began, read time.Time
	// holders names the transactions that hold each table.
	holders map[string]map[string]bool
}

// watchLocks samples pg_locks and pg_stat_activity on its own connection until
// finish is called.
//
// It has to be a second connection: the one running the migration is busy
// running the migration, and a lock held by a statement in flight is invisible
// to the session holding it until that statement returns, which is exactly
// when the interesting part is over.
func watchLocks(
	ctx context.Context, conn *pgx.Conn, exclude []int32, every time.Duration, waits ...*waitLog,
) *sampler {
	// A migration can lock what this connection's own query reads, REINDEX of a
	// system table for one. Before a COMMIT the query would then wait for the
	// migration and the migration for the query, which Postgres cannot see as
	// a deadlock.
	_, _ = conn.Exec(ctx, "SET lock_timeout = '1s'; SET statement_timeout = '5s'")
	s := &sampler{
		conn: conn, exclude: exclude,
		holds: map[string]*LockHold{},
		ask:   make(chan chan struct{}),
		stop:  make(chan struct{}), done: make(chan struct{}),
	}
	// Nobody looks before the first look either.
	s.good = time.Now()
	s.last.sent = s.good
	if len(waits) > 0 {
		s.waits = waits[0]
	}
	go s.run(ctx, every)
	return s
}

// finish stops sampling and returns what was seen.
func (s *sampler) finish() []LockHold {
	close(s.stop)
	<-s.done
	// Looks that failed until the end, a lost connection for one, have no later
	// look that could say how long nobody looked.
	s.mu.Lock()
	gap := time.Since(s.good) - s.idle
	s.widest = max(s.widest, gap)
	failed := s.failed
	s.mu.Unlock()
	// The last look can also have failed for a moment, over a lock the migration had
	// on the catalogue. That is gone now, so only a dead connection fails again.
	if failed && gap > WideGap {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		s.cutOff = !s.answers(ctx)
	}
	return s.result()
}

// answers reports whether the server still answers the watching connection.
func (s *sampler) answers(ctx context.Context) bool {
	return s.conn.Ping(ctx) == nil
}

// beforeCommit looks once, and returns when it has.
//
// Most migrations are over before the first periodic sample that could see
// them. Every lock a transaction still has is held until its COMMIT, so one
// look there sees it however short the migration was. It says which tables
// were locked and how, and not for how long: nobody saw the locks being taken.
func (s *sampler) beforeCommit(ctx context.Context) {
	from := time.Now()
	s.mu.Lock()
	s.asked, s.stands = from, from
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.waited += time.Since(from)
		s.stands = time.Time{}
		s.mu.Unlock()
	}()
	done := make(chan struct{})
	select {
	case s.ask <- done:
		<-done
	case <-s.done:
	case <-ctx.Done():
	}
}

// nextFile is called when a migration file begins, and when the last one is over.
//
// Every transaction of a file ends with the file, so none of its locks was held for
// longer than it ran. A time without a look can be longer: a look that waits for a busy
// server comes back after the end, and a migration waits for the one before its COMMIT.
func (s *sampler) nextFile() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	if !s.file.IsZero() {
		s.longest = max(s.longest, now.Sub(s.file)-(s.waited-s.waitedThen))
	}
	s.file, s.waitedThen = now, s.waited
	s.fileTables = make(map[string]bool)
}

// noteTable runs with the sampler locked. The lock query also sees indexes.
// The wait log knows which tables were there before the change.
func (s *sampler) noteTable(table string) {
	if s.fileTables != nil && s.waits != nil {
		if _, exists := s.waits.before[table]; exists {
			s.fileTables[table] = true
		}
	}
}

// tablesInFile takes a snapshot before the sampler moves on to the next file.
func (s *sampler) tablesInFile() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var names []string
	for name := range s.fileTables {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// longestFile is how long the longest migration file ran.
func (s *sampler) longestFile() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.longest
}

// waitedMS is the time that is the sampler's and not the migrations'.
func (s *sampler) waitedMS() float64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return float64(s.waited) / float64(time.Millisecond)
}

// observed says how many samples read pg_locks, how many looks before a COMMIT
// did not, and the first read that failed.
func (s *sampler) observed() (looks, refused int, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.looks, s.refused, s.err
}

// apart is the longest time without a look.
func (s *sampler) apart() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.widest
}

func (s *sampler) run(ctx context.Context, every time.Duration) {
	defer close(s.done)
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	// Once immediately, so a migration shorter than one interval is not
	// reported as having held nothing.
	blocked := !s.sample(ctx, true)
	look := func(done chan struct{}) {
		// A read that was refused a moment ago would wait as long again, with
		// the migration waiting for it.
		seen := !blocked && s.sample(ctx, false)
		s.mu.Lock()
		if !seen {
			s.refused++
		}
		s.wait(time.Now())
		s.asked = time.Time{}
		s.mu.Unlock()
		blocked = false
		close(done)
	}
	for {
		// A migration that waits comes before the clock.
		select {
		case done := <-s.ask:
			look(done)
			continue
		default:
		}
		select {
		case <-s.stop:
			return
		case <-ctx.Done():
			return
		case done := <-s.ask:
			look(done)
		case <-ticker.C:
			blocked = !s.sample(ctx, true)
		}
	}
}

// bookkeepingPrefix is what this package's own objects on the branch are
// called. The DDL capture table, its primary key and its sequence all begin
// with it, and none of them belongs to the change under review.
//
// They are excluded from the sample rather than filtered later, so nothing
// downstream has to know they exist. The event trigger writes a row inside the
// migration's own transaction, so the capture table carries RowExclusiveLock
// for exactly as long as the migration runs: a migration that holds a lock for
// three seconds produced FOUR lock findings, one about the customer's table
// and three about ours, each telling them to split a statement that never
// touched it. A check that says no about the wrong thing teaches people to
// stop reading it, which costs the finding beside it that was true.
const bookkeepingPrefix = "af_insights_"

// systemSchemaPrefix is the prefix Postgres reserves for its own schemas.
//
// This is the difference between a filter that states what a reportable
// relation IS and a filter that lists the kinds of noise somebody thought of.
// The earlier version named two namespaces, pg_catalog and information_schema,
// and a whole family of relations lives outside both: every TOAST table is in
// pg_toast, a temporary relation is in pg_temp_N and its TOAST relation in
// pg_toast_temp_N. So they were all reported as relations the change locked.
//
// The family is closed, and it is closed in the source rather than by
// inspection. toasting.c chooses between exactly two namespaces for every TOAST
// relation it creates, and there is no third branch: "Toast tables for regular
// relations go in pg_toast; those for temp relations go into the per-backend
// temp-toast-table namespace." pg_namespace.dat bootstraps pg_toast at OID 99
// and calls it "reserved schema for TOAST tables". Both names begin pg_.
//
// pg_toast_2618 reached a pull request that way, which is the TOAST table of
// pg_rewrite, written by any migration whose new view has a rule past the toast
// threshold. The worse face is that a USER table's TOAST table is in pg_toast
// too, named pg_toast_<oid>, and a table rewrite takes ACCESS EXCLUSIVE on it.
// That is the strongest mode there is and the key this report sorts by, so a
// rewrite of orders put a relation called pg_toast_16388 above orders itself,
// under a name the author has no way to recognise. A temporary table reached it
// as well, once it outlived the migration file that created it, because
// Postgres records no relation lock for a relation made inside the transaction
// still running.
//
// Matching the prefix rather than the members is sound rather than convenient,
// and the documentation is what makes it sound: "Schema names beginning with pg_
// are reserved for system purposes and cannot be created by users." So no
// relation a project owns can ever sit in a namespace this skips, and no
// namespace Postgres adds later can escape it. information_schema is named
// separately because it is the one reserved schema that does not carry the
// prefix, and it is matched by name rather than by OID because initdb builds it
// from a script rather than bootstrapping it, so its OID differs per cluster.
// TestPostgres_TheSystemSchemaPrefixIsReserved measures the reservation from the
// server, because the whole shape rests on it.
//
// A relkind allowlist was the other candidate and was rejected, because the
// enumeration risk points the wrong way there. TOAST is the only relkind nobody
// can name in a migration; every other kind is addressable, including a
// materialized view whose REFRESH takes ACCESS EXCLUSIVE and blocks readers for
// real. An allowlist that forgot one of those would drop a TRUE finding, and a
// lock finding that never appears is the failure this repository keeps finding in
// its own instruments. A namespace list can only over-report, which is loud. A
// relkind list can under-report, which is silent.
//
// A TOAST relation is not resolved to the table it belongs to, which was the
// other option. It would read better and it would be a worse measurement: the
// parent is already in the same sample, because a statement that locks a TOAST
// relation holds a lock on the table it hangs off, and merging the TOAST row
// into it would report a mode on the author's table that no statement ever
// took there. The number this report exists for is how long production's
// queries would have queued, and queries queue on the table they name.
const systemSchemaPrefix = "pg_"

// THERE ARE THREE OF THESE PREDICATES AND TWO OF THEM ARE NOT IN THIS FILE.
// This used to be the only place in the repository that read pg_locks, and the
// sentence saying so is the reason somebody will arrive here expecting to find
// the whole of it. They will not. The other two are both in
// engine/internal/sqlload: the waiting CTE in lockwait.go, which reads pg_locks
// for the concurrent workload's wait queues, and activeQuery in observe.go,
// which reads pg_stat_activity for the same run's backend counts. All three had
// the same gap for the same reason and all three were closed in one commit. If
// you are auditing the scoping, grep for current_database() across
// engine/internal rather than reading this file and stopping.
//
// The database predicate in the query below is the other half of the same
// defect, and it is the half that does not look like noise.
//
// The documentation states the defect and the remedy in consecutive sentences,
// under pg_locks. "pg_locks provides a global view of all locks in the database
// cluster, not only those relevant to the current database." And then: "Although
// its relation column can be joined against pg_class.oid to identify locked
// relations, this will only work correctly for relations in the current database
// (those for which the database column is either the current database's OID or
// zero)." This query did that join and did not carry that condition.
//
// What it costs: the join resolves a foreign OID against THIS database's
// catalogue, so a lock held elsewhere is reported under whatever relation
// happens to carry the same OID here. Catalogue OIDs are identical in every
// database by construction, and a rehearsal branch is a CREATE DATABASE ...
// TEMPLATE copy of the golden, which copies pg_class verbatim: two branches of
// the same golden therefore agree on the OID of every table in it.
//
// Measured, on two template copies of one database: a session in the second
// taking ACCESS EXCLUSIVE on its own orders put a row reading orders,
// AccessExclusiveLock into the report of a rehearsal running in the first that
// had touched nothing but users. Not an opaque name this time. The author's own
// table, at the mode and the duration that fail the check, indistinguishable
// from a finding about their change. Two rehearsals on one cluster is the normal
// case here, not a contrived one.
//
// Written as the documentation writes it, the current database's OID or zero,
// rather than as the OID alone. Zero is a shared relation, and the join IS valid
// for one, so admitting it keeps this predicate answering exactly one question:
// is the lock on a relation this database can see. Dropping shared catalogues is
// the namespace predicate's job and it already does it. The two conditions are
// then each correct on their own, which matters because the alternative leaves a
// filter that is only correct while its neighbour is.
//
// Nothing is lost either way. A lock in another database cannot queue a query in
// this one, which is the only thing this report measures.
//
// The Blocking subquery needed it too, and that half is the one with teeth. It
// matched a waiter on w.relation alone, so a session queued behind a foreign
// relation of the same OID set Blocking on this hold, and Blocking is not
// cosmetic: gate.MigrationFindings reports a hold that Blocking is set on even
// when its duration is below the ignore threshold, and adds "Another session was
// seen waiting on it" to the finding. A foreign waiter could therefore conjure a
// finding out of a lock too brief to report, and then explain it with a sentence
// that was not true. Fixed by requiring the waiter to be in the holder's own
// database, which is stronger than repeating the condition above: two sessions
// contending for one relation are necessarily in one database, so this says what
// contention IS rather than where to look for it.
//
// pg_locks is read once. It takes every lock partition of the server to read
// it, and asking it again about the waiters of each lock took longer the more
// tables a migration held.
const lockQuery = `
WITH locks AS MATERIALIZED (SELECT * FROM pg_locks),
waiters AS MATERIALIZED (
  SELECT DISTINCT pid, database, relation FROM locks
  WHERE NOT granted AND relation IS NOT NULL
)
SELECT c.relname, l.mode, COALESCE(a.query, ''), NOT l.granted,
       EXISTS (
         SELECT 1 FROM waiters w
         WHERE w.relation = l.relation AND w.pid <> l.pid
           AND w.database = l.database
       ),
       COALESCE(l.virtualtransaction, ''), statement_timestamp(), clock_timestamp()
FROM locks l
JOIN pg_class c ON c.oid = l.relation
JOIN pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN pg_stat_activity a ON a.pid = l.pid
WHERE l.pid <> pg_backend_pid()
  AND l.pid <> ALL(COALESCE($1::int[], '{}'))
  AND l.locktype = 'relation'
  AND (l.database = 0 OR l.database = (
        SELECT d.oid FROM pg_database d WHERE d.datname = current_database()))
  AND left(n.nspname, $4::int) <> $5::text
  AND n.nspname <> 'information_schema'
  AND left(c.relname, $2::int) <> $3::text`

// sample reads what is locked and counts the time since the look before it. It
// reports whether pg_locks could be read.
func (s *sampler) sample(ctx context.Context, periodic bool) bool {
	now := look{sent: time.Now(), holders: map[string]map[string]bool{}}
	seen, err := s.read(ctx, &now)
	missed := err
	if err == nil && s.waits != nil {
		s.mu.Lock()
		stood := s.waited
		if !s.stands.IsZero() {
			stood += time.Since(s.stands)
		}
		s.mu.Unlock()
		missed = s.waits.look(ctx, s.conn, s.exclude, stood)
	}

	// Not locked while the server answers: a migration that comes to its COMMIT
	// meanwhile has to be able to say since when it waits.
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failed = missed != nil
	// Keep the first error. A cancelled context at the end of the run
	// produces one every tick and the first is the informative one.
	if s.err == nil {
		s.err = missed
	}
	if err != nil {
		return false
	}
	for _, l := range seen {
		s.noteTable(l.table)
		hold, ok := s.holds[l.table]
		if !ok {
			hold = &LockHold{Table: l.table}
			s.holds[l.table] = hold
		}
		if lockStrength[l.mode] > lockStrength[hold.Mode] {
			hold.Mode = l.mode
		}
		if l.contended || l.waiting {
			hold.Blocking = true
		}
		// Not before a COMMIT, where the last statement is named, which need not
		// be the one that took the lock.
		if q := strings.TrimSpace(l.query); q != "" && hold.Statement == "" && periodic {
			hold.Statement = normalise(q)
		}
		if l.waiting {
			continue
		}
		if now.holders[l.table] == nil {
			now.holders[l.table] = map[string]bool{}
		}
		now.holders[l.table][l.holder] = true
	}
	now.done = time.Now()
	s.wait(now.done)
	s.count(now)
	s.looks++
	if missed != nil {
		return false
	}
	s.widest = max(s.widest, now.done.Sub(s.good)-s.idle)
	s.good, s.idle = now.sent, 0
	return true
}

// lockRow is one lock of one transaction.
type lockRow struct {
	table, mode, query, holder string
	waiting, contended         bool
}

// read asks the server what is locked and notes when it answered.
func (s *sampler) read(ctx context.Context, now *look) ([]lockRow, error) {
	rows, err := s.conn.Query(ctx, lockQuery, s.exclude,
		len(bookkeepingPrefix), bookkeepingPrefix,
		len(systemSchemaPrefix), systemSchemaPrefix)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []lockRow
	for rows.Next() {
		var l lockRow
		var read time.Time
		if err := rows.Scan(&l.table, &l.mode, &l.query, &l.waiting, &l.contended,
			&l.holder, &now.began, &read); err != nil {
			return nil, err
		}
		if read.After(now.read) {
			now.read = read
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// wait notes how long a migration has stood before its COMMIT for a look, with
// the lock already taken.
func (s *sampler) wait(until time.Time) {
	if !s.asked.IsZero() {
		s.ours += until.Sub(s.asked)
		s.idle += until.Sub(s.asked)
		s.asked = until
	}
}

// count adds the time since the look before to every table that one
// transaction held in both, with the lock already taken.
//
// A transaction gives a lock back when it ends, so one that has the table in
// both looks had it all the time between, however long that was and whatever
// happened to the looks that should have come in it. Two transactions that had
// the table one after the other prove nothing about the time between them, and
// two that had it together held it once.
//
// The one exception is a return to a savepoint, which a block of code that fails
// and is caught also is: it gives locks back in the middle of a transaction, and
// if they are taken again before the next look, the moment without them counts.
func (s *sampler) count(now look) {
	before := s.last
	proven := now.began.Sub(before.read)
	// The server's clock can be set while the migration runs. The two looks
	// were never further apart than this process saw.
	proven = min(proven, now.done.Sub(before.sent)) - s.ours
	s.last, s.ours = now, 0
	if proven <= 0 {
		return
	}
	for table, holders := range now.holders {
		for holder := range holders {
			if before.holders[table][holder] {
				s.holds[table].HeldMS += float64(proven) / float64(time.Millisecond)
				break
			}
		}
	}
}

func (s *sampler) result() []LockHold {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]LockHold, 0, len(s.holds))
	for _, h := range s.holds {
		out = append(out, *h)
	}
	sort.Slice(out, func(i, j int) bool {
		if lockStrength[out[i].Mode] != lockStrength[out[j].Mode] {
			return lockStrength[out[i].Mode] > lockStrength[out[j].Mode]
		}
		return out[i].HeldMS > out[j].HeldMS
	})
	return out
}

// backendPID asks a connection which backend it is, so the sampler can watch
// that one and ignore every other session on the database.
func backendPID(ctx context.Context, conn *pgx.Conn) (int32, error) {
	var pid int32
	err := conn.QueryRow(ctx, "SELECT pg_backend_pid()").Scan(&pid)
	return pid, err
}

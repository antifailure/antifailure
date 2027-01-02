package insights

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// What the users of the app could not do while a migration ran, and for how long.
//
// The lock sampler says which lock a table was under. That is not yet what a person
// asks. A transaction that reads a table for ten seconds and then adds a column to it
// held the strongest lock for a moment, and nobody waited for ten seconds. So the time
// is counted here for each thing that had to stop: reading, writing, or changing the
// rows that the migration changes itself.

// Stops is what other work on a table had to wait with.
type Stops string

const (
	// StopsAll is a table that could not even be read.
	StopsAll Stops = "read or change"
	// StopsWrites is a table that could only be read.
	StopsWrites Stops = "change"
	// StopsRows is a table where only the rows of an UPDATE or DELETE had to wait.
	StopsRows Stops = "change the same rows in"
)

// strength orders the three.
func (s Stops) strength() int {
	return slices.Index([]Stops{StopsRows, StopsWrites, StopsAll}, s) + 1
}

// Wait is one table that other work had to wait for.
type Wait struct {
	Table string `json:"table"`
	Stops Stops  `json:"stops"`
	// MS is for how long, and never more than the truth.
	MS float64 `json:"ms"`
	// QueuedMS is the part of it in which the migration waited for its lock itself.
	// Everybody who comes after it has to stand behind it. Behind is what it waited for.
	QueuedMS float64 `json:"queued_ms,omitempty"`
	Behind   string  `json:"behind,omitempty"`
	// HeldMS is for how long the migration itself stopped the writes. A limit is for this
	// one: what somebody else did first is not the fault of the change.
	HeldMS float64 `json:"held_ms"`
	// AllMS is for how long of a wait that stops writes nobody could read either.
	AllMS float64 `json:"all_ms,omitempty"`
	// Statement took the lock. When it was over long before the lock was, Kept says so,
	// and During is what ran the longest until the end.
	Statement string `json:"statement,omitempty"`
	Kept      bool   `json:"kept,omitempty"`
	During    string `json:"during,omitempty"`
	// Migration, Path and Line say where Statement stands. Path is empty when nobody
	// could tell, and Ran is then what the migration tool wrote down as applied.
	Migration string   `json:"migration,omitempty"`
	Path      string   `json:"path,omitempty"`
	Line      int      `json:"line,omitempty"`
	Ran       []string `json:"ran,omitempty"`
	// Also are other tables that the same statement had for about as long.
	Also []string `json:"also,omitempty"`
	// Rows is about how many the copy holds in the table.
	Rows int64 `json:"rows,omitempty"`
	// Fix is the safe way to write Statement, when there is one.
	Fix string `json:"fix,omitempty"`

	// raw is Statement as it was sent.
	raw string
	// txn is the transaction that had the lock.
	txn string
	// since and until are the first and the last look that saw it: see Between.
	since, until time.Time
	// UnreadFrom and UnreadTo are the same for the part of a wait that stops writes in
	// which nobody could read either.
	UnreadFrom time.Time `json:"-"`
	UnreadTo   time.Time `json:"-"`
}

// span is the time between the first and the last look that saw something.
type span struct {
	from, to time.Time
	// since and until are the same by the clock of this process, around both looks.
	since, until time.Time
	// stood is how long the migration only waited for us in between.
	before, stood time.Duration
}

func (s *span) see(l oneLook) {
	if s.from.IsZero() {
		s.from, s.since, s.before = l.read, l.sent, l.stood
	}
	s.to, s.until, s.stood = l.began, time.Now(), l.stood-s.before
}

// oneLook is when the question was sent, and between which times the server answered.
type oneLook struct {
	sent, began, read time.Time
	stood             time.Duration
}

func (s *span) ms() float64 {
	if s.from.IsZero() {
		return 0
	}
	// Somebody can set the clock of the server while a migration runs.
	return max(0, float64(min(s.to.Sub(s.from), s.until.Sub(s.since))-s.stood)/float64(time.Millisecond))
}

// tableHeld is one table in one transaction.
type tableHeld struct {
	txn, table, root  string
	all, writes, rows span
	queued, held      span
	behind            string
	// other says that the session does not have the name in waitLog.only.
	other bool
	// took is what ran when the table was first seen under each strength.
	took    map[Stops]string
	running map[string]*span
}

func (h *tableHeld) time(s Stops) *span {
	return map[Stops]*span{StopsAll: &h.all, StopsWrites: &h.writes, StopsRows: &h.rows}[s]
}

// waitLog collects what the looks saw. Only the sampler touches it until it has ended.
type waitLog struct {
	// before is every table that was there at the start, with about how many rows. Nobody
	// waits for a table that the migration made itself.
	before map[string]tableBefore
	// there is the same by the number of the table, which stays when somebody renames it.
	there map[uint32]tableBefore
	major int
	// only is the name of the sessions that count. Empty counts every session.
	only string
	// apart keeps what two transactions did with the same statement as two waits, because a
	// page can wait for both. For a finding they are one statement to change.
	apart bool
	// looked says that one look worked, so that no waits means that nobody waited.
	looked bool
	held   map[[2]string]*tableHeld
}

type tableBefore struct {
	rows        int64
	partitioned bool
	// mixed says that two schemas have a table of this name, and only one has partitions.
	mixed bool
}

func newWaitLog(ctx context.Context, conn *pgx.Conn) *waitLog {
	w := &waitLog{
		before: map[string]tableBefore{}, there: map[uint32]tableBefore{}, major: serverMajor(conn),
		held: map[[2]string]*tableHeld{},
	}
	rows, err := conn.Query(ctx, `
SELECT c.oid, c.relname,
       CASE WHEN count(*) OVER same > 1 OR c.relkind = 'S' THEN 0 ELSE greatest(c.reltuples, 0) + coalesce(p.rows, 0) END::bigint,
       bool_or(c.relkind = 'p') OVER same, bool_or(c.relkind = 'p') OVER same <> bool_and(c.relkind = 'p') OVER same
FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
LEFT JOIN LATERAL (SELECT sum(greatest(k.reltuples, 0)) AS rows FROM pg_partition_tree(c.oid) t
  JOIN pg_class k ON k.oid = t.relid WHERE t.isleaf AND c.relkind = 'p') p ON true
WHERE c.relkind IN ('r', 'p', 'm', 'v', 'f', 'S') AND left(n.nspname, 3) <> 'pg_' AND n.nspname <> 'information_schema'
WINDOW same AS (PARTITION BY c.relname)`)
	if err != nil {
		return nil
	}
	defer rows.Close()
	for rows.Next() {
		var oid uint32
		var name string
		var t tableBefore
		if rows.Scan(&oid, &name, &t.rows, &t.partitioned, &t.mixed) != nil {
			return nil
		}
		w.before[name], w.there[oid] = t, t
	}
	if rows.Err() != nil {
		return nil
	}
	return w
}

// waitQuery reads the locks that make somebody wait, and whoever waits. An index counts
// as its table, because every statement on the table opens it, and a sequence belongs to
// the table that uses it. A session that this role may not see has no text. lockQuery says
// why the last conditions are what they are.
const waitQuery = `
SELECT t.oid, COALESCE(l.virtualtransaction, ''), t.relkind = 'm', t.relname, COALESCE(r.relname, ''),
       l.mode, l.granted, CASE WHEN a.backend_type IS NULL THEN '' ELSE COALESCE(a.query, '') END,
       CASE WHEN l.granted THEN '' ELSE COALESCE((
         SELECT b.query FROM pg_stat_activity b WHERE b.pid = ANY(pg_blocking_pids(l.pid)) AND b.backend_type IS NOT NULL
         ORDER BY b.xact_start LIMIT 1), '') END,
       COALESCE(a.application_name, ''), statement_timestamp(), clock_timestamp()
FROM pg_locks l
LEFT JOIN pg_stat_activity a ON a.pid = l.pid
JOIN pg_class c ON c.oid = l.relation
LEFT JOIN pg_index x ON x.indexrelid = c.oid
JOIN pg_class t ON t.oid = COALESCE(x.indrelid, c.oid)
JOIN pg_namespace n ON n.oid = t.relnamespace
LEFT JOIN pg_class r ON r.oid <> t.oid AND r.oid = CASE WHEN t.relkind = 'S' THEN (
  SELECT d.refobjid FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = t.oid
  AND d.refclassid = 'pg_class'::regclass AND d.deptype IN ('a', 'i') LIMIT 1) ELSE pg_partition_root(t.oid) END
WHERE l.pid <> pg_backend_pid() AND l.pid <> ALL(COALESCE($1::int[], '{}')) AND l.locktype = 'relation'
  AND COALESCE(a.backend_type, 'client backend') = 'client backend'
  AND l.database = (SELECT d.oid FROM pg_database d WHERE d.datname = current_database())
  AND (NOT l.granted OR l.mode IN ('RowExclusiveLock', 'ShareLock', 'ShareRowExclusiveLock',
       'ExclusiveLock', 'AccessExclusiveLock'))
  AND left(n.nspname, $4::int) <> $5::text AND n.nspname <> 'information_schema'
  AND left(t.relname, $2::int) <> $3::text`

// ledger is where the tools that we know write down what they did. Only migrations wait
// for it. An app can have a table with a similar name, so the whole name has to be right.
var ledger = append([]string{"_prisma_migrations", "__drizzle_migrations", "flyway_schema_history", "ar_internal_metadata",
	"django_migrations", "alembic_version", "knex_migrations", "knex_migrations_lock"}, ledgerTables...)

// look reads once. The sampler calls it after each look of its own that worked. stood is
// for how long migrations have stood before a COMMIT for us, which is no time of theirs.
func (w *waitLog) look(ctx context.Context, conn *pgx.Conn, exclude []int32, stood time.Duration) error {
	at := oneLook{sent: time.Now(), stood: stood}
	rows, err := conn.Query(ctx, waitQuery, exclude, len(bookkeepingPrefix), bookkeepingPrefix,
		len(systemSchemaPrefix), systemSchemaPrefix)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var oid uint32
		var txn, table, root, mode, query, behind, name string
		var granted, view bool
		if err := rows.Scan(&oid, &txn, &view, &table, &root, &mode, &granted, &query, &behind, &name, &at.began, &at.read); err != nil {
			return err
		}
		if slices.Contains(ledger, table) {
			continue
		}
		if was, there := w.there[oid]; there {
			w.before[table] = was // it can have another name now
		}
		key := [2]string{txn, table}
		if !granted && lockStrength[mode] < lockStrength["ShareLock"] {
			continue // it stops nobody else
		}
		stops := StopsWrites
		switch mode {
		case "AccessExclusiveLock":
			stops = StopsAll
		case "RowExclusiveLock":
			// Every INSERT has this one too, and nobody waits for that.
			// It counts while the UPDATE itself runs. Its rows stay locked until the end of
			// the transaction, but nobody here knows if they are few or many.
			if !changesRows(query, table) {
				continue
			}
			stops = StopsRows
		}
		if view && stops != StopsAll {
			continue // nobody writes to a materialized view, and reading goes on
		}
		h := w.held[key]
		if h == nil {
			h = &tableHeld{txn: txn, table: table, root: root, other: w.only != "" && name != w.only,
				took: map[Stops]string{}, running: map[string]*span{}}
			w.held[key] = h
		}
		for _, s := range []Stops{StopsRows, StopsWrites, StopsAll} {
			if s.strength() > stops.strength() || s == StopsRows && stops != StopsRows {
				continue
			}
			if h.time(s).from.IsZero() {
				h.took[s] = query
			}
			h.time(s).see(at)
		}
		if !granted {
			h.queued.see(at)
			h.behind = cmp.Or(h.behind, behind)
		} else if stops != StopsRows {
			h.held.see(at)
		}
		if h.running[query] == nil {
			h.running[query] = &span{}
		}
		h.running[query].see(at)
	}
	w.looked = w.looked || rows.Err() == nil
	return rows.Err()
}

// result turns the looks into waits, longest first. ran is what is known about the
// statements that ran, in their order. It is nil when nobody can say.
func (w *waitLog) result(ran []StatementTiming) []Wait { return w.list(false, ran) }

// others are the waits for the sessions that have another name.
func (w *waitLog) others() []Wait { return w.list(true, nil) }

func (w *waitLog) list(other bool, ran []StatementTiming) []Wait {
	if w == nil || !w.looked {
		return nil
	}
	out := []Wait{}
	for _, h := range w.held {
		was, there := w.before[h.table]
		if !there || h.other != other {
			continue
		}
		stops := h.worst()
		if up := w.held[[2]string{h.txn, h.root}]; h.root != "" && up != nil &&
			up.worst().strength() >= stops.strength() && about(up.held.ms(), h.held.ms()) && about(up.time(stops).ms(), h.time(stops).ms()) {
			continue // the same lock, which the partitioned table has already
		}
		one := Wait{Table: h.table, Stops: stops, MS: h.time(stops).ms(), HeldMS: h.held.ms(), Rows: was.rows, txn: h.txn}
		one = one.Seen(h.time(stops).since, h.time(stops).until)
		if stops != StopsRows {
			one.QueuedMS = min(h.queued.ms(), one.MS)
		} else {
			one.HeldMS = one.MS
		}
		if stops == StopsWrites {
			one.AllMS, one.UnreadFrom, one.UnreadTo = h.all.ms(), h.all.since, h.all.until
		}
		if one.QueuedMS > 0 {
			one.Behind = shown(h.behind)
		}
		w.explain(&one, h, ran)
		out = append(out, one)
	}
	slices.SortStableFunc(out, func(a, b Wait) int {
		return cmp.Or(cmp.Compare(b.MS, a.MS), strings.Compare(a.Table, b.Table))
	})
	return foldWaits(out, w.apart)
}

// foldWaits makes one wait of those that one statement caused. They come longest first.
func foldWaits(all []Wait, apart bool) []Wait {
	// A foreign key has two tables, and it is still one statement to change.
	// A migration that works in steps has one table many times, and the longest step is told.
	one := []Wait{}
	for _, next := range all {
		i := slices.IndexFunc(one, func(o Wait) bool {
			return o.raw != "" && o.raw == next.raw && (!apart || o.txn == next.txn) && o.Migration == next.Migration && o.Stops == next.Stops &&
				(o.Table == next.Table || sameUnread(o, next) && (o.has(next.Table) || about(next.MS, o.MS)))
		})
		if i < 0 {
			one = append(one, next)
			continue
		}
		o := &one[i]
		// The longest wait may have been spent in a queue. The limit is for the longest hold.
		o.HeldMS = max(o.HeldMS, next.HeldMS)
		if next.AllMS > o.AllMS {
			o.AllMS, o.UnreadFrom, o.UnreadTo = next.AllMS, next.UnreadFrom, next.UnreadTo
		}
		if !o.has(next.Table) {
			o.Also = append(o.Also, next.Table)
		}
	}
	return one
}

// sameUnread is whether nobody could read both tables for about as long. If not, the two
// stay apart, or one table is called unreadable for what happened to the other.
func sameUnread(a, b Wait) bool { return about(a.AllMS, b.AllMS) && about(b.AllMS, a.AllMS) }

// has is whether the wait is already told for a table.
func (w Wait) has(table string) bool { return w.Table == table || slices.Contains(w.Also, table) }

// about reports whether a time is nearly as long as another. Only then can it stand for it.
func about(ms, other float64) bool { return ms*10 >= other*9 }

// worst is what the table could not be used for. A lock that stops all reading at the end
// of a longer one that stops writing is told as the long one.
func (h *tableHeld) worst() Stops {
	all, writes := h.all.ms(), h.writes.ms()
	switch {
	case !h.all.from.IsZero() && about(all, writes):
		return StopsAll
	case !h.writes.from.IsZero():
		return StopsWrites
	}
	return StopsRows
}

// LongWait is from when on a wait is worth a word where no policy says otherwise.
const LongWait = 500

// explain names the statement that took the lock and the safe way to write it. When
// nobody can say which one it was, it says only what ran while the lock was held.
func (w *waitLog) explain(one *Wait, h *tableHeld, ran []StatementTiming) {
	took := h.took[one.Stops]
	at := slices.IndexFunc(ran, func(t StatementTiming) bool { return sameSQL(t.raw, took) })
	text, whole, own := took, len(took) < serverKeeps, 0.0
	if at >= 0 {
		text, whole, own, one.Migration = ran[at].raw, true, ran[at].MS, ran[at].Migration
	}
	all := takers(text, one.Table, one.Stops)
	if len(all) == 0 {
		text, own, all = takersBefore(ran, at, one.Table, one.Stops)
	} else if s := h.running[took]; s != nil {
		own = max(own, s.ms())
	}
	single := len(Split("", text)) == 1
	if !single {
		own = 0 // nobody knows how long each of them took
	}
	own = max(0, own-one.QueuedMS)
	if len(all) != 1 || !whole {
		if len(Split("", took)) == 1 {
			one.During = shown(took)
		}
		return
	}
	one.raw = all[0]
	one.Statement = shown(one.raw)
	l := tokens(one.raw)
	if one.Kept = (single || !slow(l)) && one.QueuedMS*2 < one.MS && own*2 < one.HeldMS; one.Kept {
		longest := 0.0
		for q, s := range h.running {
			if ms := s.ms(); ms > longest && len(Split("", q)) == 1 && !sameSQL(q, one.raw) {
				longest, one.During = ms, shown(q)
			}
		}
	}
	_, target := l.read()
	if t := w.before[target]; !t.mixed {
		one.Fix = safeForm(l, w.major, t.partitioned, *one, own)
	}
}

// takers are the statements in a text that take such a lock on the table. Some tools send
// a whole file as one text.
func takers(text, table string, stops Stops) (out []string) {
	for _, st := range Split("", text) {
		if takes(tokens(st.SQL), table).strength() >= stops.strength() {
			out = append(out, st.SQL)
		}
	}
	return out
}

// takersBefore looks for what took the lock among what ran before, and not past the
// migration of what was running. at is where that stands. Below
// zero nobody knows, and then nothing is named.
func takersBefore(ran []StatementTiming, at int, table string, stops Stops) (text string, ms float64, all []string) {
	for i, t := range ran {
		if i >= at || t.Migration != ran[at].Migration || !names(t.raw, table) {
			continue
		}
		if more := takers(t.raw, table, stops); len(more) > 0 {
			text, ms, all = t.raw, t.MS, append(all, more...)
		}
	}
	return text, ms, all
}

// serverKeeps is about where the server cuts the text of a statement that it shows.
const serverKeeps = 1000

func sameSQL(a, b string) bool {
	a, b = strings.Join(strings.Fields(a), " "), strings.Join(strings.Fields(b), " ")
	if n := min(len(a), len(b)); n >= serverKeeps/2 && max(len(a), len(b)) >= serverKeeps {
		a, b = a[:n], b[:n]
	}
	return a != "" && strings.EqualFold(a, b)
}

// names reports whether a statement has the name of the table in it.
func names(sql, table string) bool {
	return slices.ContainsFunc(tokens(sql), func(t token) bool { return t.name == table })
}

// nameRan puts the migrations that the tool wrote down as new with every wait.
func nameRan(waits []Wait, before, after map[string]bool) {
	var ran []string
	for name := range after {
		if !before[name] {
			ran = append(ran, shownPath(name))
		}
	}
	slices.Sort(ran)
	for i := range waits {
		waits[i].Ran = ran[:min(3, len(ran))]
	}
}

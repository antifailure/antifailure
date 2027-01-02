package insights

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// RunsAlone is the list in filetx.go.
var RunsAlone = runsAlone

// ReachesTheServer is the list in server.go, for a login and a database.
func ReachesTheServer(sql, db, user string, recorded bool) string {
	return reachesTheServer(sql, self{db: db, user: user, recorded: recorded})
}

// FileTx is one file's transaction, statement by statement.
type FileTx = fileTx

// NewFileTx starts one on a connection.
func NewFileTx(conn *pgx.Conn) *FileTx { return &fileTx{conn: conn} }

// Exec is exec.
func (f *fileTx) Exec(ctx context.Context, sql string) (bool, error) { return f.exec(ctx, sql) }

// IsActiveTransaction reports the error Postgres gives a statement that cannot
// run inside a transaction block.
func IsActiveTransaction(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "25001"
}

// CollectTo is Collect with the number of statements kept in all chosen by the
// test, so the cut can be reached without recording a thousand statements.
var CollectTo = collect

// CountsRecords reports whether the records of every table could be counted, and whether
// another session was changing some.
func CountsRecords(ctx context.Context, conn *pgx.Conn, share time.Duration) (counted, busy bool) {
	s := snapshotRecords(ctx, conn, nil, share, recordTime)
	if s == nil {
		return false, false
	}
	for _, t := range s.tables {
		if t.gap != "" {
			return false, s.busy
		}
	}
	return len(s.tables) > 0, s.busy
}

// UndoCount goes back to CountSavepoint, as after the count of one table.
var UndoCount = undoCount

// CountSavepoint is the statement before such a count.
const CountSavepoint = countSavepoint

// Looks is the lock sampler with the test choosing when it looks.
type Looks struct{ s *sampler }

// NewLooks is a sampler that nothing drives yet. It leaves out the sessions named.
func NewLooks(conn *pgx.Conn, exclude ...int32) Looks {
	return Looks{&sampler{conn: conn, exclude: exclude, holds: map[string]*LockHold{}}}
}

// Look is one periodic look.
func (l Looks) Look(ctx context.Context) bool { return l.s.sample(ctx, true) }

// Held is the report so far.
func (l Looks) Held() []LockHold { return l.s.result() }

// WatchOnce is the sampler as a rehearsal runs it, with no second periodic look.
// It returns when the first one is done.
func WatchOnce(ctx context.Context, conn *pgx.Conn) Looks {
	s := watchLocks(ctx, conn, nil, time.Hour)
	for looks := 0; looks == 0 && ctx.Err() == nil; looks, _, _ = s.observed() {
		time.Sleep(time.Millisecond)
	}
	return Looks{s}
}

// BeforeCommit is what an applier calls.
func (l Looks) BeforeCommit(ctx context.Context) { l.s.beforeCommit(ctx) }

// Unread is the longest time without a look.
func (l Looks) Unread() time.Duration { return l.s.apart() }

// Finish ends it and returns the report.
func (l Looks) Finish() []LockHold { return l.s.finish() }

// SlowLooks is the sampler with looks that start late, as beside a busy server. Nothing
// but BeforeCommit makes it look.
func SlowLooks(ctx context.Context, conn *pgx.Conn, late time.Duration) *Slow {
	w := newWaitLog(ctx, conn)
	return &Slow{s: &sampler{conn: conn, holds: map[string]*LockHold{}, waits: w,
		ask: make(chan chan struct{}), done: make(chan struct{})}, late: late}
}

// Slow is what SlowLooks returns.
type Slow struct {
	s    *sampler
	late time.Duration
}

// BeforeCommit is beforeCommit, with the look late.
func (l *Slow) BeforeCommit(ctx context.Context) {
	go func() {
		done := <-l.s.ask
		time.Sleep(l.late)
		l.s.sample(ctx, false)
		close(done)
	}()
	l.s.beforeCommit(ctx)
}

// Waits is who had to wait.
func (l *Slow) Waits() []Wait { return l.s.waits.result(nil) }

// CountForTest counts once and does not wait for quiet.
func CountForTest(ctx context.Context, conn *pgx.Conn) *Records {
	return &Records{snap: snapshotRecords(ctx, conn, nil, recordShare, recordTime)}
}

// CopyInTime sets how long all records of a table may take, and how many are copied then.
func (v *Values) CopyInTime(d time.Duration, sample int64) { v.full, v.sample = d, sample }

// CountedTable is one row of the record catalog with the label Postgres supplied.
func CountedTable(schema, name, label string, rows int64) *Records {
	return &Records{snap: &recordSnapshot{tables: []*recordTable{{
		oid: 7, schema: schema, name: name, label: label, count: rows, counted: true,
	}}}}
}

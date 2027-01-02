package insights

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

type recordSnapshot struct {
	tables []*recordTable
	busy   bool
}
type recordTable struct {
	partition bool
	// always is a gap that every run of this project has, and slow a count that needed
	// more time than there was, which is one if it happens before and after.
	always, slow, counted    bool
	oid                      uint32
	schema, name, label, gap string
	// triggers is that writing a record runs code of the database.
	triggers bool
	columns  []*recordColumn
	count    int64
}
type recordColumn struct {
	number int16
	name   string
	filled int64
	// typ is the type as a cast names it, and text is that it holds characters, at most
	// size of them when size is not 0.
	typ                string
	text, numeric, key bool
	size               int32
}

// rowTrigger is a trigger that can change a record that is written again. One that runs
// after the write cannot.
const rowTrigger = "NOT tgisinternal AND tgenabled IN ('O','A') AND tgtype&19=19"

// Keep partition identities in both catalogs so an attach is never a drop.
const recordCatalog = `
SELECT c.oid,n.nspname,c.relname,format('%I.%I',n.nspname,c.relname),
 c.relispartition OR c.relkind='p',row_security_active(c.oid),
 coalesce(a.attnum,0)::smallint,coalesce(a.attname,''),coalesce(format_type(a.atttypid,a.atttypmod),''),
 coalesce(y.typcategory='S',false),coalesce(y.typcategory='N',false),
 CASE WHEN a.atttypid IN ('varchar'::regtype,'bpchar'::regtype) AND a.atttypmod>4 THEN a.atttypmod-4 ELSE 0 END,
 EXISTS(SELECT FROM pg_index i WHERE i.indrelid=c.oid AND i.indisprimary AND a.attnum=ANY(i.indkey)),
 EXISTS(SELECT FROM pg_trigger WHERE tgrelid=c.oid AND ` + rowTrigger + `)
FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
LEFT JOIN pg_attribute a ON a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped AND a.attgenerated=''
LEFT JOIN pg_type y ON y.oid=a.atttypid
WHERE c.relkind IN ('r','p') AND left(n.nspname,3)<>'pg_' AND n.nspname<>'information_schema'
 AND NOT (c.oid=ANY(coalesce($1::oid[],'{}')))
ORDER BY n.nspname,c.relname,a.attnum`

// recordShare is how long one table may take while others wait for their turn.
const recordShare = time.Second

// recordTime is how long the counts before the migrations may take together. The ones
// after them get three times as long, so a table that was counted once is counted again.
const recordTime = 5 * time.Second

// recordPatience is how long to wait for a transaction or a lock of somebody else.
const recordPatience = 2 * time.Second

// settledRecords is snapshotRecords, tried again while another session is in the way.
func settledRecords(ctx context.Context, conn *pgx.Conn, helpers []uint32, within time.Duration) *recordSnapshot {
	for until := time.Now().Add(recordPatience); ; {
		s := snapshotRecords(ctx, conn, helpers, recordShare, within)
		if s != nil && !s.busy || time.Now().After(until) {
			return s
		}
		select {
		case <-ctx.Done():
			return s
		case <-time.After(50 * time.Millisecond):
		}
	}
}

func snapshotRecords(ctx context.Context, conn *pgx.Conn, helpers []uint32, share, within time.Duration) *recordSnapshot {
	deadline := time.Now().Add(within)
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	s := &recordSnapshot{}
	if _, err = tx.Exec(ctx, `SET LOCAL search_path=pg_catalog; SET LOCAL statement_timeout='1s'; SET LOCAL lock_timeout='150ms'; SET LOCAL row_security=off`); err != nil {
		return nil
	}
	// Not the view pg_stat_activity: it also reads the logins, which all databases of the
	// server share, so a session in any of them could keep this one from counting.
	if tx.QueryRow(ctx, `SELECT EXISTS(SELECT FROM pg_stat_get_activity(NULL)
 WHERE datid=(SELECT oid FROM pg_database WHERE datname=current_database())
 AND pid<>pg_backend_pid() AND backend_type='client backend' AND backend_xid IS NOT NULL)`).Scan(&s.busy) != nil {
		return nil
	}
	rows, err := tx.Query(ctx, recordCatalog, helpers)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var current *recordTable
	for rows.Next() {
		var t recordTable
		var c recordColumn
		var restricted bool
		if rows.Scan(&t.oid, &t.schema, &t.name, &t.label, &t.partition, &restricted, &c.number, &c.name,
			&c.typ, &c.text, &c.numeric, &c.size, &c.key, &t.triggers) != nil {
			return nil
		}
		if current == nil || current.oid != t.oid {
			current = &t
			s.tables = append(s.tables, current)
			if restricted {
				current.gap, current.always = "row security can hide records", true
			}
		}
		if c.number > 0 {
			current.columns = append(current.columns, &c)
		}
	}
	if rows.Err() != nil {
		return nil
	}
	// A share for each table, so that a large one leaves time for the others. What is
	// left then goes to those that needed longer.
	for _, limit := range []time.Duration{share, within} {
		for _, t := range s.tables {
			if t.partition || t.always || t.counted {
				continue
			}
			limit := min(limit, time.Until(deadline))
			if limit < time.Millisecond {
				t.gap, t.slow = "the time limit ran out", true
				continue
			}
			if _, err := tx.Exec(ctx, countSavepoint); err != nil {
				return nil
			}
			t.try(ctx, tx, limit)
			if undoCount(ctx, tx) != nil {
				return nil
			}
		}
	}
	return s
}

// countSavepoint is where a count starts, and undoCount goes back to it.
const countSavepoint = "SAVEPOINT one_table"

// undoCount goes back to before a count. The time limit of the count still holds for the
// undo, and a busy server can take longer than that. The failure lifts the limit, so the
// second try has the time it needs.
func undoCount(ctx context.Context, tx pgx.Tx) error {
	const undo = "ROLLBACK TO " + countSavepoint
	_, err := tx.Exec(ctx, undo)
	if err != nil {
		_, err = tx.Exec(ctx, undo)
	}
	return err
}

// try counts the table, or says why it could not.
func (t *recordTable) try(ctx context.Context, tx pgx.Tx, limit time.Duration) {
	_, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL statement_timeout=%d", limit.Milliseconds()))
	if err == nil {
		err = t.measure(ctx, tx)
	}
	if t.counted = err == nil; t.counted {
		t.gap, t.slow = "", false
		return
	}
	var pg *pgconn.PgError
	code := ""
	if errors.As(err, &pg) {
		code = pg.Code
	}
	t.gap = "the full count timed out or the table could not be read"
	t.slow = code == "57014"   // query_canceled, by the time limit
	t.always = code == "42501" // insufficient_privilege
	if t.always {
		t.gap = "this login may not read it"
	}
}

// One scan per table. Never cast customer data to another value type.
// ONLY keeps inherited rows out of their parent's count.
func (t *recordTable) measure(ctx context.Context, tx pgx.Tx) error {
	parts := []string{"count(*)"}
	dest := []any{&t.count}
	for _, c := range t.columns {
		col := pgx.Identifier{c.name}.Sanitize()
		parts = append(parts, "count("+col+")")
		dest = append(dest, &c.filled)
	}
	return tx.QueryRow(ctx, "SELECT "+strings.Join(parts, ",")+" FROM ONLY "+pgx.Identifier{t.schema, t.name}.Sanitize()).Scan(dest...)
}

// find is t in another snapshot: the same table, or the one that has its name now.
func (s *recordSnapshot) find(t *recordTable) *recordTable {
	var named *recordTable
	for _, other := range s.tables {
		if other.oid == t.oid {
			return other
		}
		if other.label == t.label {
			named = other
		}
	}
	return named
}

// column is what c of an older snapshot is in t. A safe type change fills a new column and
// gives it the old name, and a table that was built again has new numbers.
func (t *recordTable) column(c *recordColumn, rebuilt bool) *recordColumn {
	var named *recordColumn
	for _, d := range t.columns {
		if d.number == c.number && !rebuilt {
			return d
		}
		if d.name == c.name {
			named = d
		}
	}
	return named
}

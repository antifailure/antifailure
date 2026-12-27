package insights

import (
	"context"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type recordSnapshot struct {
	tables []*recordTable
	busy   bool
}
type recordTable struct {
	partition                bool
	oid                      uint32
	schema, name, label, gap string
	columns                  []*recordColumn
	count                    int64
}
type recordColumn struct {
	number int16
	name   string
	filled int64
}

// Keep partition identities in both catalogs so an attach is never a drop.
const recordCatalog = `
SELECT c.oid,n.nspname,c.relname,format('%I.%I',n.nspname,c.relname),
 c.relispartition OR c.relkind='p',row_security_active(c.oid),
 coalesce(a.attnum,0)::smallint,coalesce(a.attname,'')
FROM pg_class c JOIN pg_namespace n ON n.oid=c.relnamespace
LEFT JOIN pg_attribute a ON a.attrelid=c.oid AND a.attnum>0 AND NOT a.attisdropped AND a.attgenerated=''
WHERE c.relkind IN ('r','p') AND left(n.nspname,3)<>'pg_' AND n.nspname<>'information_schema'
 AND NOT (c.oid=ANY(coalesce($1::oid[],'{}')))
ORDER BY n.nspname,c.relname,a.attnum`

func snapshotRecords(ctx context.Context, conn *pgx.Conn, helpers []uint32) *recordSnapshot {
	deadline := time.Now().Add(5 * time.Second)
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
		if rows.Scan(&t.oid, &t.schema, &t.name, &t.label, &t.partition, &restricted, &c.number, &c.name) != nil {
			return nil
		}
		if current == nil || current.oid != t.oid {
			current = &t
			s.tables = append(s.tables, current)
			if restricted {
				current.gap = "row security can hide records"
			}
		}
		if c.number > 0 {
			current.columns = append(current.columns, &c)
		}
	}
	if rows.Err() != nil {
		return nil
	}
	for _, t := range s.tables {
		if t.partition || t.gap != "" {
			continue
		}
		if time.Now().After(deadline) {
			t.gap = "the time limit ran out"
			continue
		}
		sub, err := tx.Begin(ctx)
		if err != nil {
			return nil
		}
		if err = t.measure(ctx, sub); err != nil {
			t.gap = "the full count timed out or the table could not be read"
		}
		if sub.Rollback(ctx) != nil {
			return nil
		}
	}
	return s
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

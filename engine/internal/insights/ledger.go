package insights

import (
	"context"
	"maps"

	"github.com/jackc/pgx/v5"
)

// readLedger is what the tool has recorded on this database, and whether that
// could be read. A table that is not there is not read: a tool can be told to
// keep its history under another name, and no table then says nothing.
func readLedger(ctx context.Context, conn *pgx.Conn, t Tool) (map[string]bool, bool) {
	query, ok := historyQuery(t)
	if !ok {
		return nil, false
	}
	rows, err := conn.Query(ctx, query)
	if err != nil {
		return nil, false
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, false
	}
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = true
	}
	return out, true
}

// sameLedger reports whether the tool recorded nothing new. It is false when
// the ledger could not be read afterwards, because then nobody knows.
func sameLedger(ctx context.Context, conn *pgx.Conn, t Tool, before map[string]bool, read bool) bool {
	after, ok := readLedger(ctx, conn, t)
	return read && ok && maps.Equal(before, after)
}

package env

import (
	"context"
	"crypto/sha256"

	"github.com/jackc/pgx/v5"

	"github.com/antifailure/antifailure/engine/internal/check"
)

// The project maps the source, durable work and consumer records into a
// single row. Reject ambiguous sources instead of choosing the first one.
func (o *Orchestrator) readOutbox(ctx context.Context) (check.Outbox, error) {
	conn, closeCopy, err := o.connectBranch(ctx)
	if err != nil {
		return check.Outbox{}, err
	}
	defer closeCopy()
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return check.Outbox{}, err
	}
	defer tx.Rollback(ctx)
	rows, err := tx.Query(ctx, `SELECT slot, pending, delivered,
        pg_catalog.pg_get_viewdef('public.af_delivery_state'::regclass)
        FROM public.af_delivery_state LIMIT 2`)
	if err != nil {
		return check.Outbox{}, err
	}
	return pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (check.Outbox, error) {
		var state check.Outbox
		var definition string
		if err := row.Scan(&state.Slot, &state.Pending, &state.Delivered, &definition); err != nil {
			return state, err
		}
		state.Definition = sha256.Sum256([]byte(definition))
		return state, nil
	})
}

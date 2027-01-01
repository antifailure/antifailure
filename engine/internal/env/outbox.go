package env

import (
	"context"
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
	rows, err := tx.Query(ctx, "SELECT slot, pending, delivered FROM public.af_delivery_state LIMIT 2")
	if err != nil {
		return check.Outbox{}, err
	}
	return pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[check.Outbox])
}

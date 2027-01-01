package env

import (
	"context"
	"crypto/sha256"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/antifailure/antifailure/engine/internal/check"
)

// The project maps the source, durable work and consumer records into a
// single row. Reject ambiguous sources instead of choosing the first one.
func (o *Orchestrator) readOutbox(ctx context.Context) (check.Outbox, error) {
	return o.inspectOutbox(ctx, false)
}

func (o *Orchestrator) readNotification(ctx context.Context) (check.Outbox, error) {
	return o.inspectOutbox(ctx, true)
}

func (o *Orchestrator) inspectOutbox(ctx context.Context, notification bool) (result check.Outbox, err error) {
	conn, closeCopy, err := o.connectBranch(ctx)
	if err != nil {
		return check.Outbox{}, err
	}
	defer closeCopy()
	tx, err := conn.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly, IsoLevel: pgx.RepeatableRead})
	if err != nil {
		return check.Outbox{}, err
	}
	defer func() { err = errors.Join(err, tx.Rollback(ctx)) }()
	// Follow view dependencies through their rewrite rules. UNION removes
	// self-edges and shared dependencies. Names and definitions stay local,
	// and sorting by qualified name keeps copy-specific OIDs out of replay.
	rows, err := tx.Query(ctx, `WITH RECURSIVE views(id) AS (
        SELECT 'public.af_delivery_state'::regclass::oid
        UNION
        SELECT child.oid
        FROM views v
        JOIN pg_catalog.pg_rewrite r ON r.ev_class = v.id AND r.rulename = '_RETURN'
        JOIN pg_catalog.pg_depend d ON d.objid = r.oid
            AND d.classid = 'pg_catalog.pg_rewrite'::regclass
            AND d.refclassid = 'pg_catalog.pg_class'::regclass
        JOIN pg_catalog.pg_class child ON child.oid = d.refobjid AND child.relkind IN ('v','m')
    ), definitions AS (
        SELECT n.nspname, c.relname, pg_catalog.pg_get_viewdef(v.id) AS body
        FROM views v
        JOIN pg_catalog.pg_class c ON c.oid = v.id
        JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
    )
    SELECT slot, pending, delivered, (
        SELECT CASE WHEN count(*) = 1 THEN min(body)
            ELSE json_agg(definitions ORDER BY nspname, relname)::text END
        FROM definitions
    ) FROM public.af_delivery_state LIMIT 2`)
	if err != nil {
		return check.Outbox{}, err
	}
	result, err = pgx.CollectExactlyOneRow(rows, func(row pgx.CollectableRow) (check.Outbox, error) {
		var state check.Outbox
		var definition string
		if err := row.Scan(&state.Slot, &state.Pending, &state.Delivered, &definition); err != nil {
			return state, err
		}
		state.Definition = sha256.Sum256([]byte(definition))
		return state, nil
	})
	if err != nil || !notification {
		return result, err
	}
	// One isolated order and one destination table per synthetic journey.
	// Read actual rows, not a project assertion or a join that hides misroutes.
	var n check.Notification
	err = tx.QueryRow(ctx, `WITH sent AS (
        SELECT id, recipient FROM ONLY public.notifications LIMIT 2
    )
    SELECT (SELECT CASE WHEN id=$1 THEN recipient END FROM ONLY public.orders LIMIT 2),
        count(*), min(id), coalesce(min(recipient),'')
    FROM sent
    HAVING (SELECT count(*) FROM pg_catalog.pg_class
        WHERE oid IN ('public.orders'::regclass,'public.notifications'::regclass)
        AND relkind='r' AND NOT relrowsecurity AND NOT relhassubclass)=2`, result.Slot).Scan(&n.Intended, &n.Count, &n.Order, &n.Actual)
	// Keep the independently readable counts even when the worker left
	// the recipient evidence unreadable. A nil notification blocks a pass.
	if err == nil {
		result.Notification = &n
	}
	return result, nil
}

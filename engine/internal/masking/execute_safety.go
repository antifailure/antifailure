package masking

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// userTrigger is a trigger the application defined on a table, and how it was
// enabled.
type userTrigger struct {
	name    string
	enabled string // pg_trigger.tgenabled: O origin, A always (R replica never fires here)
}

// suspendTriggers stops the application's own UPDATE triggers from firing for
// the rest of the transaction, and returns what puts them back.
//
// Masking rewrites rows, and a guard trigger (an append only audit table is the
// common one) refuses the rewrite: an audit table raised P0001 "never rewritten"
// and the golden refresh stopped (fourth Posthouse proof, P4-4). The plan cannot
// see a trigger, and masking is not the application: no business rule is meant
// to hold for a row while a copy of production is being made safe.
//
// Two ways, tried in this order. ALTER TABLE ... DISABLE TRIGGER names exactly
// the triggers in the way and leaves every other mechanism running, foreign keys
// included, but needs the table's owner. Failing that,
// SET LOCAL session_replication_role = replica, which needs a role that may set
// it, ends with the transaction by itself, and ALSO stops foreign key checks,
// which is why checkForeignKeys runs after every table is done. Each attempt is
// inside a savepoint, because a refused statement would otherwise abort the
// whole transaction. If neither is allowed the error names the triggers and says
// so, rather than letting the UPDATE fail with the trigger's own message.
//
// It is only ever run by the executor, and the executor only ever writes to the
// copy it is given: a golden candidate branch, never the source.
func (e *Executor) suspendTriggers(ctx context.Context, tx pgx.Tx, tp TablePlan) (func(context.Context) error, error) {
	noop := func(context.Context) error { return nil }
	qualified := tp.Table.dialect().Qualify(tp.Table)

	// A key that is remapped is referenced by foreign keys, and the database
	// refuses to update a referenced key at all while it enforces them (the
	// first parent chunk fails with 23503), so a table with such a column runs
	// under the replica role when the role may set it. Foreign keys are then not
	// enforced during masking, which is why checkForeignKeys runs afterwards.
	replica := false
	if e.foreignKeyTables[tp.Table.String()] {
		replica = trySetReplica(ctx, tx)
	}

	rows, err := tx.Query(ctx, `
		SELECT tgname, tgenabled::text FROM pg_trigger
		WHERE tgrelid = $1::regclass AND NOT tgisinternal
		  AND (tgtype & 16) <> 0 AND tgenabled IN ('O', 'A')
		ORDER BY tgname`, qualified)
	if err != nil {
		return noop, fmt.Errorf("masking: reading the triggers of %s: %w", tp.Table, err)
	}
	var triggers []userTrigger
	for rows.Next() {
		var t userTrigger
		if err := rows.Scan(&t.name, &t.enabled); err != nil {
			rows.Close()
			return noop, fmt.Errorf("masking: reading the triggers of %s: %w", tp.Table, err)
		}
		// Under the replica role only triggers set to fire always still fire.
		if replica && t.enabled != "A" {
			continue
		}
		triggers = append(triggers, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return noop, fmt.Errorf("masking: reading the triggers of %s: %w", tp.Table, err)
	}
	if len(triggers) == 0 {
		return noop, nil
	}

	// Precisely: disable each, restore each as it was.
	sp, err := tx.Begin(ctx)
	if err != nil {
		return noop, fmt.Errorf("masking: preparing to suspend the triggers of %s: %w", tp.Table, err)
	}
	var disableErr error
	for _, t := range triggers {
		if _, err := sp.Exec(ctx, "ALTER TABLE "+qualified+" DISABLE TRIGGER "+quoteIdent(t.name)); err != nil {
			disableErr = err
			break
		}
	}
	if disableErr == nil {
		if err := sp.Commit(ctx); err != nil {
			return noop, fmt.Errorf("masking: suspending the triggers of %s: %w", tp.Table, err)
		}
		return func(ctx context.Context) error {
			for _, t := range triggers {
				enable := "ENABLE"
				if t.enabled == "A" {
					enable = "ENABLE ALWAYS"
				}
				if _, err := tx.Exec(ctx, "ALTER TABLE "+qualified+" "+enable+" TRIGGER "+quoteIdent(t.name)); err != nil {
					return fmt.Errorf("masking: putting the triggers of %s back: %w", tp.Table, err)
				}
			}
			return nil
		}, nil
	}
	_ = sp.Rollback(ctx)

	// Not the owner. The replica role is the other way, if this role may set it.
	if !replica && trySetReplica(ctx, tx) {
		return noop, nil
	}
	names := make([]string, len(triggers))
	for i, t := range triggers {
		names[i] = t.name
	}
	return noop, fmt.Errorf("masking: %s has triggers that fire on UPDATE (%s) and this role may neither disable them "+
		"(%s) nor set session_replication_role, so the rows cannot be rewritten; run masking as the table's owner or a role that may set it",
		tp.Table, strings.Join(names, ", "), sqlState(disableErr))
}

// trySetReplica sets the replica role for the rest of the transaction when this
// role may, inside a savepoint so a refusal does not abort the transaction.
func trySetReplica(ctx context.Context, tx pgx.Tx) bool {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return false
	}
	if _, err := sp.Exec(ctx, "SET LOCAL session_replication_role = replica"); err != nil {
		_ = sp.Rollback(ctx)
		return false
	}
	return sp.Commit(ctx) == nil
}

// foreignKeyTables names the planned tables that have a rewritten column on
// either side of a single column foreign key.
func foreignKeyTables(plan Plan) map[string]bool {
	rewritten := map[string]bool{}
	for _, tp := range plan.Tables {
		for _, a := range tp.Columns {
			if a.Rewrites() {
				rewritten[tp.Table.String()+"."+a.Column.Name] = true
			}
		}
	}
	out := map[string]bool{}
	for _, tp := range plan.Tables {
		for _, col := range tp.Table.Columns {
			if col.ForeignKey == "" {
				continue
			}
			child := tp.Table.String() + "." + col.Name
			if rewritten[child] {
				out[tp.Table.String()] = true
			}
			if rewritten[col.ForeignKey] {
				if cut := strings.LastIndex(col.ForeignKey, "."); cut > 0 {
					out[col.ForeignKey[:cut]] = true
				}
			}
		}
	}
	return out
}

// sqlState is the SQLSTATE of a database error, or a fixed phrase, and never
// any text from it.
func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code != "" {
		return "SQLSTATE " + pgErr.Code
	}
	return "refused"
}

// checkForeignKeys finds foreign keys that masking broke.
//
// Replacing the triggers' protection with the replica role stops the database
// checking foreign keys while rows are rewritten, and a key that was remapped
// on one side only (a different link on each, or a rule on the parent and none
// on the child) leaves orphans that only show up later as an application error.
// So after the last table, every single column foreign key with a rewritten
// column on either side is checked for rows that no longer point at anything.
// The error names the columns and counts rows, never a value. Composite keys are
// not checked.
func (e *Executor) checkForeignKeys(ctx context.Context, conn *pgx.Conn, plan Plan) error {
	rewritten := map[string]bool{}
	for _, tp := range plan.Tables {
		for _, a := range tp.Columns {
			if a.Rewrites() {
				rewritten[tp.Table.String()+"."+a.Column.Name] = true
			}
		}
	}
	if len(rewritten) == 0 {
		return nil
	}
	var broken []string
	for _, tp := range plan.Tables {
		for _, col := range tp.Table.Columns {
			if col.ForeignKey == "" {
				continue
			}
			child := tp.Table.String() + "." + col.Name
			if !rewritten[child] && !rewritten[col.ForeignKey] {
				continue
			}
			cut := strings.LastIndex(col.ForeignKey, ".")
			dot := strings.Index(col.ForeignKey, ".")
			if cut < 0 || dot < 0 || dot == cut {
				continue
			}
			parent := quoteIdent(col.ForeignKey[:dot]) + "." + quoteIdent(col.ForeignKey[dot+1:cut])
			q := fmt.Sprintf("SELECT count(*) FROM %s c WHERE c.%s IS NOT NULL AND NOT EXISTS (SELECT 1 FROM %s p WHERE p.%s = c.%s)",
				tp.Table.dialect().Qualify(tp.Table), quoteIdent(col.Name), parent, quoteIdent(col.ForeignKey[cut+1:]), quoteIdent(col.Name))
			var orphans int64
			if err := conn.QueryRow(ctx, q).Scan(&orphans); err != nil {
				return fmt.Errorf("masking: checking the foreign key %s -> %s after masking: %s", child, col.ForeignKey, sqlState(err))
			}
			if orphans > 0 {
				broken = append(broken, fmt.Sprintf("%s -> %s (%d rows)", child, col.ForeignKey, orphans))
			}
		}
	}
	if len(broken) > 0 {
		return fmt.Errorf("masking broke %d foreign keys, so some rows no longer point at anything: %s. "+
			"Give the key and the column it references the same link, or the same transform on both sides",
			len(broken), strings.Join(broken, "; "))
	}
	return nil
}

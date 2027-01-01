// Package triggers keeps the application's own triggers and rules from running while rows of
// a copy are rewritten or removed. One of them could refuse the write, undo it, or copy the
// very value that is being removed into another table.
//
// The machinery behind a foreign key is made of triggers too, and it is never touched.
package triggers

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// Trigger is a trigger or a rule the application defined on a table, and
// how it was enabled.
type Trigger struct {
	Table string // quoted; the table written, a partition of it, or one its keys cascade into
	// Elsewhere says that Table is not the one being written.
	Elsewhere bool
	Name      string
	Enabled   string // pg_trigger.tgenabled, pg_rewrite.ev_enabled: O origin, A always, D disabled, R replica
	// Rule marks a rewrite rule. Postgres switches a rule on and off the way it
	// does a trigger, by name and with the same four states, and the replica
	// role silences both, so the two are suspended and put back together.
	Rule bool
}

// Fires reports whether it runs on a write, with or without the replica role.
// That role silences what is enabled in the ordinary way and nothing else.
func (t Trigger) Fires(replica bool) bool {
	if replica {
		return t.Enabled == "A" || t.Enabled == "R"
	}
	return t.Enabled == "O" || t.Enabled == "A"
}

// Kind is the word ALTER TABLE takes for this, which is also what to call it.
func (t Trigger) Kind() string {
	if t.Rule {
		return "RULE"
	}
	return "TRIGGER"
}

// Describe names what is in the way of a rewrite, for a refusal.
func Describe(live []Trigger, on string) string {
	var triggers, rules []string
	for _, t := range live {
		name := t.Name
		if t.Elsewhere {
			name += " on " + t.Table
		}
		if t.Rule {
			rules = append(rules, name)
			continue
		}
		triggers = append(triggers, name)
	}
	var parts []string
	if len(triggers) > 0 {
		parts = append(parts, "triggers that fire on "+on+" ("+strings.Join(triggers, ", ")+")")
	}
	if len(rules) > 0 {
		parts = append(parts, "rules that act on "+on+" ("+strings.Join(rules, ", ")+")")
	}
	return strings.Join(parts, " and ")
}

// Firing are the ones that run on a write, with or without the replica role.
func Firing(triggers []Trigger, replica bool) []Trigger {
	var out []Trigger
	for _, t := range triggers {
		if t.Fires(replica) {
			out = append(out, t)
		}
	}
	return out
}

// Disable disables these by name, all or none, and returns what puts each back
// as it was. refused is the database's answer when this role may not do that. Nothing is
// disabled then, and the transaction goes on.
func Disable(ctx context.Context, tx pgx.Tx, live []Trigger) (putBack func(context.Context) error, refused, err error) {
	sp, err := tx.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	for _, t := range live {
		if _, err := sp.Exec(ctx, "ALTER TABLE ONLY "+t.Table+" DISABLE "+t.Kind()+" "+pgx.Identifier{t.Name}.Sanitize()); err != nil {
			_ = sp.Rollback(ctx)
			return nil, err, nil
		}
	}
	if err := sp.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return func(ctx context.Context) error {
		for _, t := range live {
			enable := "ENABLE"
			switch t.Enabled {
			case "A":
				enable = "ENABLE ALWAYS"
			case "R":
				enable = "ENABLE REPLICA"
			}
			if _, err := tx.Exec(ctx, "ALTER TABLE ONLY "+t.Table+" "+enable+" "+t.Kind()+" "+pgx.Identifier{t.Name}.Sanitize()); err != nil {
				return err
			}
		}
		return nil
	}, nil, nil
}

// HoldBack is for a caller that updates and deletes rows itself. The application's own
// triggers and rules on these tables, and on every table that a foreign key reaches from
// them, do not run until the function it returns is called in the same transaction. The
// names are quoted.
//
// The foreign keys go on working. replica says that no foreign key has to act here, and
// only then the replica role is used where this role may not disable a trigger. Where
// neither is possible it is an error that names them, and nothing may be written.
func HoldBack(ctx context.Context, tx pgx.Tx, updated, deleted []string, replica bool) (func(context.Context) error, error) {
	noop := func(context.Context) error { return nil }
	if err := LeaveReplica(ctx, tx); err != nil {
		return noop, err
	}
	found, err := Read(ctx, tx, updated, deleted, true)
	if err != nil {
		return noop, fmt.Errorf("reading the triggers: %w", err)
	}
	live := Firing(found, false)
	if len(live) == 0 {
		return noop, nil
	}
	putBack, refused, err := Disable(ctx, tx, live)
	if err != nil {
		return noop, fmt.Errorf("holding the triggers back: %w", err)
	}
	if refused == nil {
		return putBack, nil
	}
	if replica && len(Firing(found, true)) == 0 && SetReplica(ctx, tx) {
		return noop, nil
	}
	for i := range live {
		live[i].Elsewhere = true // Several tables are written, so each is named.
	}
	return noop, fmt.Errorf("the database has %s, which could copy what is removed here, and this role may not hold them back (%s). "+
		"Use the owner of these tables", Describe(live, "UPDATE, DELETE or TRUNCATE"), state(refused))
}

// ErrStuckInReplica says that a session began in the replica role and may not leave it.
var ErrStuckInReplica = errors.New("this session starts with session_replication_role = replica, where triggers can store real rows " +
	"and foreign keys do not carry a new value to the rows that point at it, and this role may not change that")

// LeaveReplica puts the transaction into the ordinary role when a setting of the
// database or the login started the session in the replica role. There a trigger
// enabled for a replica fires on every write, one that was read as live does not, and
// no foreign key acts. The setting itself stays, and applies again after the
// transaction.
func LeaveReplica(ctx context.Context, tx pgx.Tx) error {
	var role string
	if err := tx.QueryRow(ctx, "SELECT current_setting('session_replication_role')").Scan(&role); err != nil {
		return fmt.Errorf("reading session_replication_role: %s", state(err))
	}
	if role != "replica" {
		return nil
	}
	if _, err := tx.Exec(ctx, "SET LOCAL session_replication_role = origin"); err != nil {
		return fmt.Errorf("%w (%s). Use a superuser, or remove the setting from the database and the role "+
			"(ALTER DATABASE ... RESET session_replication_role, ALTER ROLE ... RESET session_replication_role)", ErrStuckInReplica, state(err))
	}
	return nil
}

// Querier is a connection or a transaction.
type Querier interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

// Read reads the application's triggers and rules that an UPDATE of some tables,
// and a DELETE or TRUNCATE of others, can run. A write reaches further than its table: to
// the partitions, and to the tables a foreign key acts on (CASCADE, SET NULL, SET
// DEFAULT). The database writes there by itself, and what fires there is given the old
// row. A cascading delete is a delete there, and every other action is an update.
//
// heirs adds the tables that inherit from one, for a statement without ONLY.
//
// The rows of a partitioned table stand in its partitions, and one can have a
// trigger that the parent does not. A row whose key changes moves to another
// partition, which is a DELETE and an INSERT there, so for a partition every
// trigger counts.
//
// A trigger made on the parent has a copy on every partition, which fires on its
// own. Before Postgres 15 the copy is marked internal like the triggers behind a
// foreign key, and what tells them apart is that it has no constraint, or one that
// is itself a trigger (CREATE CONSTRAINT TRIGGER).
//
// In tgtype 4 is INSERT, 8 DELETE, 16 UPDATE and 32 TRUNCATE. A rule is in pg_rewrite,
// where 2 is the event UPDATE and 4 is DELETE. The rule that makes a view a view is on
// SELECT, so it is never one of these.
func Read(ctx context.Context, q Querier, updated, deleted []string, heirs bool) ([]Trigger, error) {
	if updated == nil {
		updated = []string{}
	}
	if deleted == nil {
		deleted = []string{}
	}
	rows, err := q.Query(ctx, `
		WITH RECURSIVE written AS (
		  SELECT u.name::regclass::oid AS oid, false AS deleted FROM unnest($1::text[]) u(name)
		  UNION
		  SELECT u.name::regclass::oid, true FROM unnest($2::text[]) u(name)
		  UNION
		  SELECT x.oid, x.deleted FROM written w CROSS JOIN LATERAL (
		    SELECT k.conrelid, w.deleted AND k.confdeltype = 'c' FROM pg_constraint k
		    WHERE k.confrelid = w.oid AND k.contype = 'f'
		      AND CASE WHEN w.deleted THEN k.confdeltype ELSE k.confupdtype END IN ('c', 'n', 'd')
		    UNION ALL
		    SELECT i.inhrelid, w.deleted FROM pg_inherits i JOIN pg_class p ON p.oid = i.inhparent
		    WHERE i.inhparent = w.oid AND (p.relkind = 'p' OR $3)
		  ) x(oid, deleted)
		), own AS (
		  SELECT w.oid, t.tgname::text AS name, t.tgenabled::text AS enabled, false AS rule
		  FROM written w JOIN pg_trigger t ON t.tgrelid = w.oid JOIN pg_class c ON c.oid = w.oid
		  WHERE (NOT t.tgisinternal OR t.tgconstraint = 0 OR EXISTS (SELECT 1 FROM pg_constraint k WHERE k.oid = t.tgconstraint AND k.contype = 't'))
		    AND (t.tgtype & CASE WHEN w.deleted THEN 40 WHEN c.relispartition OR c.relkind = 'p' THEN 28 ELSE 16 END) <> 0
		  UNION
		  SELECT w.oid, r.rulename::text, r.ev_enabled::text, true
		  FROM written w JOIN pg_rewrite r ON r.ev_class = w.oid WHERE r.ev_type::text = CASE WHEN w.deleted THEN '4' ELSE '2' END
		)
		SELECT format('%I.%I', n.nspname, c.relname),
		  c.oid <> ALL (SELECT u.name::regclass::oid FROM unnest($1::text[] || $2::text[]) u(name)), own.name, own.enabled, own.rule
		FROM own JOIN pg_class c USING (oid) JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'p')
		ORDER BY 2, 1, 5, 3`, updated, deleted, heirs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Trigger
	for rows.Next() {
		var t Trigger
		if err := rows.Scan(&t.Table, &t.Elsewhere, &t.Name, &t.Enabled, &t.Rule); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// SetReplica sets the replica role for the rest of the transaction when this
// role may, inside a savepoint so a refusal does not abort the transaction.
func SetReplica(ctx context.Context, tx pgx.Tx) bool {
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

// state is the SQLSTATE of a database error and never any text from it.
func state(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code != "" {
		return "SQLSTATE " + pgErr.Code
	}
	return "refused"
}

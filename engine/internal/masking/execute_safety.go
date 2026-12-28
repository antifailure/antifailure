package masking

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// This file is what keeps masking from being stopped by a database's own rules,
// without ever letting one of them keep real data alive.
//
// Three things can get in the way of rewriting a row, and each is dealt with in
// the narrowest way that works:
//
//   - a trigger of the application's own on UPDATE (a guard on an append only
//     audit table refused the rewrite, fourth Posthouse proof P4-4): disabled by
//     name for the one transaction and put back exactly as it was;
//   - a rule of the application's own on UPDATE, which is the same guard written
//     the older way and fails worse: a rule that acts instead of the UPDATE
//     turns the rewrite into nothing with no error, and one that acts as well
//     copies the row as production had it into another table. Disabled and put
//     back with the triggers;
//   - a foreign key that points at a column being rewritten: it stays ENFORCED.
//     With ON UPDATE CASCADE the database rewrites the children, in the tables
//     of the plan and outside it, to the masked value; without it the rewrite is
//     refused before anything is written, naming the constraint, because the
//     alternative leaves the children holding the real value;
//   - a foreign key on a column being rewritten that no parent can match yet:
//     the replica role, only for such a table and only when the role may set it.
//
// session_replication_role = replica is never used for a table whose rewritten
// columns are referenced by a foreign key or that is the parent in a constraint
// with a cascading action: with it the cascade does not run, and the children
// keep what production had.

// foreignKey is one foreign key as pg_constraint describes it, single column or
// composite, wherever its tables are.
type foreignKey struct {
	name                      string
	childSchema, childTable   string
	childCols                 []string
	parentSchema, parentTable string
	parentCols                []string
	onUpdate, onDelete        string // pg_constraint confupdtype, confdeltype: a no action, r restrict, c cascade, n set null, d set default
	notValid                  bool
}

func (f foreignKey) child() string  { return f.childSchema + "." + f.childTable }
func (f foreignKey) parent() string { return f.parentSchema + "." + f.parentTable }

// readForeignKeys reads every foreign key in the database.
func readForeignKeys(ctx context.Context, conn *pgx.Conn) ([]foreignKey, error) {
	rows, err := conn.Query(ctx, `
		SELECT con.conname, cn.nspname, cc.relname,
		       (SELECT array_agg(a.attname ORDER BY k.ord)
		          FROM unnest(con.conkey) WITH ORDINALITY k(attnum, ord)
		          JOIN pg_attribute a ON a.attrelid = con.conrelid AND a.attnum = k.attnum),
		       pn.nspname, pc.relname,
		       (SELECT array_agg(a.attname ORDER BY k.ord)
		          FROM unnest(con.confkey) WITH ORDINALITY k(attnum, ord)
		          JOIN pg_attribute a ON a.attrelid = con.confrelid AND a.attnum = k.attnum),
		       con.confupdtype::text, con.confdeltype::text, NOT con.convalidated
		FROM pg_constraint con
		JOIN pg_class cc ON cc.oid = con.conrelid JOIN pg_namespace cn ON cn.oid = cc.relnamespace
		JOIN pg_class pc ON pc.oid = con.confrelid JOIN pg_namespace pn ON pn.oid = pc.relnamespace
		WHERE con.contype = 'f'
		ORDER BY cn.nspname, cc.relname, con.conname`)
	if err != nil {
		return nil, fmt.Errorf("masking: reading the foreign keys: %s", sqlState(err))
	}
	defer rows.Close()
	var out []foreignKey
	for rows.Next() {
		var f foreignKey
		if err := rows.Scan(&f.name, &f.childSchema, &f.childTable, &f.childCols,
			&f.parentSchema, &f.parentTable, &f.parentCols, &f.onUpdate, &f.onDelete, &f.notValid); err != nil {
			return nil, fmt.Errorf("masking: reading the foreign keys: %s", sqlState(err))
		}
		out = append(out, f)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("masking: reading the foreign keys: %s", sqlState(err))
	}
	return out, nil
}

// inheritance is one table that inherits from another, both as schema.table.
type inheritance struct {
	child, parent string
}

// readInheritance reads which tables inherit from which. A partition does too, and
// is listed with the rest.
func readInheritance(ctx context.Context, conn *pgx.Conn) ([]inheritance, error) {
	rows, err := conn.Query(ctx, `
		SELECT cn.nspname, cc.relname, pn.nspname, pc.relname
		FROM pg_inherits i
		JOIN pg_class cc ON cc.oid = i.inhrelid JOIN pg_namespace cn ON cn.oid = cc.relnamespace
		JOIN pg_class pc ON pc.oid = i.inhparent JOIN pg_namespace pn ON pn.oid = pc.relnamespace
		WHERE cc.relkind IN ('r', 'p', 'f')
		ORDER BY 1, 2, 3, 4`)
	if err != nil {
		return nil, fmt.Errorf("masking: reading which tables inherit: %s", sqlState(err))
	}
	defer rows.Close()
	var out []inheritance
	for rows.Next() {
		var child, parent Table
		if err := rows.Scan(&child.Schema, &child.Name, &parent.Schema, &parent.Name); err != nil {
			return nil, fmt.Errorf("masking: reading which tables inherit: %s", sqlState(err))
		}
		out = append(out, inheritance{child: child.String(), parent: parent.String()})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("masking: reading which tables inherit: %s", sqlState(err))
	}
	return out, nil
}

// rewrittenColumns is every column the plan rewrites, as schema.table -> column.
func rewrittenColumns(plan Plan) map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, tp := range plan.Tables {
		for _, a := range tp.Columns {
			if !a.Rewrites() {
				continue
			}
			t := tp.Table.String()
			if out[t] == nil {
				out[t] = map[string]bool{}
			}
			out[t][a.Column.Name] = true
		}
	}
	return out
}

func touches(rewritten map[string]map[string]bool, table string, cols []string) bool {
	for _, c := range cols {
		if rewritten[table][c] {
			return true
		}
	}
	return false
}

// prepareForeignKeys reads the foreign keys once, refuses a plan that would
// rewrite a referenced column the database will not cascade, and records which
// tables may and may not run under the replica role.
//
// It runs before the first write, so a refusal leaves the copy untouched.
func (e *Executor) prepareForeignKeys(ctx context.Context, conn *pgx.Conn, plan Plan) error {
	e.noReplica = map[string]string{}
	e.childSideRewrite = map[string]bool{}
	e.deferredKeys = nil
	e.deferredTables = map[string]bool{}
	e.fks = nil
	e.inherits = nil
	rewritten := rewrittenColumns(plan)
	if len(rewritten) == 0 {
		return nil
	}
	fks, err := readForeignKeys(ctx, conn)
	if err != nil {
		return err
	}
	e.fks = fks
	if e.inherits, err = readInheritance(ctx, conn); err != nil {
		return err
	}
	deferrable := map[string]bool{}
	if e.allowDeferred {
		deferrable = deferrableKeys(plan, fks)
	}
	for _, f := range fks {
		if touches(rewritten, f.parent(), f.parentCols) {
			switch {
			case f.onUpdate == "c":
				e.noReplica[f.parent()] = f.name
			case deferrable[f.key()]:
				// Masked with its child in one transaction; see execute_deferred.go.
			default:
				return fmt.Errorf("masking: %s is rewritten and the foreign key %s on %s (%s) references it with no ON UPDATE CASCADE, "+
					"so the database would refuse the update, and with foreign keys switched off the child rows would keep the real value; "+
					"stop rewriting the referenced column, or make the constraint ON UPDATE CASCADE on the copy",
					f.parent(), f.name, f.child(), strings.Join(f.childCols, ", "))
			}
		}
		if touches(rewritten, f.child(), f.childCols) {
			e.childSideRewrite[f.child()] = true
		}
		if f.onUpdate != "a" || f.onDelete != "a" {
			if _, set := e.noReplica[f.parent()]; !set && rewritten[f.parent()] != nil {
				e.noReplica[f.parent()] = f.name
			}
		}
	}
	for _, f := range fks {
		if deferrable[f.key()] {
			e.deferredKeys = append(e.deferredKeys, f)
			e.deferredTables[f.child()] = true
			e.deferredTables[f.parent()] = true
		}
	}
	return nil
}

// checkForeignKeys finds foreign keys masking broke, whichever way it ran.
//
// Every foreign key in the database is read from pg_constraint, single column or
// composite, and each one with a rewritten column on either side is checked,
// including children that are not in the plan at all: a child row whose key has
// no parent is either orphaned by a rewrite on one side, or still holds the value
// production had after the parent was rewritten. Both are the same test, rows
// with no parent. The error names the constraint and counts rows, never a value.
func (e *Executor) checkForeignKeys(ctx context.Context, conn *pgx.Conn, plan Plan) error {
	rewritten := rewrittenColumns(plan)
	if len(rewritten) == 0 {
		return nil
	}
	fks, err := readForeignKeys(ctx, conn)
	if err != nil {
		return err
	}
	var broken []string
	for _, f := range fks {
		if !touches(rewritten, f.parent(), f.parentCols) && !touches(rewritten, f.child(), f.childCols) {
			continue
		}
		var notNull, match []string
		for i, c := range f.childCols {
			notNull = append(notNull, "c."+quoteIdent(c)+" IS NOT NULL")
			match = append(match, "p."+quoteIdent(f.parentCols[i])+" = c."+quoteIdent(c))
		}
		q := fmt.Sprintf("SELECT count(*) FROM %s.%s c WHERE %s AND NOT EXISTS (SELECT 1 FROM %s.%s p WHERE %s)",
			quoteIdent(f.childSchema), quoteIdent(f.childTable), strings.Join(notNull, " AND "),
			quoteIdent(f.parentSchema), quoteIdent(f.parentTable), strings.Join(match, " AND "))
		var orphans int64
		if err := conn.QueryRow(ctx, q).Scan(&orphans); err != nil {
			return fmt.Errorf("masking: checking the foreign key %s on %s after masking: %s", f.name, f.child(), sqlState(err))
		}
		if orphans > 0 {
			broken = append(broken, fmt.Sprintf("%s on %s (%s) -> %s (%s), %d rows",
				f.name, f.child(), strings.Join(f.childCols, ", "), f.parent(), strings.Join(f.parentCols, ", "), orphans))
		}
	}
	if len(broken) > 0 {
		sort.Strings(broken)
		return fmt.Errorf("masking broke %d foreign keys, so some rows have no parent: %s. "+
			"Give the key and the column it references the same link, or the same transform on both sides",
			len(broken), strings.Join(broken, "; "))
	}
	return nil
}

// userTrigger is a trigger or a rule the application defined on a table, and
// how it was enabled.
type userTrigger struct {
	table string // quoted; the table written, a partition of it, or one its keys cascade into
	// elsewhere says that table is not the one being written.
	elsewhere bool
	name      string
	enabled   string // pg_trigger.tgenabled, pg_rewrite.ev_enabled: O origin, A always, D disabled, R replica
	// rule marks a rewrite rule. Postgres switches a rule on and off the way it
	// does a trigger, by name and with the same four states, and the replica
	// role silences both, so the two are suspended and put back together.
	rule bool
}

// fires reports whether it runs on a write, with or without the replica role.
// That role silences what is enabled in the ordinary way and nothing else.
func (t userTrigger) fires(replica bool) bool {
	if replica {
		return t.enabled == "A" || t.enabled == "R"
	}
	return t.enabled == "O" || t.enabled == "A"
}

// kind is the word ALTER TABLE takes for this, which is also what to call it.
func (t userTrigger) kind() string {
	if t.rule {
		return "RULE"
	}
	return "TRIGGER"
}

// describeLive names what is in the way of a rewrite, for a refusal.
func describeLive(live []userTrigger) string {
	var triggers, rules []string
	for _, t := range live {
		name := t.name
		if t.elsewhere {
			name += " on " + t.table
		}
		if t.rule {
			rules = append(rules, name)
			continue
		}
		triggers = append(triggers, name)
	}
	var parts []string
	if len(triggers) > 0 {
		parts = append(parts, "triggers that fire on UPDATE ("+strings.Join(triggers, ", ")+")")
	}
	if len(rules) > 0 {
		parts = append(parts, "rules that act on UPDATE ("+strings.Join(rules, ", ")+")")
	}
	return strings.Join(parts, " and ")
}

// suspendTriggers stops the application's own UPDATE triggers and rules from
// firing for the rest of the transaction, and returns what puts them back.
//
// They are disabled by name, and an ALTER TABLE inside the transaction
// is undone with it on any error, so nothing is left disabled by a failed chunk;
// on success the returned function re-enables each as it was (enabled, always)
// and verifyTriggers confirms from pg_trigger afterwards. The foreign key
// machinery is not touched: those are system triggers.
//
// A role that is not the table's owner cannot do that. The replica role is the
// fallback, and it is refused for a table whose columns are referenced or that
// has a cascading action, because it would stop the cascade; the error then names
// the constraint. A role that may do neither gets an error naming the triggers,
// not the trigger's own message.
func (e *Executor) suspendTriggers(ctx context.Context, tx pgx.Tx, tp TablePlan) (func(context.Context) error, error) {
	noop := func(context.Context) error { return nil }
	qualified := tp.Table.dialect().Qualify(tp.Table)
	table := tp.Table.String()

	// A column that must take a value no parent has yet (a foreign key column
	// being rewritten) cannot be written with the key enforced.
	// A table masked with its keys in one transaction never takes the replica role
	// (execute_deferred.go, condition 7).
	grouped := e.deferredTables[table]
	replica := false
	if e.childSideRewrite[table] && e.noReplica[table] == "" && !grouped {
		replica = trySetReplica(ctx, tx)
	}

	triggers, err := readUserTriggers(ctx, tx, qualified)
	if err != nil {
		return noop, fmt.Errorf("masking: reading the triggers of %s: %w", tp.Table, err)
	}
	var live []userTrigger
	for _, t := range triggers {
		if t.fires(replica) {
			live = append(live, t)
		}
	}
	if len(live) == 0 {
		return noop, nil
	}

	sp, err := tx.Begin(ctx)
	if err != nil {
		return noop, fmt.Errorf("masking: preparing to suspend the triggers of %s: %w", tp.Table, err)
	}
	var disableErr error
	for _, t := range live {
		if _, err := sp.Exec(ctx, "ALTER TABLE ONLY "+t.table+" DISABLE "+t.kind()+" "+quoteIdent(t.name)); err != nil {
			disableErr = err
			break
		}
	}
	if disableErr == nil {
		if err := sp.Commit(ctx); err != nil {
			return noop, fmt.Errorf("masking: suspending the triggers of %s: %w", tp.Table, err)
		}
		return func(ctx context.Context) error {
			for _, t := range live {
				enable := "ENABLE"
				switch t.enabled {
				case "A":
					enable = "ENABLE ALWAYS"
				case "R":
					enable = "ENABLE REPLICA"
				}
				if _, err := tx.Exec(ctx, "ALTER TABLE ONLY "+t.table+" "+enable+" "+t.kind()+" "+quoteIdent(t.name)); err != nil {
					return fmt.Errorf("masking: putting the triggers of %s back: %w", tp.Table, err)
				}
			}
			return nil
		}, nil
	}
	_ = sp.Rollback(ctx)

	inTheWay := describeLive(live)
	if grouped {
		return noop, fmt.Errorf("masking: %s has %s and this role may not disable them (%s); "+
			"a table masked with its keys in one transaction is never run under session_replication_role = replica, "+
			"so run masking as the table's owner", tp.Table, inTheWay, sqlState(disableErr))
	}
	if constraint := e.noReplica[table]; constraint != "" {
		return noop, fmt.Errorf("masking: %s has %s, this role may not disable them (%s), and "+
			"session_replication_role = replica is not used for it because the constraint %s cascades from it and replica mode would stop the cascade; "+
			"run masking as the table's owner", tp.Table, inTheWay, sqlState(disableErr), constraint)
	}
	if !replica && !grouped {
		var still []userTrigger
		for _, t := range triggers {
			if t.fires(true) {
				still = append(still, t)
			}
		}
		if len(still) > 0 {
			return noop, fmt.Errorf("masking: %s has %s, which session_replication_role = replica does not hold back, "+
				"and this role may not disable them (%s); run masking as the table's owner", tp.Table, describeLive(still), sqlState(disableErr))
		}
		if trySetReplica(ctx, tx) {
			return noop, nil
		}
	}
	return noop, fmt.Errorf("masking: %s has %s and this role may neither disable them "+
		"(%s) nor set session_replication_role, so the rows cannot be rewritten; run masking as the table's owner or a role that may set it",
		tp.Table, inTheWay, sqlState(disableErr))
}

// readUserTriggers reads the application's UPDATE triggers and rules on a table
// and how each is enabled, and those of every table that a write to this one
// writes to: its partitions, and the tables a foreign key cascades into (ON
// UPDATE CASCADE, SET NULL, SET DEFAULT). The database writes there by itself,
// and what fires there is given the old row.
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
// A rule is in pg_rewrite, where 2 is the event UPDATE. The rule that makes a
// view a view is on SELECT, so it is never one of these.
func readUserTriggers(ctx context.Context, q interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, qualified string) ([]userTrigger, error) {
	rows, err := q.Query(ctx, `
		WITH RECURSIVE written AS (
		  SELECT $1::regclass::oid AS oid
		  UNION
		  SELECT k.conrelid FROM written JOIN pg_constraint k
		    ON k.confrelid = written.oid OR k.confrelid IN (SELECT relid FROM pg_partition_tree(written.oid))
		  WHERE k.contype = 'f' AND k.confupdtype IN ('c', 'n', 'd')
		), tree AS (
		  SELECT oid FROM written
		  UNION
		  SELECT i.inhrelid FROM tree JOIN pg_class c ON c.oid = tree.oid AND c.relkind = 'p'
		                              JOIN pg_inherits i ON i.inhparent = tree.oid
		), own AS (
		  SELECT t.tgrelid AS oid, t.tgname::text AS name, t.tgenabled::text AS enabled, false AS rule
		  FROM pg_trigger t JOIN pg_class c ON c.oid = t.tgrelid
		  WHERE (NOT t.tgisinternal OR t.tgconstraint = 0 OR EXISTS (SELECT 1 FROM pg_constraint k WHERE k.oid = t.tgconstraint AND k.contype = 't'))
		    AND ((t.tgtype & 16) <> 0 OR (t.tgtype & 28) <> 0 AND (c.relispartition OR c.relkind = 'p'))
		  UNION ALL
		  SELECT ev_class, rulename::text, ev_enabled::text, true FROM pg_rewrite WHERE ev_type = '2'
		)
		SELECT format('%I.%I', n.nspname, c.relname), c.oid <> $1::regclass::oid, own.name, own.enabled, own.rule
		FROM tree JOIN own USING (oid) JOIN pg_class c USING (oid) JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'p')
		ORDER BY 2, 1, 5, 3`, qualified)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []userTrigger
	for rows.Next() {
		var t userTrigger
		if err := rows.Scan(&t.table, &t.elsewhere, &t.name, &t.enabled, &t.rule); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// verifyTriggers reads the table's triggers back from pg_trigger after the
// chunk committed and fails if any is in a different state than before.
func (e *Executor) verifyTriggers(ctx context.Context, conn *pgx.Conn, tp TablePlan, before []userTrigger) error {
	after, err := readUserTriggers(ctx, conn, tp.Table.dialect().Qualify(tp.Table))
	if err != nil {
		return fmt.Errorf("masking: reading the triggers of %s back: %s", tp.Table, sqlState(err))
	}
	// By table and by kind as well as by name: a trigger and a rule may share one,
	// and so may two partitions.
	key := func(t userTrigger) userTrigger { t.enabled = ""; return t }
	was := map[userTrigger]string{}
	for _, t := range before {
		was[key(t)] = t.enabled
	}
	for _, t := range after {
		if earlier := was[key(t)]; earlier != t.enabled {
			return fmt.Errorf("masking: the %s %s on %s was left in state %q after masking, and was %q before; it must be put back by hand",
				strings.ToLower(t.kind()), t.name, t.table, t.enabled, earlier)
		}
	}
	return nil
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

// sqlState is the SQLSTATE of a database error, or a fixed phrase, and never
// any text from it.
func sqlState(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code != "" {
		return "SQLSTATE " + pgErr.Code
	}
	return "refused"
}

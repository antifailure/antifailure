package masking

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/antifailure/antifailure/engine/internal/db/triggers"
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
//   - a foreign key at a table whose rows change their partition while they are
//     rewritten: refused before anything is written, where Postgres would run the
//     key's ON DELETE action for such a row (foreignKey.movedBy). A value can reach
//     that column, or one that a key points at, on its way through others
//     (keyreach.go);
//   - a foreign key on a column being rewritten that no parent can match yet:
//     the replica role, only for such a table and only when the role may set it.
//
// All of this is about a session in the ordinary role. A database or a login can
// have a setting that starts every session in the replica role, so each
// transaction leaves it first (leaveReplicaRole).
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
	// childRoot and parentRoot name the partitioned table, as schema.table, when the
	// key is declared on or points at one partition by itself. The rows there are
	// written by the plan of that table and by no plan under the partition's name.
	// Empty otherwise, and for the copies Postgres makes of one key for each
	// partition, because the key they are copied from says the same.
	childRoot, parentRoot string
	// copied marks such a copy. Its key says everything about the rows, and the copy
	// alone would find the rows of every other partition without a parent.
	copied bool
	// full marks MATCH FULL: a key that is NULL in part is refused, not left alone.
	full bool
	// movedBy are the columns of the parent that a rewrite cannot change without the
	// risk of losing the rows behind this key. They decide which partition a row is
	// in. A row that leaves the partition a key points at by itself is a DELETE for
	// that key on every version of Postgres. A key at the whole partitioned table
	// sees an UPDATE from 15 on, and a DELETE before.
	movedBy []string
	// childOnly and parentOnly are ONLY for a table without partitions. A foreign key
	// says nothing about the rows of tables that inherit from one.
	childOnly, parentOnly string
	// childFrom is that table, quoted for a query, and childPart the number of the
	// partition, when the key is declared on one partition.
	childFrom, childPart string
	// childID is the number of the table whose plan writes the child side, address the
	// columns its rows are found by, and filled those of the key that are never NULL there.
	childID         string
	address, filled []string
	// off says that the database does not enforce the key, for the whole table or for one
	// partition it points at: its triggers are switched off there. Nothing then carries a
	// value to the rows behind it. A partition on the child side whose check alone is off
	// counts as notValid: the value still arrives, and a row there can have no parent.
	off bool
	// unseen says that this login cannot read every row on both sides, so it cannot
	// check the key itself.
	unseen bool
}

// loose reports a key that can have rows without a parent before the run.
func (f foreignKey) loose() bool { return f.notValid || f.off }

// orphans is the query for the rows that the key says have a parent and that have none.
func (f foreignKey) orphans(what string) string {
	var notNull, match []string
	for i, c := range f.childCols {
		notNull = append(notNull, "c."+quoteIdent(c)+" IS NOT NULL")
		match = append(match, "p."+quoteIdent(f.parentCols[i])+" = c."+quoteIdent(c))
	}
	held := " AND "
	if f.full {
		held = " OR "
	}
	return fmt.Sprintf("SELECT %s FROM %s%s c WHERE (%s) AND NOT EXISTS (SELECT 1 FROM %s%s p WHERE %s)", what,
		f.childOnly, qualifiedName(f.childSchema, f.childTable), strings.Join(notNull, held),
		f.parentOnly, qualifiedName(f.parentSchema, f.parentTable), strings.Join(match, " AND "))
}

func (f foreignKey) child() string  { return f.childSchema + "." + f.childTable }
func (f foreignKey) parent() string { return f.parentSchema + "." + f.parentTable }

// childPlan and parentPlan name the table whose plan writes that side.
func (f foreignKey) childPlan() string  { return cmp.Or(f.childRoot, f.child()) }
func (f foreignKey) parentPlan() string { return cmp.Or(f.parentRoot, f.parent()) }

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
		       con.confupdtype::text, con.confdeltype::text,
		       /* A partition that does not check its rows can hold some without a parent. */
		       NOT con.convalidated OR EXISTS (SELECT 1 FROM pg_trigger t WHERE t.tgconstraint = ANY (copies.oids) AND t.tgconstraint <> con.oid
		         AND t.tgenabled NOT IN ('O', 'A') AND t.tgfoid IN ('"RI_FKey_check_ins"'::regproc, '"RI_FKey_check_upd"'::regproc)),
		       CASE WHEN cc.relispartition AND con.conparentid = 0 THEN
		         (SELECT n.nspname || '.' || r.relname FROM pg_class r JOIN pg_namespace n ON n.oid = r.relnamespace WHERE r.oid = pg_partition_root(cc.oid)) ELSE '' END,
		       CASE WHEN pc.relispartition AND con.conparentid = 0 THEN
		         (SELECT n.nspname || '.' || r.relname FROM pg_class r JOIN pg_namespace n ON n.oid = r.relnamespace WHERE r.oid = pg_partition_root(pc.oid)) ELSE '' END,
		       CASE WHEN con.conparentid = 0 AND (pc.relispartition OR pc.relkind = 'p' AND current_setting('server_version_num')::int < 150000) THEN ARRAY(
		         SELECT DISTINCT a.attname::text FROM pg_partitioned_table pt JOIN pg_attribute a ON a.attrelid = pt.partrelid AND a.attnum > 0 AND NOT a.attisdropped
		         WHERE pt.partrelid IN (SELECT relid FROM pg_partition_ancestors(pc.oid) UNION SELECT relid FROM pg_partition_tree(pc.oid))
		           /* A column inside an expression is not in partattrs, and depends on its table. */
		           AND (a.attnum = ANY (pt.partattrs) OR EXISTS (SELECT 1 FROM pg_depend d WHERE d.classid = 'pg_class'::regclass AND d.objid = pt.partrelid AND d.objsubid = a.attnum
		             AND d.refclassid = 'pg_class'::regclass AND d.refobjid = pt.partrelid AND d.refobjsubid = 0 AND d.deptype = 'i'))) ELSE '{}' END,
		       con.conparentid <> 0, con.confmatchtype = 'f',
		       CASE WHEN cc.relkind = 'p' THEN '' ELSE 'ONLY ' END, CASE WHEN pc.relkind = 'p' THEN '' ELSE 'ONLY ' END,
		       CASE WHEN cc.relispartition AND con.conparentid = 0 THEN
		         (SELECT format('%I.%I', n.nspname, r.relname) FROM pg_class r JOIN pg_namespace n ON n.oid = r.relnamespace WHERE r.oid = pg_partition_root(cc.oid)) ELSE '' END,
		       CASE WHEN cc.relispartition AND con.conparentid = 0 THEN con.conrelid::oid::text ELSE '' END,
		       w.oid::text,
		       COALESCE((SELECT array_agg(a.attname::text) FROM pg_index i JOIN pg_attribute a ON a.attrelid = i.indrelid AND a.attnum = ANY (i.indkey)
		         WHERE i.indrelid = w.oid AND i.indisprimary), '{tableoid,ctid}'),
		       ARRAY(SELECT a.attname::text FROM pg_attribute a WHERE a.attrelid = w.oid AND a.attnotnull
		         AND a.attname IN (SELECT o.attname FROM pg_attribute o WHERE o.attrelid = cc.oid AND o.attnum = ANY (con.conkey))
		         /* Postgres 18 has NOT NULL constraints that are not valid. */
		         AND NOT EXISTS (SELECT 1 FROM pg_constraint n WHERE n.conrelid = w.oid AND n.contype = 'n' AND NOT n.convalidated AND a.attnum = ANY (n.conkey))),
		       /* conenforced is new in Postgres 18. */
		       COALESCE(to_jsonb(con)->>'conenforced', 'true') <> 'true' OR EXISTS (
		         SELECT 1 FROM pg_trigger t WHERE t.tgconstraint = ANY (copies.oids) AND t.tgenabled NOT IN ('O', 'A')
		           AND (t.tgconstraint = con.oid OR t.tgfoid NOT IN ('"RI_FKey_check_ins"'::regproc, '"RI_FKey_check_upd"'::regproc))),
		       EXISTS (SELECT 1 FROM (VALUES (cc.oid, cn.oid, con.conkey), (pc.oid, pn.oid, con.confkey)) side(rel, ns, cols)
		         WHERE NOT has_schema_privilege(side.ns, 'USAGE') OR row_security_active(side.rel)
		           OR NOT has_table_privilege(side.rel, 'SELECT') AND EXISTS (
		             SELECT 1 FROM unnest(side.cols) c(attnum) WHERE NOT has_column_privilege(side.rel, c.attnum, 'SELECT')))
		FROM pg_constraint con
		JOIN pg_class cc ON cc.oid = con.conrelid JOIN pg_namespace cn ON cn.oid = cc.relnamespace
		JOIN pg_class pc ON pc.oid = con.confrelid JOIN pg_namespace pn ON pn.oid = pc.relnamespace
		CROSS JOIN LATERAL (SELECT CASE WHEN cc.relispartition THEN pg_partition_root(cc.oid)::oid ELSE cc.oid END) w(oid)
		/* The key and every copy of it for a partition, however deep. Each copy has triggers of
		   its own, and ALTER TABLE ... DISABLE TRIGGER ALL on a partition stops only those. */
		CROSS JOIN LATERAL (WITH RECURSIVE copy(oid) AS (
		  SELECT con.oid UNION ALL SELECT below.oid FROM copy JOIN pg_constraint below ON below.conparentid = copy.oid)
		  SELECT array_agg(copy.oid) FROM copy) copies(oids)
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
			&f.parentSchema, &f.parentTable, &f.parentCols, &f.onUpdate, &f.onDelete, &f.notValid,
			&f.childRoot, &f.parentRoot, &f.movedBy, &f.copied, &f.full, &f.childOnly, &f.parentOnly, &f.childFrom, &f.childPart, &f.childID, &f.address, &f.filled, &f.off, &f.unseen); err != nil {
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
	partition     bool
}

// heirsOf is every table that inherits from a table, however far down. Partitions are
// left out: their rows are the table's own, and its keys hold for them.
func heirsOf(all []inheritance) map[string][]string {
	out := map[string][]string{}
	for _, i := range all {
		if i.partition {
			continue
		}
		seen := map[string]bool{}
		var up func(string)
		up = func(parent string) {
			if seen[parent] {
				return
			}
			seen[parent] = true
			out[parent] = append(out[parent], i.child)
			for _, j := range all {
				if j.child == parent && !j.partition {
					up(j.parent)
				}
			}
		}
		up(i.parent)
	}
	return out
}

// readInheritance reads which tables inherit from which. A partition does too, and
// is listed with the rest.
func readInheritance(ctx context.Context, conn *pgx.Conn) ([]inheritance, error) {
	rows, err := conn.Query(ctx, `
		SELECT cn.nspname, cc.relname, pn.nspname, pc.relname, cc.relispartition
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
		var partition bool
		if err := rows.Scan(&child.Schema, &child.Name, &parent.Schema, &parent.Name, &partition); err != nil {
			return nil, fmt.Errorf("masking: reading which tables inherit: %s", sqlState(err))
		}
		out = append(out, inheritance{child: child.String(), parent: parent.String(), partition: partition})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("masking: reading which tables inherit: %s", sqlState(err))
	}
	return out, nil
}

// detachedPart is a partition that an ALTER TABLE ... DETACH PARTITION ... CONCURRENTLY
// has not finished with. Postgres still lists it as a partition, so it is no table of its
// own in the catalog, and a statement on the partitioned table no longer reaches its rows.
// An ALTER that was cancelled leaves it like that until somebody finishes it.
type detachedPart struct{ name, finish string }

// readDetaching reads those, by the partitioned table at the top, as schema.table.
func readDetaching(ctx context.Context, conn *pgx.Conn) (map[string][]detachedPart, error) {
	// inhdetachpending is new in Postgres 14.
	rows, err := conn.Query(ctx, `
		SELECT rn.nspname || '.' || r.relname, pn.nspname || '.' || p.relname,
		       format('ALTER TABLE %I.%I DETACH PARTITION %I.%I FINALIZE', un.nspname, u.relname, pn.nspname, p.relname)
		FROM pg_inherits i
		JOIN pg_class p ON p.oid = i.inhrelid JOIN pg_namespace pn ON pn.oid = p.relnamespace
		JOIN pg_class u ON u.oid = i.inhparent JOIN pg_namespace un ON un.oid = u.relnamespace
		JOIN pg_class r ON r.oid = pg_partition_root(u.oid)::oid JOIN pg_namespace rn ON rn.oid = r.relnamespace
		WHERE to_jsonb(i)->>'inhdetachpending' = 'true'
		ORDER BY 1, 2`)
	if err != nil {
		return nil, fmt.Errorf("masking: reading the partitions that are being detached: %s", sqlState(err))
	}
	defer rows.Close()
	out := map[string][]detachedPart{}
	for rows.Next() {
		var root string
		var part detachedPart
		if err := rows.Scan(&root, &part.name, &part.finish); err != nil {
			return nil, fmt.Errorf("masking: reading the partitions that are being detached: %s", sqlState(err))
		}
		out[root] = append(out[root], part)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("masking: reading the partitions that are being detached: %s", sqlState(err))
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
	e.atOnce, e.keyMoves, e.orphansBefore = nil, nil, nil
	e.fks = nil
	e.notLooked, e.noneLeftOut = map[columnRef]bool{}, map[columnRef]bool{}
	e.written.Clear()
	e.computed = nil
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
	computed, err := readComputed(ctx, conn)
	if err != nil {
		return err
	}
	e.computed = computed
	if e.orphansBefore, err = countOrphans(ctx, conn, fks, reachOf(rewritten, keyEdges(fks), computed)); err != nil {
		return err
	}
	detaching, err := readDetaching(ctx, conn)
	if err != nil {
		return err
	}
	facts := keyFacts{
		detaching: detaching,
		keys:      keyEdges(fks), computed: computed, heirs: heirsOf(e.inherits), together: deferrable,
		mayUseReplica: slices.ContainsFunc(fks, func(f foreignKey) bool { return f.unseen }) && mayUseReplica(ctx, conn),
		anyRow: func(q string) bool {
			// What cannot be read is not known to be safe.
			one := false
			err := conn.QueryRow(ctx, "SELECT EXISTS ("+q+")").Scan(&one)
			return one || err != nil
		},
		direct: func(to, _ columnRef) bool { return masksUnreached(plan, to) },
		blind:  func(to columnRef) { e.notLooked[to] = true },
		spare:  func(to columnRef) { e.noneLeftOut[to] = true },
	}
	found := obstacles(rewritten, facts)
	if len(found) > 0 {
		return errors.New(nothingWritten + found[0].why)
	}
	e.atOnce, e.keyMoves = selfReach(rewritten, plan, keyEdges(fks), computed)
	e.wroteInReplica = &sync.Map{}
	for _, f := range fks {
		parent := f.parentPlan()
		if touches(rewritten, parent, f.parentCols) {
			switch {
			case f.onUpdate == "c":
				e.noReplica[parent] = f.name
			case deferrable[f.key()]:
				// Masked with its child in one transaction; see execute_deferred.go.
			default:
				return fmt.Errorf("masking: %s is rewritten and the foreign key %s on %s (%s) references it with no ON UPDATE CASCADE, "+
					"so the database would refuse the update, and with foreign keys switched off the child rows would keep the real value. %s",
					f.parent(), f.name, f.child(), strings.Join(f.childCols, ", "), notCarriedAdvice)
			}
		}
		if touches(rewritten, f.childPlan(), f.childCols) {
			e.childSideRewrite[f.childPlan()] = true
		}
		if f.onUpdate != "a" || f.onDelete != "a" {
			if _, set := e.noReplica[parent]; !set && (rewritten[parent] != nil || slices.ContainsFunc(plan.Unreached, func(tp TablePlan) bool { return tp.Table.String() == parent })) {
				e.noReplica[parent] = f.name
			}
		}
	}
	for _, f := range fks {
		if deferrable[f.key()] {
			e.deferredKeys = append(e.deferredKeys, f)
			e.deferredTables[f.childPlan()] = true
			e.deferredTables[f.parentPlan()] = true
		}
	}
	return nil
}

// checkForeignKeys finds foreign keys masking broke, whichever way it ran.
//
// Every foreign key in the database is read from pg_constraint, single column or
// composite, and each one with a column on either side that the run changed is checked,
// whatever changed it (reach) and whichever role wrote it, including children that
// are not in the plan at all: a child row whose key has no parent is either orphaned
// by a rewrite on one side, or still holds the value production had after the parent
// was rewritten. Both are the same test, rows with no parent. The error names the
// constraint and counts rows, never a value.
func (e *Executor) checkForeignKeys(ctx context.Context, conn *pgx.Conn, plan Plan) error {
	rewritten := rewrittenColumns(plan)
	if len(rewritten) == 0 {
		return nil
	}
	fks, err := readForeignKeys(ctx, conn)
	if err != nil {
		return err
	}
	computed, err := readComputed(ctx, conn)
	if err != nil {
		return err
	}
	changes, own := reachOf(rewritten, keyEdges(fks), computed), reachOf(rewritten, nil, computed)
	var broken []string
	for _, f := range fks {
		if f.copied || !changes.touches(f.childPlan(), f.childCols) &&
			!changes.touches(f.parentPlan(), f.parentCols) && !changes.touches(f.parentPlan(), f.movedBy) {
			continue
		}
		if f.unseen && !f.loose() && (!e.inReplica(f.childPlan()) || !own.touches(f.childPlan(), f.childCols)) {
			// The database enforced it on every write, and this login cannot look.
			continue
		}
		var orphans int64
		if err := conn.QueryRow(ctx, f.orphans("count(*)")).Scan(&orphans); err != nil {
			return fmt.Errorf("masking: checking the foreign key %s on %s after masking: %s", f.name, f.child(), sqlState(err))
		}
		// A row that had no parent before is masked by a rule of its own (obstacles).
		if orphans -= e.orphansBefore[f.key()]; orphans > 0 {
			broken = append(broken, fmt.Sprintf("%s on %s (%s) -> %s (%s), %d rows",
				f.name, f.child(), strings.Join(f.childCols, ", "), f.parent(), strings.Join(f.parentCols, ", "), orphans))
		}
	}
	// A key says nothing about a row that it does not hold for. Those are masked by a write
	// of their own, or the run was refused, unless the database changed since.
	facts := keyFacts{keys: keyEdges(fks)}
	for _, k := range facts.keys {
		for i, c := range k.childCols {
			if _, carried := changes[k.child][c]; !carried || !k.follows() || !changes.touches(k.parent, k.parentCols[i:i+1]) ||
				rewritten[k.child][c] || e.notLooked[columnRef{k.child, c}] ||
				masksUnreached(plan, columnRef{k.child, c}) && !e.noneLeftOut[columnRef{k.child, c}] {
				continue
			}
			where, _ := facts.unheld(changes, k.child, c)
			if where == "" {
				continue
			}
			var missed bool
			if err := conn.QueryRow(ctx, "SELECT EXISTS ("+k.fk.unheldRows(where)+")").Scan(&missed); err != nil {
				return fmt.Errorf("masking: checking the rows of %s that %s does not hold for: %s", k.child, k.name, sqlState(err))
			}
			if missed {
				return fmt.Errorf("masking: %s.%s has rows that the foreign key %s does not hold for, so they keep the real value. "+
					"Give the column a rule of its own, and mask a new copy", k.child, c, k.name)
			}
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

func masksUnreached(plan Plan, column columnRef) bool {
	return slices.ContainsFunc(plan.Unreached, func(tp TablePlan) bool {
		return tp.Table.String() == column.table && tp.Columns[0].Column.Name == column.column
	})
}

// maskUnreached writes the rows that a masked value should have reached through a foreign
// key that does not hold for them. It comes after the tables, because a key with another
// action can empty a column on the way, and the row then belongs here too. The database
// does not check these rows against that key, so they are written like any other.
func (e *Executor) maskUnreached(ctx context.Context, conn *pgx.Conn, plan Plan, res *Result) error {
	facts := keyFacts{keys: keyEdges(e.fks)}
	changes := reachOf(rewrittenColumns(plan), facts.keys, e.computed)
	for _, c := range slices.SortedFunc(maps.Keys(e.notLooked), func(a, b columnRef) int {
		return cmp.Or(cmp.Compare(a.table, b.table), cmp.Compare(a.column, b.column))
	}) {
		res.NotLooked = append(res.NotLooked, c.table+"."+c.column)
	}
	for _, tp := range plan.Unreached {
		at := columnRef{tp.Table.String(), tp.Columns[0].Column.Name}
		if tp.where, _ = facts.unheld(changes, at.table, at.column); tp.where == "" || e.notLooked[at] || e.noneLeftOut[at] {
			continue
		}
		rows, _, err := e.applyChunk(ctx, conn, tp, nil)
		res.Rows += rows
		if err != nil {
			return interruption(ctx, err, tp.Table.String(), res.Rows, false)
		}
	}
	return nil
}

// countOrphans counts the rows without a parent that a key had before the run. Only a
// key that is not valid, or not enforced, can have any.
func countOrphans(ctx context.Context, conn *pgx.Conn, fks []foreignKey, changes reach) (map[string]int64, error) {
	out := map[string]int64{}
	for _, f := range fks {
		if f.copied || !f.loose() || f.unseen || !changes.touches(f.childPlan(), f.childCols) && !changes.touches(f.parentPlan(), f.parentCols) {
			continue
		}
		var n int64
		if err := conn.QueryRow(ctx, f.orphans("count(*)")).Scan(&n); err != nil {
			return nil, fmt.Errorf("masking: checking the foreign key %s on %s before masking: %s", f.name, f.child(), sqlState(err))
		}
		out[f.key()] = n
	}
	return out, nil
}

// mayUseReplica reports whether this login may take the replica role. It asks the
// database by doing it, because a hosted one can allow it without the privilege.
func mayUseReplica(ctx context.Context, conn *pgx.Conn) bool {
	tx, err := conn.Begin(ctx)
	if err != nil {
		return true
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	return triggers.SetReplica(ctx, tx)
}

// takeReplica is triggers.SetReplica for a planned table, and remembers it: no key of
// that table was enforced then.
func (e *Executor) takeReplica(ctx context.Context, tx pgx.Tx, table string) bool {
	if !triggers.SetReplica(ctx, tx) {
		return false
	}
	if e.wroteInReplica != nil {
		e.wroteInReplica.Store(table, true)
	}
	return true
}

func (e *Executor) inReplica(table string) bool {
	if e.wroteInReplica == nil {
		return true
	}
	_, ok := e.wroteInReplica.Load(table)
	return ok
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
	if err := leaveReplicaRole(ctx, tx); err != nil {
		return noop, err
	}

	// A column that must take a value no parent has yet (a foreign key column
	// being rewritten) cannot be written with the key enforced.
	// A table masked with its keys in one transaction never takes the replica role
	// (execute_deferred.go, condition 7).
	grouped := e.deferredTables[table]
	replica := false
	if e.childSideRewrite[table] && e.noReplica[table] == "" && !grouped {
		replica = e.takeReplica(ctx, tx, table)
	}

	found, err := readUserTriggers(ctx, tx, qualified)
	if err != nil {
		return noop, fmt.Errorf("masking: reading the triggers of %s: %w", tp.Table, err)
	}
	live := triggers.Firing(found, replica)
	if len(live) == 0 {
		return noop, nil
	}

	putBack, disableErr, err := triggers.Disable(ctx, tx, live)
	if err != nil {
		return noop, fmt.Errorf("masking: suspending the triggers of %s: %w", tp.Table, err)
	}
	if disableErr == nil {
		return func(ctx context.Context) error {
			if err := putBack(ctx); err != nil {
				return fmt.Errorf("masking: putting the triggers of %s back: %w", tp.Table, err)
			}
			return nil
		}, nil
	}

	inTheWay := triggers.Describe(live, "UPDATE")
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
		if still := triggers.Firing(found, true); len(still) > 0 {
			return noop, fmt.Errorf("masking: %s has %s, which session_replication_role = replica does not hold back, "+
				"and this role may not disable them (%s); run masking as the table's owner", tp.Table, triggers.Describe(still, "UPDATE"), sqlState(disableErr))
		}
		if e.takeReplica(ctx, tx, table) {
			return noop, nil
		}
	}
	return noop, fmt.Errorf("masking: %s has %s and this role may neither disable them "+
		"(%s) nor set session_replication_role, so the rows cannot be rewritten; run masking as the table's owner or a role that may set it",
		tp.Table, inTheWay, sqlState(disableErr))
}

// readUserTriggers reads the application's UPDATE triggers and rules on a table
// and how each is enabled, and those of every table that a write to this one
// writes to.
func readUserTriggers(ctx context.Context, q triggers.Querier, qualified string) ([]triggers.Trigger, error) {
	return triggers.Read(ctx, q, []string{qualified}, nil, false)
}

// verifyTriggers reads the table's triggers back from pg_trigger after the
// chunk committed and fails if any is in a different state than before.
func (e *Executor) verifyTriggers(ctx context.Context, conn *pgx.Conn, tp TablePlan, before []triggers.Trigger) error {
	after, err := readUserTriggers(ctx, conn, tp.Table.dialect().Qualify(tp.Table))
	if err != nil {
		return fmt.Errorf("masking: reading the triggers of %s back: %s", tp.Table, sqlState(err))
	}
	// By table and by kind as well as by name: a trigger and a rule may share one,
	// and so may two partitions.
	key := func(t triggers.Trigger) triggers.Trigger { t.Enabled = ""; return t }
	was := map[triggers.Trigger]string{}
	for _, t := range before {
		was[key(t)] = t.Enabled
	}
	for _, t := range after {
		if earlier := was[key(t)]; earlier != t.Enabled {
			return fmt.Errorf("masking: the %s %s on %s was left in state %q after masking, and was %q before; it must be put back by hand",
				strings.ToLower(t.Kind()), t.Name, t.Table, t.Enabled, earlier)
		}
	}
	return nil
}

// nothingWritten begins the error of a run that stopped before its first write.
const nothingWritten = "masking: nothing was written: "

// leaveReplicaRole puts the transaction into the ordinary role when a setting of
// the database or the login started the session in the replica role
// (triggers.LeaveReplica). The setting itself stays, and applies again afterwards.
func leaveReplicaRole(ctx context.Context, tx pgx.Tx) error {
	if err := triggers.LeaveReplica(ctx, tx); err != nil {
		return fmt.Errorf(nothingWritten+"%w", err)
	}
	return nil
}

// refuseReplicaSession asks before the first write whether every transaction of
// the run will be able to leave the replica role. It changes nothing.
func refuseReplicaSession(ctx context.Context, conn *pgx.Conn) error {
	var role string
	if err := conn.QueryRow(ctx, "SELECT current_setting('session_replication_role')").Scan(&role); err != nil {
		return fmt.Errorf("masking: reading session_replication_role: %s", sqlState(err))
	}
	if role != "replica" {
		return nil
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("masking: reading session_replication_role: %s", sqlState(err))
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	return leaveReplicaRole(ctx, tx)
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

package masking

import (
	"context"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/antifailure/antifailure/engine/internal/db/triggers"
)

// Foreign keys masked together, in one transaction.
//
// A foreign key with no ON UPDATE CASCADE cannot be satisfied while its parent and
// its child are rewritten in separate statements: the parent update is refused
// while a child still holds the old value, and with the check switched off the
// child keeps the real value. When both columns are rewritten by the same keyed
// transform with the same Link, the parent and the child map to the same masked
// value, so the two tables can be rewritten in one transaction in which the key is
// deferred and checked before that transaction commits. The key stays enforced.
//
// The conditions, and the test that fails when each is broken:
//
//  1. Opt in only. ExecutorOptions.AllowDeferredKeys is false by default, and with
//     it false the refusal is the one it always was.
//     TestDeferredKeysRefusedWithoutTheOption.
//  2. ON UPDATE NO ACTION only. RESTRICT, SET NULL and SET DEFAULT change children
//     when the statement runs, so they keep the refusal.
//     TestDeferredKeysRefuseWhatCannotBeDeferred (restrict, set null).
//  3. A single column on both sides. A composite key keeps the refusal.
//     TestDeferredKeysRefuseWhatCannotBeDeferred (composite).
//  4. Both columns rewritten with the same transform name and the same non-empty
//     Link. TestDeferredKeysRefuseWhatCannotBeDeferred (different transform) and
//     TestDeferredKeysRefuseADifferentLink (the link case, which must stay refused).
//  5. The child column is not itself the referenced column of another key (a chain
//     is refused, not grouped), and a table in a group takes no rewritten child side
//     key outside the group, because that key would be checked row by row and the
//     rewrite would fail partway. TestDeferredKeysRefuseAChainOrAStrayKey.
//  6. A group is applied in one transaction on the one connection. Each key is
//     deferred only inside it and put back to its recorded definition before the
//     commit, and that definition is compared byte for byte. A failure anywhere
//     rolls back the data and the constraint change together.
//     TestDeferredKeysHappyPath, TestDeferredKeysKeepTheirDefinitionExactly,
//     TestDeferredKeysRollBackTheDefinitionWithTheData, TestDeferredKeysAreOneTransaction.
//  7. A group table is never run under session_replication_role = replica. The
//     trigger suspension and the replica fallback both skip group tables.
//     TestDeferredKeysNeverUseTheReplicaRole.
//  8. No checkpoint is written for a group, and a group is never resumed: its
//     tables are skipped by the table loop and it always rewrites from its start.
//     TestDeferredKeysHappyPath (a checkpointer that would be asked to resume).

// deferredGroup is tables joined by deferred foreign keys. The group is one unit:
// it is rewritten completely or not at all.
type deferredGroup struct {
	tables []TablePlan
	keys   []foreignKey
}

// constraintState is a foreign key's definition and deferrability as Postgres
// reports them, which is what the group must hand back unchanged.
type constraintState struct {
	key        foreignKey
	def        string
	deferrable bool
	deferred   bool
}

func (f foreignKey) key() string { return f.child() + "." + f.name }

// assignedColumns is the rewrite each rewritten column gets, as table -> column.
func assignedColumns(plan Plan) map[string]map[string]Assignment {
	out := map[string]map[string]Assignment{}
	for _, tp := range plan.Tables {
		t := tp.Table.String()
		for _, a := range tp.Columns {
			if out[t] == nil {
				out[t] = map[string]Assignment{}
			}
			out[t][a.Column.Name] = a
		}
	}
	return out
}

// deferrableKeys returns the keys that may be masked together with their tables,
// keyed by foreignKey.key(). The rule is deferrableEdges, which the planner calls
// too; condition 1 is the caller's.
func deferrableKeys(plan Plan, fks []foreignKey) map[string]bool {
	return deferrableEdges(keyEdges(fks), assignedColumns(plan))
}

// keyEdges is every key as the rules see it. A copy that Postgres makes of one for a
// partition is left out: it is deferred, followed and moved with the key itself.
func keyEdges(fks []foreignKey) []deferEdge {
	edges := make([]deferEdge, 0, len(fks))
	for _, f := range fks {
		if !f.copied {
			edges = append(edges, f.edge())
		}
	}
	return edges
}

// deferredGroups joins the deferred keys' tables into connected groups, in the
// order the plan lists them.
func (e *Executor) deferredGroups(plan Plan) []deferredGroup {
	if len(e.deferredKeys) == 0 {
		return nil
	}
	parent := map[string]string{}
	var find func(string) string
	find = func(t string) string {
		p, seen := parent[t]
		if !seen {
			parent[t] = t
			return t
		}
		if p == t {
			return t
		}
		r := find(p)
		parent[t] = r
		return r
	}
	for _, f := range e.deferredKeys {
		c, p := find(f.childPlan()), find(f.parentPlan())
		parent[c] = p
	}

	index := map[string]int{}
	var groups []deferredGroup
	for _, tp := range plan.Tables {
		name := tp.Table.String()
		if !e.deferredTables[name] {
			continue
		}
		r := find(name)
		i, seen := index[r]
		if !seen {
			i = len(groups)
			index[r] = i
			groups = append(groups, deferredGroup{})
		}
		groups[i].tables = append(groups[i].tables, tp)
	}
	for _, f := range e.deferredKeys {
		i := index[find(f.childPlan())]
		groups[i].keys = append(groups[i].keys, f)
	}
	return groups
}

// applyDeferredGroup rewrites one group in one transaction on conn.
//
// The order of the steps is forced by Postgres. Deferring a key and suspending
// triggers must happen before the first write, because ALTER TABLE is refused on a
// table with pending deferred checks. The keys are checked, then put back, before
// the commit, for the same reason: putting a key back is an ALTER too. The check
// before the commit is still inside the transaction, so a failure rolls back the
// data and the constraint change together.
//
// It returns the rows rewritten. On error nothing is written and the rows are 0.
func (e *Executor) applyDeferredGroup(ctx context.Context, conn *pgx.Conn, g deferredGroup) (int64, error) {
	names := groupNames(g)
	tx, err := conn.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("masking: starting a transaction for %s: %s", names, sqlState(err))
	}
	defer func() { _ = tx.Rollback(ctx) }()

	before, err := readConstraintStates(ctx, tx, g.keys)
	if err != nil {
		return 0, err
	}
	for _, s := range before {
		if _, err := tx.Exec(ctx, alterConstraintSQL(s.key, "DEFERRABLE INITIALLY DEFERRED")); err != nil {
			return 0, fmt.Errorf("masking: deferring the foreign key %s on %s: %s", s.key.name, s.key.child(), sqlState(err))
		}
	}

	triggers, restoreTriggers, err := e.suspendGroupTriggers(ctx, tx, g.tables)
	if err != nil {
		return 0, err
	}

	var rows int64
	for _, tp := range g.tables {
		n, err := e.rewriteWhole(ctx, tx, tp)
		if err != nil {
			return 0, err
		}
		rows += n
		// Reported inside the transaction, as each table is finished. A caller that
		// needs the commit reads the database after Apply returns, and a rollback
		// takes these rows back.
		e.emit(Progress{Table: tp.Table.String(), Rows: n, Total: tp.Rows(), Finished: true})
	}

	// Every deferred check runs here, while the transaction can still be rolled
	// back. Postgres refuses the ALTER that puts a key back while checks are pending.
	if e.beforeKeyCheck != nil {
		if err := e.beforeKeyCheck(ctx, tx); err != nil {
			return 0, fmt.Errorf("masking: the test hook before the key check failed for %s (%s)", names, sqlState(err))
		}
	}
	if _, err := tx.Exec(ctx, "SET CONSTRAINTS ALL IMMEDIATE"); err != nil {
		return 0, fmt.Errorf("masking: the foreign keys of %s did not hold after rewriting, so nothing was written (%s)",
			names, sqlState(err))
	}
	if err := restoreTriggers(ctx); err != nil {
		return 0, err
	}
	for _, s := range before {
		if _, err := tx.Exec(ctx, alterConstraintSQL(s.key, restoreMode(s))); err != nil {
			return 0, fmt.Errorf("masking: putting the foreign key %s on %s back: %s", s.key.name, s.key.child(), sqlState(err))
		}
	}
	if err := verifyConstraints(ctx, tx, before); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("masking: committing the rewrite of %s, so nothing was written (%s)", names, sqlState(err))
	}
	for _, tp := range g.tables {
		if states := triggers[tp.Table.String()]; len(states) > 0 {
			if err := e.verifyTriggers(ctx, conn, tp, states); err != nil {
				return 0, err
			}
		}
	}
	return rows, nil
}

// rewriteWhole rewrites every row of a table on tx, chunk by chunk, and returns
// how many it wrote. It takes no checkpoint: the group is atomic.
func (e *Executor) rewriteWhole(ctx context.Context, tx pgx.Tx, tp TablePlan) (int64, error) {
	tp, _ = e.wholeTable(tp)
	var total int64
	var after []string
	defer func() { e.written.Store(tp.Table.String(), total) }()
	for {
		chunk, err := e.applyChunkOn(ctx, tx, tp, after)
		if err != nil {
			return total, err
		}
		if chunk.rows == 0 {
			return total, nil
		}
		total += chunk.rows
		after = chunk.last
		if tp.ChunkSize == 0 {
			return total, nil
		}
	}
}

// suspendGroupTriggers suspends the UPDATE triggers of every table in a group
// before the group writes. It is done here rather than by each chunk because
// Postgres refuses ALTER TABLE on a table with pending deferred checks, and the
// second chunk of a table would find its first chunk's checks pending. Once they
// are suspended, applyChunkOn finds nothing live to suspend.
//
// suspendTriggers is called for each table. Group tables never take the replica
// role there, so a table that cannot disable its triggers is refused instead.
func (e *Executor) suspendGroupTriggers(
	ctx context.Context, tx pgx.Tx, tables []TablePlan,
) (map[string][]triggers.Trigger, func(context.Context) error, error) {
	before := map[string][]triggers.Trigger{}
	var restores []func(context.Context) error
	for _, tp := range tables {
		states, err := readUserTriggers(ctx, tx, tp.Table.dialect().Qualify(tp.Table))
		if err != nil {
			return nil, nil, fmt.Errorf("masking: reading the triggers of %s: %s", tp.Table, sqlState(err))
		}
		before[tp.Table.String()] = states
	}
	// Only once every state is read: two tables of the group can write to the same
	// third one, whose triggers the first of them switches off.
	for _, tp := range tables {
		restore, err := e.suspendTriggers(ctx, tx, tp)
		if err != nil {
			return nil, nil, err
		}
		restores = append(restores, restore)
	}
	return before, func(ctx context.Context) error {
		for _, restore := range restores {
			if err := restore(ctx); err != nil {
				return err
			}
		}
		return nil
	}, nil
}

// readConstraintStates reads each key's definition and deferrability on tx.
func readConstraintStates(ctx context.Context, tx pgx.Tx, keys []foreignKey) ([]constraintState, error) {
	out := make([]constraintState, 0, len(keys))
	for _, f := range keys {
		s := constraintState{key: f}
		err := tx.QueryRow(ctx, `
			SELECT pg_get_constraintdef(con.oid), con.condeferrable, con.condeferred
			FROM pg_constraint con
			WHERE con.conrelid = $1::regclass AND con.conname = $2 AND con.contype = 'f'`,
			qualifiedName(f.childSchema, f.childTable), f.name).Scan(&s.def, &s.deferrable, &s.deferred)
		if err != nil {
			return nil, fmt.Errorf("masking: reading the foreign key %s on %s: %s", f.name, f.child(), sqlState(err))
		}
		out = append(out, s)
	}
	return out, nil
}

// verifyConstraints reads the keys back and fails unless each is exactly as it was.
// The definition is compared byte for byte; the error names the key, never a value.
func verifyConstraints(ctx context.Context, tx pgx.Tx, before []constraintState) error {
	keys := make([]foreignKey, len(before))
	for i, s := range before {
		keys[i] = s.key
	}
	now, err := readConstraintStates(ctx, tx, keys)
	if err != nil {
		return err
	}
	for i := range before {
		if now[i].def != before[i].def || now[i].deferrable != before[i].deferrable || now[i].deferred != before[i].deferred {
			return fmt.Errorf("masking: the foreign key %s on %s did not come back as it was, so nothing was written",
				before[i].key.name, before[i].key.child())
		}
	}
	return nil
}

// alterConstraintSQL changes one key's deferrability on its child table.
func alterConstraintSQL(f foreignKey, mode string) string {
	return "ALTER TABLE " + qualifiedName(f.childSchema, f.childTable) +
		" ALTER CONSTRAINT " + quoteIdent(f.name) + " " + mode
}

// restoreMode is the ALTER that returns a key to the deferrability it had.
func restoreMode(s constraintState) string {
	switch {
	case !s.deferrable:
		return "NOT DEFERRABLE"
	case s.deferred:
		return "DEFERRABLE INITIALLY DEFERRED"
	default:
		return "DEFERRABLE INITIALLY IMMEDIATE"
	}
}

func qualifiedName(schema, name string) string {
	return quoteIdent(schema) + "." + quoteIdent(name)
}

// groupNames names a group's tables for an error or a log line. Table names only,
// never a value.
func groupNames(g deferredGroup) string {
	names := make([]string, 0, len(g.tables))
	for _, tp := range g.tables {
		names = append(names, tp.Table.String())
	}
	return strings.Join(names, ", ")
}

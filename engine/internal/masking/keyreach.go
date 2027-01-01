package masking

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// How far a rewrite reaches, and the foreign keys that stand in its way.
//
// A run changes more columns than its plan names. The database fills a computed
// column from the ones it reads, and a foreign key with an ON UPDATE action writes
// the rows that point at a changed one, however many keys away. So every question
// about a key is asked of all the columns that change (reach), by the planner and by
// the executor alike: which keys stop the run (obstacles), and which are checked
// against the rows when it is over (checkForeignKeys). A key left out of either can
// keep a real value, because a table written in the replica role has none of its
// keys enforced.

// columnRef is one column of a planned table.
type columnRef struct{ table, column string }

// computedColumns says which computed columns read a column: table -> column -> those.
type computedColumns map[string]map[string][]string

// readComputed reads them. Before Postgres 15 the dependency is recorded on the
// computed column, and from 15 on, on its expression. A partition can compute a
// column in its own way, and counts for the whole table.
func readComputed(ctx context.Context, conn *pgx.Conn) (computedColumns, error) {
	rows, err := conn.Query(ctx, `
		SELECT DISTINCT n.nspname || '.' || r.relname, src.attname::text, gen.attname::text
		FROM pg_attribute gen
		JOIN pg_class c ON c.oid = gen.attrelid AND c.relkind IN ('r', 'p')
		JOIN pg_class r ON r.oid = CASE WHEN c.relispartition THEN pg_partition_root(c.oid)::oid ELSE c.oid END
		JOIN pg_namespace n ON n.oid = r.relnamespace
		JOIN pg_attribute src ON src.attrelid = c.oid AND src.attnum > 0 AND src.attnum <> gen.attnum AND NOT src.attisdropped
		WHERE gen.attgenerated <> '' AND gen.attnum > 0 AND NOT gen.attisdropped AND EXISTS (
		  SELECT 1 FROM pg_depend d LEFT JOIN pg_attrdef def ON d.classid = 'pg_attrdef'::regclass AND def.oid = d.objid
		  WHERE d.refclassid = 'pg_class'::regclass AND d.refobjid = c.oid AND d.refobjsubid IN (0, src.attnum)
		    AND (def.adrelid = c.oid AND def.adnum = gen.attnum
		         OR d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.objsubid = gen.attnum))
		ORDER BY 1, 2, 3`)
	if err != nil {
		return nil, fmt.Errorf("masking: reading the computed columns: %s", sqlState(err))
	}
	defer rows.Close()
	out := computedColumns{}
	for rows.Next() {
		var table, column, computed string
		if err := rows.Scan(&table, &column, &computed); err != nil {
			return nil, fmt.Errorf("masking: reading the computed columns: %s", sqlState(err))
		}
		out.add(table, column, computed)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("masking: reading the computed columns: %s", sqlState(err))
	}
	return out, nil
}

func (c computedColumns) add(table, column string, computed ...string) {
	if c[table] == nil {
		c[table] = map[string][]string{}
	}
	c[table][column] = append(c[table][column], computed...)
}

// reach is every column a run changes, table -> column, each with the rewritten
// column that the change comes from.
type reach map[string]map[string]columnRef

func (r reach) touches(table string, cols []string) bool {
	_, ok := r.first(table, cols)
	return ok
}

// first is the first of cols that changes.
func (r reach) first(table string, cols []string) (string, bool) {
	for _, c := range cols {
		if _, ok := r[table][c]; ok {
			return c, true
		}
	}
	return "", false
}

// reachOf follows the rewritten columns through the computed ones and the keys.
func reachOf(rewritten map[string]map[string]bool, keys []deferEdge, computed computedColumns) reach {
	out := reach{}
	var queue []columnRef
	add := func(to, from columnRef) {
		if _, seen := out[to.table][to.column]; seen {
			return
		}
		if out[to.table] == nil {
			out[to.table] = map[string]columnRef{}
		}
		out[to.table][to.column] = from
		queue = append(queue, to)
	}
	for _, t := range slices.Sorted(maps.Keys(rewritten)) {
		for _, c := range slices.Sorted(maps.Keys(rewritten[t])) {
			add(columnRef{t, c}, columnRef{t, c})
		}
	}
	for len(queue) > 0 {
		at := queue[0]
		queue = queue[1:]
		from := out[at.table][at.column]
		for _, c := range computed[at.table][at.column] {
			add(columnRef{at.table, c}, from)
		}
		for _, k := range keys {
			if k.parent != at.table || !k.follows() {
				continue
			}
			for i, c := range k.parentCols {
				switch {
				case c != at.column:
				case k.onUpdate == "c":
					add(columnRef{k.child, k.childCols[i]}, from)
				default:
					// SET NULL and SET DEFAULT write every column of the key.
					for _, cc := range k.childCols {
						add(columnRef{k.child, cc}, from)
					}
				}
			}
		}
	}
	return out
}

// selfReach finds the tables that cannot be read page by page and written row by row,
// because writing one row changes how another is found or what it holds. keyMoves are
// those whose primary key changes, by a rule, a computed column or a foreign key: pages
// follow that key. atOnce are those with rows that change behind a statement that
// writes other rows of the same table, through a key that leads back to it, where the
// changed column is one the plan rewrites or one a row is found by. A table without a
// primary key is found by its place, which every change moves.
func selfReach(rewritten map[string]map[string]bool, plan Plan, keys []deferEdge, computed computedColumns) (atOnce, keyMoves map[string]bool) {
	atOnce, keyMoves = map[string]bool{}, map[string]bool{}
	all := reachOf(rewritten, keys, computed)
	for _, tp := range plan.Tables {
		t := tp.Table.String()
		keyMoves[t] = all.touches(t, tp.OrderBy)
		if !slices.ContainsFunc(keys, func(k deferEdge) bool { return k.child == t && k.follows() }) {
			continue
		}
		own := reachOf(map[string]map[string]bool{t: rewritten[t]}, keys, computed)
		for _, k := range keys {
			if k.child != t || !k.follows() || !own.touches(k.parent, k.parentCols) {
				continue
			}
			back := map[string]map[string]bool{t: {}}
			for i, c := range k.childCols {
				if k.onUpdate != "c" || own.touches(k.parent, k.parentCols[i:i+1]) {
					back[t][c] = true
				}
			}
			changed := reachOf(back, nil, computed)
			if len(tp.OrderBy) == 0 || changed.touches(t, tp.OrderBy) || changed.touches(t, slices.Collect(maps.Keys(rewritten[t]))) {
				atOnce[t] = true
			}
		}
	}
	return atOnce, keyMoves
}

// keyFacts is what the plan and the run both know about the database.
type keyFacts struct {
	keys     []deferEdge
	computed computedColumns
	// heirs are the tables that inherit from a table (heirsOf).
	heirs map[string][]string
	// detaching are the partitions of a table that a statement on it does not reach.
	detaching map[string][]detachedPart
	// together are the keys masked in one transaction with their tables.
	together map[string]bool
	// mayUseReplica says that the login may take the replica role.
	mayUseReplica bool
	// anyRow reports whether a query finds a row.
	anyRow func(string) bool
	// direct reports whether the rows of a column that no key reaches (unheld) are
	// masked by a write of their own, like the column that the value comes from.
	direct func(to, from columnRef) bool
	// blind takes note of a column whose rows this login cannot look at, though some may
	// hold a value that no key reaches.
	blind func(columnRef)
	// spare takes note of a column that this login may not write and that has no such row.
	spare func(columnRef)
}

func (f keyFacts) finds(query string) bool {
	return query != "" && f.anyRow != nil && f.anyRow(query)
}

// unheld is the condition for the rows of a planned table that hold a value in a column
// which no key carries there: the keys that do are declared on other partitions, or have
// another column that is NULL in the row, and then the database leaves the row alone. It
// is empty when a key holds for the whole table. reads are the columns it names.
func (f keyFacts) unheld(changes reach, table, column string) (where string, reads []string) {
	for _, k := range f.keys {
		i := slices.Index(k.childCols, column)
		if k.child != table || i < 0 || !k.follows() || k.fk == nil || !changes.touches(k.parent, k.parentCols[i:i+1]) {
			continue
		}
		var held []string
		if k.fk.childPart != "" {
			held = append(held, "tableoid IN (SELECT relid FROM pg_partition_tree("+k.fk.childPart+"::regclass))")
			reads = append(reads, "tableoid")
		}
		for _, c := range k.childCols {
			if c != column && !k.fk.full && !slices.Contains(k.fk.filled, c) {
				held = append(held, quoteIdent(c)+" IS NOT NULL")
				reads = append(reads, c)
			}
		}
		if len(held) == 0 {
			return "", nil
		}
		where += " AND NOT (" + strings.Join(held, " AND ") + ")"
	}
	if where == "" {
		return "", nil
	}
	return quoteIdent(column) + " IS NOT NULL" + where, append(reads, column)
}

// unheldRows is the query for those rows.
func (f foreignKey) unheldRows(where string) string {
	from := f.childFrom
	if from == "" {
		from = f.childOnly + qualifiedName(f.childSchema, f.childTable)
	}
	return "SELECT 1 FROM " + from + " WHERE " + where
}

// lacks names the rights that this login does not have and that the statements need which a
// run sends to the child side of a key: the search for the rows that no key reaches, over
// the columns reads, and with write the update of that column in them. It is empty when
// the login may do all of it. A right on the columns that a statement names is enough.
func (f keyFacts) lacks(k deferEdge, reads []string, write string) string {
	type right struct{ name, missing string }
	rights := []right{
		{"USAGE on its schema", "NOT has_schema_privilege((SELECT relnamespace FROM pg_class WHERE oid = " + k.fk.childID + "), 'USAGE')"},
		{"BYPASSRLS, because row security applies there", "row_security_active(" + k.fk.childID + "::oid)"},
	}
	if write != "" {
		reads = append(slices.Clone(reads), k.fk.address...)
	}
	for _, c := range slices.Compact(slices.Sorted(slices.Values(reads))) {
		name := "SELECT on its column " + c
		if c == "tableoid" || c == "ctid" {
			// Every table has these, and a grant on single columns leaves them out.
			name = "SELECT on the whole table"
		}
		rights = append(rights, right{name, "NOT has_column_privilege(" + k.fk.childID + "::oid, " + quoteLiteral(c) + ", 'SELECT')"})
	}
	if write != "" {
		rights = append(rights, right{"UPDATE on its column " + write, "NOT has_column_privilege(" + k.fk.childID + "::oid, " + quoteLiteral(write) + ", 'UPDATE')"})
	}
	var each, out []string
	for _, r := range rights {
		each = append(each, "("+r.missing+")")
	}
	if !f.finds("SELECT 1 WHERE " + strings.Join(each, " OR ")) {
		return ""
	}
	for _, r := range rights {
		if f.finds("SELECT 1 WHERE "+r.missing) && !slices.Contains(out, r.name) {
			out = append(out, r.name)
		}
	}
	return strings.Join(out, ", ")
}

func quoteLiteral(name string) string {
	return "E'" + strings.ReplaceAll(strings.ReplaceAll(name, `\`, `\\`), "'", "''") + "'"
}

// childrenFirst orders a plan for the keys that carry a value into a column the plan
// rewrites too. The child goes first: afterwards the database finds no row to carry the
// value to, and none is masked twice.
func childrenFirst(plan Plan, keys []deferEdge) Plan {
	rewritten := rewrittenColumns(plan)
	at := map[string]TablePlan{}
	for _, tp := range plan.Tables {
		at[tp.Table.String()] = tp
	}
	seen := map[string]bool{}
	var ordered []TablePlan
	var add func(string)
	add = func(table string) {
		tp, planned := at[table]
		if !planned || seen[table] {
			return
		}
		seen[table] = true
		for _, k := range keys {
			if k.parent == table && k.follows() && touches(rewritten, k.parent, k.parentCols) && touches(rewritten, k.child, k.childCols) {
				add(k.child)
			}
		}
		ordered = append(ordered, tp)
	}
	for _, tp := range plan.Tables {
		add(tp.Table.String())
	}
	plan.Tables = ordered
	return plan
}

// inReplica are the tables a run writes in the replica role, where no key is enforced
// (suspendTriggers).
func (f keyFacts) inReplica(rewritten map[string]map[string]bool) map[string]bool {
	if !f.mayUseReplica {
		return nil
	}
	out := map[string]bool{}
	for _, k := range f.keys {
		if touches(rewritten, k.child, k.childCols) {
			out[k.child] = true
		}
	}
	for _, k := range f.keys {
		if k.follows() || k.onUpdate == "r" || k.onDelete != "a" {
			delete(out, k.parent)
		}
		if f.together[k.key()] {
			delete(out, k.parent)
			delete(out, k.child)
		}
	}
	return out
}

// obstacle is a foreign key that a rewrite cannot be carried out with, or a partition that
// it does not reach, and the rewritten column it comes from. key is empty for a partition. heir is the column of a table that inherits and that
// the key does not reach, if it is that.
type obstacle struct {
	key  deferEdge
	from columnRef
	heir columnRef
	why  string
}

// What a person can do. ON UPDATE CASCADE is a change to their own database, so what
// needs none comes first.
const (
	movedAdvice = "Keep the column with a preserve rule, which copies its real values, or change the database: " +
		"let the key point at the whole partitioned table and run Postgres 15 or later"
	notCarriedAdvice = "What to do without a change to the database: give both columns rules with the same transform and the same link, " +
		"which works for a key over one column with ON UPDATE NO ACTION, or keep the column with a preserve rule, which copies its real values. " +
		"Or add ON UPDATE CASCADE to the constraint with a migration of your own. It changes no row"
)

// obstacles are the keys that stop a run and that no single column shows. A key at a
// column the plan itself rewrites is judged by adaptToReferences and
// prepareForeignKeys, which know what can be masked together.
func obstacles(rewritten map[string]map[string]bool, f keyFacts) []obstacle {
	changes := reachOf(rewritten, f.keys, f.computed)
	replica := f.inReplica(rewritten)
	var out []obstacle
	for _, table := range slices.Sorted(maps.Keys(f.detaching)) {
		for _, c := range slices.Sorted(maps.Keys(changes[table])) {
			from, part := changes[table][c], f.detaching[table][0]
			out = append(out, obstacle{from: from, why: fmt.Sprintf("the partition %s is being detached from %s and that has not finished, "+
				"so masking %s.%s does not reach its rows, and they would keep the real values of %s.%s. "+
				"Finish it with %s, and plan again: %s is then a table of its own", part.name, table, table, c, from.table, from.column, part.finish, part.name)})
		}
	}
	for _, k := range f.keys {
		name := fmt.Sprintf("%s on %s (%s)", k.name, k.holder, strings.Join(k.childCols, ", "))
		stop := func(from columnRef, why string, args ...any) {
			out = append(out, obstacle{key: k, from: from, why: fmt.Sprintf(why, args...)})
		}
		if c, ok := changes.first(k.parent, k.movedBy); ok {
			stop(changes[k.parent][c], "a masked value in %s.%s can move a row to another partition, and for the foreign key %s that is a DELETE: "+
				"rows that point at it could be deleted, emptied or left without their parent. %s", k.parent, c, name, movedAdvice)
			continue
		}
		if c, ok := changes.first(k.child, k.childCols); ok && k.unseen() && (k.loose() || replica[k.child]) {
			stop(changes[k.child][c], unseenKey, name, k.parent)
			continue
		}
		c, ok := changes.first(k.parent, k.parentCols)
		if !ok {
			continue
		}
		from := changes[k.parent][c]
		if !k.follows() && !touches(rewritten, k.parent, k.parentCols) {
			stop(from, "the masked value of %s.%s also changes %s.%s, and the foreign key %s references that without ON UPDATE CASCADE, "+
				"so the database would refuse the update or the rows that point at it would keep the real value. "+
				"Keep %s.%s with a preserve rule, which copies its real values, or add ON UPDATE CASCADE to the constraint with a migration of your own. It changes no row",
				from.table, from.column, k.parent, c, name, from.table, from.column)
			continue
		}
		for i, pc := range k.parentCols {
			from, ok := changes[k.parent][pc]
			if !ok {
				continue
			}
			// The rows that the key does not hold for keep what they have, unless the
			// plan rewrites them itself.
			own := rewritten[k.child][k.childCols[i]]
			if own {
				from = changes[k.child][k.childCols[i]]
			} else {
				missed := k.off() || k.loose() && f.finds(k.fk.orphans("1"))
				to := columnRef{k.child, k.childCols[i]}
				where, reads := f.unheld(changes, to.table, to.column)
				if !missed && where != "" {
					// The run looks for the rows that no key reaches, and writes them. What this
					// login may not do there is known before the first write.
					written := f.direct(to, from)
					blind, closed := f.lacks(k, reads, ""), ""
					if blind == "" {
						closed = f.lacks(k, reads, to.column)
					}
					switch {
					case blind != "" && (from.table == k.parent || touches(rewritten, k.parent, k.parentCols)):
						stop(from, "nobody could look for rows of %s that the foreign key %s leaves out, and they would keep the real value of %s.%s. "+
							"This login lacks %s. Grant that, or run masking as the owner of the table", to.table, name, from.table, from.column, blind)
					case blind != "":
						f.blind(to)
					case closed != "" && f.finds(k.fk.unheldRows(where)):
						stop(from, "the foreign key %s does not carry the masked value of %s.%s to every row of %s, and this login may not write those rows, "+
							"so they would keep the real value. It lacks %s. Grant that, or run masking as the owner of the table",
							name, from.table, from.column, to.table, closed)
					case closed != "":
						f.spare(to)
					case !written:
						missed = f.finds(k.fk.unheldRows(where))
					}
				}
				if missed {
					stop(from, "the masked value of %s.%s does not reach every row of %s, because the foreign key %s "+
						"does not hold for all of them, and those rows would keep the real value in %s. "+
						"Give %s.%s a rule of its own with the same transform and link",
						from.table, from.column, k.child, name, k.childCols[i], k.child, k.childCols[i])
					break
				}
			}
			for _, heir := range f.heirs[k.child] {
				if _, masked := changes[heir][k.childCols[i]]; masked {
					continue
				}
				out = append(out, obstacle{k, from, columnRef{heir, k.childCols[i]}, fmt.Sprintf(
					"%s inherits from %s, and the foreign key %s does not reach its rows, so %s.%s would keep the real values of %s.%s. "+
						"Give %s.%s a rule with the same transform and link", heir, k.child, name, heir, k.childCols[i], from.table, from.column, heir, k.childCols[i])})
			}
		}
	}
	return out
}

const unseenKey = "this login cannot read every row on both sides of the foreign key %s at %s, so nothing could check that key after masking, " +
	"and the database does not check it by itself here. Run masking as a role that can read both tables"

// refuseObstacles gives every column that a key stops its reason, before the run
// finds it. Keeping one column can only make the reach smaller, so this ends.
func refuseObstacles(out []Assignment, deferred bool, prober CheckProber) []Assignment {
	facts := plannedKeys(out)
	keys, asked := facts.keys, map[string]bool{}
	facts.anyRow = func(q string) bool {
		if _, ok := asked[q]; !ok {
			asked[q] = len((&Assignment{}).columnEvidence(prober, q+" LIMIT 1")) > 0
		}
		return asked[q]
	}
	at := assignmentIndex(out)
	unreached, unseen := map[int]*Assignment{}, map[int]bool{}
	facts.blind = func(to columnRef) {
		if i, ok := at[to.table][to.column]; ok {
			unseen[i] = true
			delete(unreached, i)
		}
	}
	facts.spare = func(to columnRef) { delete(unreached, at[to.table][to.column]) }
	facts.direct = func(to, from columnRef) bool {
		i, ok := at[to.table][to.column]
		if !ok {
			return false
		}
		c, source := out[i], out[at[from.table][from.column]]
		if !maskAlike(&c, source, "where no foreign key carries the masked value: in another partition, or beside a column of the key that is NULL. "+
			"Those rows are masked the same way, by a write of their own.") {
			return false
		}
		unreached[i] = &c
		return true
	}
	for {
		clear(unreached)
		clear(unseen)
		rewritten := map[string]map[string]bool{}
		for _, a := range out {
			if t := a.Table.String(); a.Rewrites() {
				if rewritten[t] == nil {
					rewritten[t] = map[string]bool{}
				}
				rewritten[t][a.Column.Name] = true
			}
		}
		if deferred {
			facts.together = deferrableEdges(keys, plannedRewrites(out))
		}
		found := obstacles(rewritten, facts)
		if len(found) == 0 {
			for i, a := range unreached {
				out[i].unreached = a
			}
			for i := range unseen {
				out[i].notLooked = true
			}
			return out
		}
		adopted := false
		for _, o := range found {
			if o.heir.table != "" {
				adopted = maskAlike(&out[at[o.heir.table][o.heir.column]], out[at[o.from.table][o.from.column]],
					"in a table that inherits, where no foreign key carries the masked value, so it is masked the same way.") || adopted
			}
		}
		if adopted {
			continue
		}
		for _, o := range found {
			a := &out[at[o.from.table][o.from.column]]
			if !a.Rewrites() {
				continue
			}
			// A column masked together with the one its key joins it to cannot be kept alone.
			joined := slices.ContainsFunc(keys, func(k deferEdge) bool {
				return facts.together[k.key()] && (k.parent == o.from.table && hasColumn(k.parentCols, o.from.column) ||
					k.child == o.from.table && hasColumn(k.childCols, o.from.column))
			})
			if keepableSurrogate(*a) && !joined {
				*a = keepAsListed(*a, o.why+". A surrogate key carries no personal data; it is copied unchanged and listed as such.")
				continue
			}
			a.Problem = o.why
		}
	}
}

// maskAlike gives a column that no rule of the user decides the transform and Link of the
// column that its values come from, and reports whether it did.
func maskAlike(c *Assignment, from Assignment, where string) bool {
	if c.Problem != "" || from.Transform == shapeRemap || c.userRule() || c.Column.Generated || referencedWithoutCascade(c.Table, c.Column.Name) {
		return false
	}
	before := *c
	adopt(c, from)
	c.cascaded = ""
	if *c = adaptToTriggers(*c); !c.Rewrites() {
		*c = before
		return false
	}
	c.FromDefault, c.Matched = true, true
	c.Why = "It repeats " + from.Table.String() + "." + from.Column.Name + " " + where
	return true
}

// plannedKeys is what the catalog knows of the foreign keys at the planned tables.
func plannedKeys(out []Assignment) keyFacts {
	facts := keyFacts{computed: computedColumns{}, heirs: map[string][]string{}, detaching: map[string][]detachedPart{}}
	seen := map[string]bool{}
	for _, a := range out {
		name := a.Table.String()
		for _, above := range a.Column.Above {
			if !slices.Contains(facts.heirs[above], name) {
				facts.heirs[above] = append(facts.heirs[above], name)
			}
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		if len(a.Table.detaching) > 0 {
			facts.detaching[name] = a.Table.detaching
		}
		facts.mayUseReplica = facts.mayUseReplica || a.Table.mayUseReplica
		for column, by := range a.Table.computes {
			facts.computed.add(name, column, by...)
		}
		for _, ref := range a.Table.pointingHere() {
			// The key that a partition's copy comes from says the same for all rows.
			if !ref.fk.copied {
				facts.keys = append(facts.keys, ref.edge(name))
			}
		}
	}
	return facts
}

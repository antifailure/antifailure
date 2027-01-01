package masking

// The rule that says which foreign keys can be masked together with their
// tables in one transaction (execute_deferred.go), shared by the executor and
// the planner.
//
// The two must agree. A plan the planner calls runnable has to be one the
// executor accepts, and a plan the planner refuses for a referenced key has to be
// one the executor would refuse. So both call deferrableEdges. It reads no
// database: each side hands it the keys it knows about and the assignments it
// made, and gets back the same answer for the same facts.

// deferEdge is one foreign key, single column or composite, as the rule sees it.
type deferEdge struct {
	name       string // the constraint name
	holder     string // schema.table holding the key, which can be a partition
	child      string // schema.table whose plan writes the rows of the holder
	childCols  []string
	parent     string // schema.table whose plan writes the rows the key references
	parentCols []string
	onUpdate   string   // the update action letter: a no action, r restrict, c cascade, n set null, d set default
	onDelete   string   // the delete action letter
	movedBy    []string // foreignKey.movedBy
	fk         *foreignKey
}

// loose, off and unseen are what the database says about the key, see foreignKey.
func (e deferEdge) loose() bool  { return e.fk != nil && e.fk.loose() }
func (e deferEdge) off() bool    { return e.fk != nil && e.fk.off }
func (e deferEdge) unseen() bool { return e.fk != nil && e.fk.unseen }

// follows reports whether the database changes the rows behind the key itself.
func (e deferEdge) follows() bool { return e.onUpdate == "c" || e.onUpdate == "n" || e.onUpdate == "d" }

// key identifies the edge. Constraint names are unique per table, so the child
// and the name are enough.
func (e deferEdge) key() string { return e.holder + "." + e.name }

// deferrableEdges returns the keys that may be masked together with their tables,
// keyed by deferEdge.key. rewrites is every column the run writes, as
// table -> column -> the assignment that writes it.
//
// A key qualifies when it is a single column on both sides, updated with no
// action, and both columns are rewritten with the same non-empty transform and
// the same non-empty Link, so the two sides map one value to one value. A column
// that is itself referenced by another key does not qualify, because its new
// value would have to be deferred for that key too. Then any table that takes a
// rewritten child side key outside the set is removed, since that key would be
// checked row by row. Removing a key can expose another, so the set is pruned
// until nothing changes.
func deferrableEdges(edges []deferEdge, rewrites map[string]map[string]Assignment) map[string]bool {
	ok := map[string]bool{}
	for _, e := range edges {
		if deferrableShape(e, rewrites, edges) {
			ok[e.key()] = true
		}
	}
	for changed := true; changed; {
		changed = false
		for _, e := range edges {
			if !ok[e.key()] {
				continue
			}
			if hasStrayChildKey(e.child, edges, ok, rewrites) || hasStrayChildKey(e.parent, edges, ok, rewrites) {
				delete(ok, e.key())
				changed = true
			}
		}
	}
	return ok
}

// deferrableShape is the rule for one key, taken on its own.
func deferrableShape(e deferEdge, rewrites map[string]map[string]Assignment, edges []deferEdge) bool {
	if e.onUpdate != "a" || len(e.childCols) != 1 || len(e.parentCols) != 1 {
		return false
	}
	parent, parentOK := rewrites[e.parent][e.parentCols[0]]
	child, childOK := rewrites[e.child][e.childCols[0]]
	if !parentOK || !childOK {
		return false
	}
	if parent.Transform == "" || parent.Transform != child.Transform {
		return false
	}
	if parent.Link == "" || parent.Link != child.Link {
		return false
	}
	// The child column is the key another key references: refused rather than chained.
	for _, g := range edges {
		if g.parent == e.child && hasColumn(g.parentCols, e.childCols[0]) {
			return false
		}
	}
	return true
}

// hasStrayChildKey reports whether table takes a rewritten child side key that is
// not in the set.
func hasStrayChildKey(table string, edges []deferEdge, ok map[string]bool, rewrites map[string]map[string]Assignment) bool {
	for _, g := range edges {
		if g.child == table && !ok[g.key()] && rewritesAny(rewrites, table, g.childCols) {
			return true
		}
	}
	return false
}

// rewritesAny reports whether any of cols of table is rewritten.
func rewritesAny(rewrites map[string]map[string]Assignment, table string, cols []string) bool {
	for _, c := range cols {
		if _, ok := rewrites[table][c]; ok {
			return true
		}
	}
	return false
}

func hasColumn(cols []string, want string) bool {
	for _, c := range cols {
		if c == want {
			return true
		}
	}
	return false
}

// edge is the rule's view of a key the executor read from pg_constraint.
func (f foreignKey) edge() deferEdge {
	return deferEdge{
		name: f.name, holder: f.child(), child: f.childPlan(), childCols: f.childCols,
		parent: f.parentPlan(), parentCols: f.parentCols, onUpdate: f.onUpdate, onDelete: f.onDelete, movedBy: f.movedBy, fk: &f,
	}
}

// edge is the rule's view of a key the catalog has at the table called parent.
func (r Reference) edge(parent string) deferEdge {
	return deferEdge{
		name: r.Constraint, holder: r.Child, child: r.childPlan(), childCols: r.ChildColumns,
		parent: parent, parentCols: r.ParentColumns, onUpdate: r.OnUpdate, onDelete: r.OnDelete, movedBy: r.fk.movedBy, fk: &r.fk,
	}
}

// WithDeferredKeys returns a copy of the rule set that plans the foreign keys the
// executor can mask together with their tables (see deferrableEdges). It is off
// by default, and a plan made without it refuses a referenced key with the message
// it always had. Only a plan whose rows the executor will write with
// ExecutorOptions.AllowDeferredKeys should be made with it.
func (rs *RuleSet) WithDeferredKeys() *RuleSet {
	cp := *rs
	cp.deferKeys = true
	return &cp
}

// referenceRefusal records that adaptToReferences refused a column. The
// post pass clears that refusal only when the text is still the one set here, so a
// later check that replaced it with another reason is never cleared.
type referenceRefusal struct {
	problem string
	refs    []Reference
}

// candidate reports whether the run writes a column once the post pass is done:
// a rewrite, or a column refused only for its referencing keys whose table the
// executor can address.
func candidate(a Assignment) bool {
	if a.Rewrites() {
		return true
	}
	return a.refusal != nil && a.Problem == a.refusal.problem && dialectAddressable(a.Table)
}

// dialectAddressable reports whether the table's engine can address its rows for a
// rewrite. A table it cannot is refused by the unaddressable check, which runs
// only when no other problem is set, so it is never cleared here.
func dialectAddressable(t Table) bool {
	d, err := DialectFor(t.Engine)
	return err == nil && d.Unaddressable(t) == ""
}

// deferReferenceProblems clears the refusal that adaptToReferences set on a column
// whose referencing keys the executor will mask together with it. Every key
// whose parent column is in that set must be eligible; if one is not, the refusal
// stays with its text. It runs over the whole assignment set, because one key's
// answer depends on every other column the run writes.
//
// The answer is taken with every candidate counted as written. When every column
// is cleared, that is exactly the set the executor sees; when one is not, the
// plan is refused, and the executor refuses it too.
func deferReferenceProblems(out []Assignment) []Assignment {
	rewrites := plannedRewrites(out)
	ok := deferrableEdges(plannedEdges(out), rewrites)
	for i := range out {
		a := &out[i]
		if a.refusal == nil || a.Problem != a.refusal.problem || !dialectAddressable(a.Table) {
			continue
		}
		if coveredByEdges(a.refusal.refs, ok) {
			a.Problem = ""
			a.refusal = nil
		}
	}
	return out
}

// plannedRewrites is the candidate set in the shape deferrableEdges reads.
func plannedRewrites(out []Assignment) map[string]map[string]Assignment {
	rw := map[string]map[string]Assignment{}
	for _, a := range out {
		if !candidate(a) {
			continue
		}
		t := a.Table.String()
		if rw[t] == nil {
			rw[t] = map[string]Assignment{}
		}
		rw[t][a.Column.Name] = a
	}
	return rw
}

// plannedEdges is every foreign key that touches a table in out, from the catalog.
// A key is in its parent's ReferencedBy and in its child's References, so both
// lists are read and the key is counted once.
func plannedEdges(out []Assignment) []deferEdge {
	seen := map[string]bool{}
	var edges []deferEdge
	add := func(e deferEdge) {
		if !seen[e.key()] {
			seen[e.key()] = true
			edges = append(edges, e)
		}
	}
	tables := map[string]Table{}
	var order []string
	for _, a := range out {
		name := a.Table.String()
		if _, ok := tables[name]; !ok {
			tables[name] = a.Table
			order = append(order, name)
		}
	}
	for _, name := range order {
		t := tables[name]
		for _, ref := range t.pointingHere() {
			add(ref.edge(name))
		}
		for _, ref := range t.References {
			add(ref.edge(ref.Parent))
		}
	}
	return edges
}

// coveredByEdges reports whether every reference is in the eligible set.
func coveredByEdges(refs []Reference, ok map[string]bool) bool {
	for _, ref := range refs {
		if !ok[ref.Child+"."+ref.Constraint] {
			return false
		}
	}
	return true
}

// alignDefaultChildLinks gives a column a default decision made, when it references
// a rewritten column with the same transform, the same Link as that column. The
// default link is the transform's name, so a parent a rule linked elsewhere had
// its child in a different link, and the two stopped mapping one value to one
// value. A rule somebody wrote is never changed.
func alignDefaultChildLinks(out []Assignment) []Assignment {
	at := assignmentIndex(out)
	for i := range out {
		p := &out[i]
		// A parent refused only for its keys still takes its link: the refusal is
		// cleared later, and the child must already match it then.
		// Shape links were settled over the whole group, including chains.
		if !candidate(*p) || p.Link == "" || p.Transform == shapeRemap {
			continue
		}
		for _, ref := range p.Table.pointingHere() {
			if len(ref.ParentColumns) != 1 || len(ref.ChildColumns) != 1 || ref.ParentColumns[0] != p.Column.Name {
				continue
			}
			j, ok := at[ref.childPlan()][ref.ChildColumns[0]]
			if !ok {
				continue
			}
			c := &out[j]
			if (!c.FromDefault && !c.Unmatched) || c.Transform == "" || c.Transform == PreserveTransform {
				continue
			}
			if c.Transform == p.Transform && c.Link != p.Link {
				c.Link = p.Link
			}
		}
	}
	return out
}

// adoptParentTransforms gives a child column decided only by a default the
// transform and Link of the column it references, when that column is rewritten.
// With deferred keys on, the child then matches its parent and the key can be
// masked together with both. The parent always wins.
//
// A user rule on the child is never changed, and neither is a child that some
// other key references without cascade: it would have to be deferred as well.
// A child the transform cannot write (checkFeasible refuses it) keeps its default
// and its refusal.
func adoptParentTransforms(out []Assignment) []Assignment {
	at := assignmentIndex(out)
	for j := range out {
		c := &out[j]
		if c.Problem != "" || c.refusal != nil || c.userRule() || c.Column.Generated {
			continue
		}
		if referencedWithoutCascade(c.Table, c.Column.Name) {
			continue
		}
		for _, ref := range c.Table.References {
			if len(ref.ChildColumns) != 1 || len(ref.ParentColumns) != 1 || ref.OnUpdate != "a" || ref.ChildColumns[0] != c.Column.Name {
				continue
			}
			i, ok := at[ref.Parent][ref.ParentColumns[0]]
			if !ok {
				continue
			}
			p := out[i]
			if !candidate(p) || p.Transform == "" || p.Transform == c.Transform {
				continue
			}
			// A generic text key cannot overrule a more private decision
			// on the child. Leave the mismatch for the plan to refuse.
			if p.Transform == shapeRemap || p.shapeRestricted && !c.unknown {
				continue
			}
			adopt(c, p)
			break
		}
	}
	return out
}

// userRule reports whether a rule somebody wrote decided the column. Anything else,
// a default or a column nothing decided, is the planner's to decide.
func (a Assignment) userRule() bool { return a.Matched && !a.FromDefault && !a.Unmatched }

// adopt copies the parent's transform and Link onto a default child, keeping
// the child as it was when the transform cannot be written to it.
func adopt(c *Assignment, parent Assignment) {
	before := *c
	c.Transform, c.Link = parent.Transform, parent.Link
	c.Unmatched, c.Suggest = false, ""
	c.ChecksSatisfied, c.ChecksProven = false, false
	c.Why = "A default decision, changed to the transform of the column it references, so that the two are masked together."
	next := checkFeasible(*c)
	if next.Problem != "" {
		*c = before
		return
	}
	*c = next
}

// referencedWithoutCascade reports whether another key references column col of
// table t without ON UPDATE CASCADE.
func referencedWithoutCascade(t Table, col string) bool {
	for _, ref := range t.ReferencedBy {
		if !ref.Cascades() && hasColumn(ref.ParentColumns, col) {
			return true
		}
	}
	return false
}

// assignmentIndex maps schema.table and column to the position of its assignment.
func assignmentIndex(out []Assignment) map[string]map[string]int {
	at := map[string]map[string]int{}
	for i, a := range out {
		t := a.Table.String()
		if at[t] == nil {
			at[t] = map[string]int{}
		}
		at[t][a.Column.Name] = i
	}
	return at
}

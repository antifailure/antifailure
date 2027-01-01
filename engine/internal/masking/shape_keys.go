package masking

import (
	"fmt"
	"strings"
)

// Check the effective decision after every rule and every foreign key.
// A saved request to mask must never become permission to copy.
func finishShapes(out []Assignment) {
	for i := range out {
		a := &out[i]
		if a.Transform != shapeRemap && a.cascaded != shapeRemap {
			a.codePrefix = ""
		}
		if a.codePrefix != "" {
			a.Why += prefixWhy
		}
		if a.readTimedOut {
			const note = "The full column check timed out."
			if a.Problem != "" {
				a.Problem = note + " " + a.Problem
			} else {
				a.Why = strings.TrimSpace(a.Why + " " + note)
			}
		}
		if !a.savedShape {
			continue
		}
		name := a.Table.String() + "." + a.Column.Name
		if a.shapeLink != "" && a.Problem == "" {
			if a.shapeRepeated {
				a.Problem = repeatProblem(*a)
			} else if a.Transform != shapeRemap {
				a.Problem = fmt.Sprintf("%s cannot safely share the requested shape link. Remove the link or choose another rule.", name)
			}
		}
		if a.Problem != "" {
			if !strings.Contains(a.Problem, name) {
				a.Problem = name + ": " + a.Problem
			}
			continue
		}
		switch a.Transform {
		case shapeRemap, "string_remap", "free_text", "nullify":
			continue
		}
		a.Problem = fmt.Sprintf("%s has a saved shape rule that cannot safely mask this column. Choose a masking rule that fits its type and constraints.", name)
	}
}

func repeatProblem(a Assignment) string {
	return fmt.Sprintf("%s.%s has repeated values. Linking it could reveal how often a record is used. Remove the link or choose a different rule.", a.Table, a.Column.Name)
}

type shapeEdge struct {
	parent, child int
	cascade       bool
}

// Check the child before settleTextKeys replaces its decision with a
// cascade. Repeats in the child can identify a key even if the parent
// has one row per key. Apply the same sample test at every level.
func planShapeKeys(out []Assignment) {
	at := assignmentIndex(out)
	parents := make([][]int, len(out))
	var edges []shapeEdge
	var queue []int
	blocked := make([]bool, len(out))
	block := func(i int) {
		if !blocked[i] {
			blocked[i] = true
			queue = append(queue, i)
		}
	}
	add := func(ref Reference) {
		for k, col := range ref.ParentColumns {
			i, ok := at[ref.Parent][col]
			if !ok {
				continue
			}
			if k >= len(ref.ChildColumns) {
				block(i)
				continue
			}
			j, ok := at[ref.Child][ref.ChildColumns[k]]
			if !ok {
				block(i)
				continue
			}
			parents[j] = append(parents[j], i)
			edges = append(edges, shapeEdge{i, j, ref.Cascades()})
		}
	}
	seen := map[string]bool{}
	for i, a := range out {
		if a.Transform != shapeRemap || !candidate(a) || privateTextName(a.Column.Name) {
			block(i)
		}
		name := a.Table.String()
		if !seen[name] {
			seen[name] = true
			for _, ref := range a.Table.References {
				add(ref)
			}
			for _, ref := range a.Table.ReferencedBy {
				add(ref)
			}
		}
		if len(a.Table.References) == 0 && a.Column.ForeignKey != "" {
			for _, ref := range keysOf(a) {
				add(ref)
			}
		}
	}
	for head := 0; head < len(queue); head++ {
		for _, parent := range parents[queue[head]] {
			block(parent)
		}
	}
	for _, i := range queue {
		a := &out[i]
		if a.Transform != shapeRemap || !candidate(*a) {
			continue
		}
		a.shapeRestricted = true
		a.Transform, a.Link = "string_remap", "string_remap"
		a.Why = "A referencing column cannot safely keep its shape. The key uses string_remap, which can change length and turn digits into letters."
		if !fitsTextRemap(*a) {
			a.Problem = fmt.Sprintf("%s.%s cannot keep its shape through a foreign key and string_remap may not fit. Choose a rule for both sides.", a.Table, a.Column.Name)
		}
	}
	// A cascade must also fit its destination, including the last key
	// in a chain. A probe for the old transform proves nothing here.
	for _, e := range edges {
		p, c := &out[e.parent], out[e.child]
		if p.shapeRestricted && !fitsTextRemap(c) {
			p.Problem = fmt.Sprintf("%s.%s cannot use string_remap safely in %s.%s. Choose a rule for both sides.", p.Table, p.Column.Name, c.Table, c.Column.Name)
		}
	}
	// A cycle of cascades has no independent writer. Never let every
	// column defer to another one, leaving the original values in place.
	pending := make([]bool, len(out))
	done := make([]bool, len(out))
	cascades := make([][]int, len(out))
	for _, e := range edges {
		if e.cascade {
			cascades[e.parent] = append(cascades[e.parent], e.child)
		}
	}
	var visit func(int)
	visit = func(i int) {
		a := &out[i]
		if done[i] || !a.unknown || !candidate(*a) {
			return
		}
		if pending[i] {
			a.Problem = fmt.Sprintf("%s.%s is in a cycle of cascading text keys. Choose a rule that can rewrite the whole cycle.", a.Table, a.Column.Name)
			return
		}
		pending[i] = true
		for _, j := range cascades[i] {
			visit(j)
		}
		pending[i] = false
		done[i] = true
	}
	for i, a := range out {
		if a.Transform == shapeRemap || a.shapeRestricted {
			visit(i)
		}
	}
	linkShapes(out, edges)
}

func fitsTextRemap(a Assignment) bool {
	n, limited := charLimit(a.Column)
	return (!limited || n >= remapShort) && !a.Column.Domain && len(a.Table.ChecksOn(a.Column.Name)) == 0
}

// Quote each identifier separately. A dot in a name is not a separator.
func shapeIdentity(a Assignment) string {
	return "shape/" + a.Table.Qualified() + "." + quoteIdent(a.Column.Name)
}

// Only declared keys and explicit links may share a mapping.
func linkShapes(out []Assignment, edges []shapeEdge) {
	root := make([]int, len(out))
	for i := range root {
		root[i] = i
	}
	find := func(i int) int {
		for root[i] != i {
			root[i] = root[root[i]]
			i = root[i]
		}
		return i
	}
	join := func(i, j int) {
		i, j = find(i), find(j)
		if i == j {
			return
		}
		if shapeIdentity(out[i]) > shapeIdentity(out[j]) {
			i, j = j, i
		}
		root[j] = i
	}
	for _, e := range edges {
		if out[e.parent].Transform == shapeRemap && out[e.child].Transform == shapeRemap {
			join(e.parent, e.child)
		}
	}
	explicit := map[int]string{}
	for i, a := range out {
		if a.Transform != shapeRemap || a.shapeLink == "" {
			continue
		}
		if strings.HasPrefix(a.shapeLink, "shape/") {
			out[i].Problem = fmt.Sprintf("%s.%s uses a reserved link. Choose a link that does not start with shape/.", a.Table, a.Column.Name)
			continue
		}
		r := find(i)
		if link := explicit[r]; link != "" && link != a.shapeLink {
			out[i].Problem = fmt.Sprintf("%s.%s has a different link from its foreign key. Use the same link on both sides.", a.Table, a.Column.Name)
		}
		explicit[r] = a.shapeLink
	}
	for i := range out {
		a := &out[i]
		if a.Transform != shapeRemap {
			continue
		}
		r := find(i)
		a.Link = explicit[r]
		if a.Link == "" {
			a.Link = shapeIdentity(out[r])
		} else if a.shapeRepeated {
			a.Problem = repeatProblem(*a)
		}
	}
}

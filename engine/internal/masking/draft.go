package masking

import (
	"fmt"
	"sort"
	"strings"
)

// DraftRules writes down, one explicit rule per column, what the defaults
// decided about a schema, so that the decision is in a file somebody can read
// and edit rather than in this package's source.
//
// Two kinds of column get a rule. A column a default rule matched gets the
// same transform, restated with the default's own reason, so `af mask plan`
// on the result shows it as a rule somebody wrote rather than one they were
// handed. A column no rule matched gets a rule that empties it where that is
// possible, with a reason saying it was unrecognised and is emptied until
// somebody says otherwise. The result is a plan with nothing left to ask:
// zero unclassified columns and zero problems.
//
// Where emptying is not possible the rule says what happened instead of
// pretending. A column that cannot hold null and holds free text is emptied
// through free_text, which writes a sentence in place of the one that was
// there; one under a unique constraint is hashed, because two emptied rows
// would collide; a type this package cannot transform is preserved, and the
// reason names it as the one thing on the list a person still has to decide.
//
// A generated column gets a preserve rule because the database computes it
// from other columns, so it cannot be written to; it follows the columns it
// is computed from, which masking rewrites. A preserve rule on a generated
// column is accepted by checkFeasible because nothing is written.
//
// An assignment with a Problem (from a matched built in rule that cannot
// safely run, or an unmatched constrained column no candidate transform
// satisfies) gets NO rule, so the drafted file never contains an automatic
// preserve for such a column and `af mask plan` on that file still refuses
// it until the person writes a rule. An unmatched constrained column no
// candidate satisfies is "needs your decision" with no rule.
//
// An assignment whose Why is platformTableWhy is a drafted placeholder for a
// platform table the provider says holds no production rows. It must not be
// written to the masking file, because a user rule always outranks the
// defaults, and if production rows later reach that table the placeholder
// would block the preset and built in rules from applying. The run refuses
// instead, naming the table and saying production rows reached it.
//
// Structural columns, the numbers, times and identifiers, get no rule. Assign
// never asks about them, so a rule would be noise.
func DraftRules(tables []Table, assignments []Assignment) []Rule {
	var rules []Rule
	leftToPlanner := deferredChildren(assignments)
	for _, a := range assignments {
		// Skip drafted placeholders for platform tables. A user rule with
		// this Why would outrank the preset and built in rules when production
		// rows reach the table, so the placeholder must not be written.
		if a.Why == platformTableWhy {
			continue
		}
		// A default child of a column this draft rewrites is left to the planner,
		// which gives it the parent's transform (WithDeferredKeys). A rule written
		// here would be a user rule, and a user rule on the child is never changed.
		if leftToPlanner[a.Table.String()+"."+a.Column.Name] {
			continue
		}
		if a.Column.Generated {
			// The database computes this column, so it cannot be written to.
			// A preserve rule records that it was reviewed and is safe, and
			// checkFeasible accepts it because nothing is written.
			rules = append(rules, Rule{
				Table:     a.Table.String(),
				Column:    a.Column.Name,
				Transform: PreserveTransform,
				Why:       "The database computes this column from other columns, so it cannot be written to; it follows the columns it is computed from.",
			})
			continue
		}
		if a.Problem != "" {
			// No rule for a column that matched a built in rule but cannot
			// safely run. The plan will refuse it until the person writes a rule.
			continue
		}
		switch {
		case a.Unmatched:
			rules = append(rules, unmatchedRule(a))
		case a.Transform != "":
			r := Rule{
				Table:     a.Table.String(),
				Column:    a.Column.Name,
				Transform: a.Transform,
				Link:      linkFor(a),
				Why:       a.Why,
			}
			if a.ChecksProven {
				r.SatisfiesChecks = true
			}
			rules = append(rules, r)
		}
	}
	sort.SliceStable(rules, func(i, j int) bool {
		if rules[i].Table != rules[j].Table {
			return rules[i].Table < rules[j].Table
		}
		return rules[i].Column < rules[j].Column
	})
	return rules
}

// Undecided returns every assignment with a Problem that is not a Generated
// column, sorted by table then column. These are the columns that matched a
// built in rule but were refused, and the person must decide what to do with
// them by writing a rule.
func Undecided(assignments []Assignment) []Assignment {
	var out []Assignment
	for _, a := range assignments {
		if a.Problem != "" && !a.Column.Generated {
			out = append(out, a)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Table.String() != out[j].Table.String() {
			return out[i].Table.String() < out[j].Table.String()
		}
		return out[i].Column.Name < out[j].Column.Name
	})
	return out
}

// Automatic returns the columns the planner chose a transform for because of
// their type or CHECK constraint, sorted by table then column. These are not
// decisions anybody wrote, so af mask init lists them with how to override
// each one.
//
// preserve and nullify are left out even when the flag is set. Neither is a
// rewrite that the type or the check forced, and a list that offered them as
// automatic choices would tell somebody a column was changed when it was kept
// or emptied.
func Automatic(assignments []Assignment) []Assignment {
	var out []Assignment
	for _, a := range assignments {
		if !a.Automatic || a.Problem != "" || a.Transform == "" {
			continue
		}
		if a.Transform == PreserveTransform || a.Transform == "nullify" {
			continue
		}
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Table.String() != out[j].Table.String() {
			return out[i].Table.String() < out[j].Table.String()
		}
		return out[i].Column.Name < out[j].Column.Name
	})
	return out
}

// linkFor keeps the link only when it is not the transform's own name, which
// is what Assign fills in anyway. Writing the implicit link out would make
// every rule two lines longer and say nothing.
func linkFor(a Assignment) string {
	if a.Link == a.Transform {
		return ""
	}
	return a.Link
}

// unmatchedRule is the rule for a column the classifier could not place.
//
// Classified on the canonical type for the same reason Assign is: this file
// writes down what Assign decided, and a draft that disagreed with the plan it
// describes would be a rules file that changes the plan the moment somebody
// applies it.
func unmatchedRule(a Assignment) Rule {
	// If checks were proven, emit the proven transform with satisfies_checks.
	if a.ChecksProven && a.Transform != "" {
		return Rule{
			Table:           a.Table.String(),
			Column:          a.Column.Name,
			Transform:       a.Transform,
			SatisfiesChecks: true,
			Why:             a.Why,
		}
	}

	// If the assignment has a Suggest for an array column, emit an each: rule.
	if a.Suggest != "" {
		return Rule{
			Table:     a.Table.String(),
			Column:    a.Column.Name,
			Transform: "each:" + a.Suggest,
			Why:       "A list whose name matches the built in rule for " + a.Suggest + ", so every element is rewritten the same way.",
		}
	}

	c := a.Column
	cc := canonical(a.Table, c)
	r := Rule{Table: a.Table.String(), Column: c.Name}
	// What Assign decided is what the file says. Only the ones that are emptied
	// have a sentence of their own below, which tells the reader what to do.
	if a.Transform != "" && a.Transform != "nullify" && a.Transform != "empty_json" {
		r.Transform, r.Link, r.Why = a.Transform, linkFor(a), a.Why+" Until somebody says otherwise."
		return r
	}
	const because = "Nothing recognised this column, so it is emptied until somebody says otherwise."
	// Match Assign's adaptToShape logic for unmatched columns.
	// Priority: JSON -> uniqueness (for sensitive) -> NOT NULL sensitive -> nullable non-unique -> non-sensitive.
	switch {
	case isJSON(cc):
		// JSON columns (nullable or not) get empty_json.
		r.Transform, r.Why = "empty_json", because
	case looksSensitive(cc) && c.Unique:
		// Unique sensitive column (nullable or not): hash_hex preserves uniqueness.
		r.Transform = "hash_hex"
		r.Why = "Nothing recognised this column, and it is unique, so it is replaced by a hash " +
			"rather than emptied, which would make every row collide."
	case !c.Nullable && looksSensitive(cc):
		// NOT NULL sensitive column (not unique): nullify would fail, so free_text.
		r.Transform = "free_text"
		r.Why = "Nothing recognised this column, and it cannot hold null, so it is replaced by generated text until somebody says otherwise."
	case c.Nullable && !c.Unique:
		// Nullable column (sensitive or not) that is not unique: nullify.
		// This preserves the original behavior for types like ARRAY, citext, etc.
		r.Transform, r.Why = "nullify", because
	case !looksSensitive(cc):
		// Not a type this package can rewrite, so no transform would run.
		// Preserved and said so, which is the one line in the file that is
		// a question rather than an answer.
		r.Transform = "preserve"
		r.Why = fmt.Sprintf("Nothing recognised this column and its type %s cannot be emptied here, "+
			"so it is copied unchanged. Decide whether that is fine.", c.Type)
	default:
		// Nullable sensitive column (not unique): nullify.
		r.Transform, r.Why = "nullify", because
	}
	return r
}

// RulesFile renders rules as the masking.yaml the engine reads, with a
// header saying what the file is and how it came to be.
func RulesFile(rules []Rule, source string, tables, columns int) string {
	var b strings.Builder
	b.WriteString("# Masking rules. https://antifailure.dev/docs/concepts/masking\n")
	b.WriteString("#\n")
	b.WriteString("# Written by 'af mask init' from ")
	b.WriteString(source)
	fmt.Fprintf(&b, ", %d tables and %d columns.\n", tables, columns)
	b.WriteString("# One rule per column that carries something about a person, and one per\n")
	b.WriteString("# column nothing recognised, which is emptied until somebody says otherwise.\n")
	b.WriteString("# Each rule says why. Edit freely, and 'af mask plan' shows the result column\n")
	b.WriteString("# by column. A column added later that no rule names is emptied by default and\n")
	b.WriteString("# listed by the plan, so this file cannot go stale silently.\n")
	b.WriteString("#\n")
	b.WriteString("# Numbers, times and identifiers are not listed: nothing is done to them.\n")
	b.WriteString("\n")
	b.WriteString("rules:\n")
	for _, r := range rules {
		fmt.Fprintf(&b, "  - table: %s\n", yamlString(r.Table))
		fmt.Fprintf(&b, "    column: %s\n", yamlString(r.Column))
		fmt.Fprintf(&b, "    transform: %s\n", transformScalar(r.Transform))
		if r.Link != "" {
			fmt.Fprintf(&b, "    link: %s\n", yamlString(r.Link))
		}
		fmt.Fprintf(&b, "    why: %s\n", yamlString(r.Why))
		if r.SatisfiesChecks {
			b.WriteString("    satisfies_checks: true\n")
		}
	}
	return b.String()
}

// transformScalar writes a transform name as a YAML scalar. A plain name such
// as hash_hex or each:free_text reads back the same unquoted, which keeps the
// files people already have unchanged. A matches: name carries a regular
// expression, which can hold #, {, [, $, backslashes and quotes, so it is
// always quoted.
func transformScalar(name string) string {
	if needsTransformQuotes(name) {
		return yamlString(name)
	}
	return name
}

// needsTransformQuotes reports whether a transform name is anything other
// than letters, digits, underscore and hyphen, with at most colons that come
// straight after a word, as in each:free_text. Every matches: name is quoted.
func needsTransformQuotes(name string) bool {
	if strings.HasPrefix(name, patternPrefix) {
		return true
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c == '_' || c == '-' || isASCIILetter(c) || isASCIIDigit(c):
		case c == ':' && i > 0 && (isASCIILetter(name[i-1]) || isASCIIDigit(name[i-1]) || name[i-1] == '_'):
		default:
			return true
		}
	}
	return false
}

func isASCIILetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

func isASCIIDigit(c byte) bool { return c >= '0' && c <= '9' }

// yamlString quotes a scalar so a column called `on` or a reason with a colon
// in it still reads back as the same string.
func yamlString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s) + `"`
}

// deferredChildren names the default-decided child columns, as schema.table.column,
// that reference a column this draft rewrites without ON UPDATE CASCADE. The
// planner gives each one the parent's transform, so the draft writes no rule for
// it. A column the draft refuses is not rewritten, so its children stay default.
func deferredChildren(assignments []Assignment) map[string]bool {
	rewritten := map[string]bool{}
	for _, a := range assignments {
		if t := draftTransform(a); t != "" && t != PreserveTransform {
			rewritten[a.Table.String()+"."+a.Column.Name] = true
		}
	}
	out := map[string]bool{}
	for _, a := range assignments {
		if a.userRule() || a.Problem != "" || a.Column.Generated {
			continue
		}
		for _, ref := range a.Table.References {
			if ref.OnUpdate != "a" || len(ref.ChildColumns) != 1 || len(ref.ParentColumns) != 1 || ref.ChildColumns[0] != a.Column.Name {
				continue
			}
			if rewritten[ref.Parent+"."+ref.ParentColumns[0]] {
				out[a.Table.String()+"."+a.Column.Name] = true
			}
		}
	}
	return out
}

// draftTransform is the transform the drafted rule for a column will carry, or
// empty when the draft writes no rewrite for it.
func draftTransform(a Assignment) string {
	if a.Problem != "" || a.Column.Generated {
		return ""
	}
	if a.Unmatched {
		return unmatchedRule(a).Transform
	}
	return a.Transform
}

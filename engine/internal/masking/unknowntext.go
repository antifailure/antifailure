package masking

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// Text no rule names is replaced unless the database proves it belongs
// to a fixed vocabulary.
//
// It used to be emptied only when it accepts NULL. A NOT NULL column was copied
// as it was, with a line in the plan saying so, and the plan of a real
// application had fifty of those: sessions, log messages, customer numbers. A
// line in a plan is read once and a default runs every time.
//
// DefaultsVersion is part of a golden's recipe. It goes up when the built in
// decisions change what a golden holds, so that a golden made before is refused
// and made again, and is never branched as though nothing had changed.
//
// 1 left text no rule names as it was where the column could not be NULL. 2 left names
// standing in a phone column, and names in other letters than a to z in a column
// masked by string_fpe or postcode.
// 3 emptied nullable text and changed the shape of other text without a rule.
// 4 could expose short lists of answers and produce real-looking values.
// 5 could erase ordinary words such as order states.
// 6 changed even a shared business prefix on numbered codes.
// 7 could keep the digit count of a private measurement.
// 8 could keep a private status such as a failed application.
const DefaultsVersion = 9

const chunkedWhy = "The indexed table is too large for a whole table swap or has no row estimate. With string_remap the length can change and digits can become letters."

// replaceUnknown gives a column nothing recognised the replacement its type
// takes. It returns false for a type that holds no text, which is left to the
// caller to report.
func replaceUnknown(a *Assignment, c, cc ColumnInfo, prober CheckProber, probeKey *Key, keepChunks bool) bool {
	const because = "No rule names this column, so "
	set := func(transform, why string) bool {
		a.Transform, a.Link, a.Suggest = transform, "", ""
		a.Why = because + why
		return true
	}
	if list, ok := unreadableList(a.Table, c); ok {
		return set("empty_list", "the list, which holds "+list+", is replaced by an empty one.")
	}
	switch strings.ToLower(cc.Type) {
	case "json", "jsonb":
		return set("empty_json", "it is emptied: free-form JSON holds whatever the code that wrote it decided to include.")
	case "text", "character varying", "character", "varchar", "char", "bpchar", "citext", "xml":
		reason := ""
		if plainText(a.Table, c, cc) {
			if keepChunks {
				reason = " " + chunkedWhy
			} else {
				reason = hideShape(a, c, prober, probeKey)
			}
			if reason == "" {
				why := "it is masked. " + shapeWhy
				if !c.Nullable {
					why += " The column cannot hold null."
				}
				return set(shapeRemap, why)
			}
		}
		switch {
		case inUnique(c) || c.ForeignKey != "":
			// The same transform on a key and on the column that references it
			// gives both the same replacement. One that accepts NULL too: emptied,
			// it no longer matched its key, and the key was refused for it.
			if limit, ok := charLimit(c); ok && limit < remapShort && inUnique(c) {
				a.tight = true
				a.Problem = fmt.Sprintf("no rule names this column, a unique index covers it, and %s has no room for a replacement that is sure to be unique, "+
					"so it is refused and not copied. If it holds codes and nothing about a person, as a table of countries does, keep it with "+
					"'af mask decide %s.%s preserve --why \"...\"'", typeName(c), a.Table, c.Name)
				a.Problem += reason
				return true
			}
			return set("string_remap", "it uses string_remap for a unique index or a foreign key."+reason)
		case c.Nullable:
			return set("nullify", "it is emptied: a column nobody has classified is not one anybody has confirmed is safe."+reason)
		default:
			return set("free_text", "it is replaced by made up text of the same length. It cannot hold null."+reason)
		}
	case "inet", "cidr":
		if inUnique(c) {
			return set(uniqueAddress, "it is replaced by an address from a documentation range. A unique index covers it, and no two values get the same replacement.")
		}
		return set("ip", "it is replaced by an address from a documentation range: an address locates a person.")
	}
	if a.Table.Engine != "" && a.Table.Engine != enginePostgres {
		raw := strings.ToLower(c.Type)
		if strings.HasPrefix(raw, "map(") {
			return set("empty_list", "it is replaced by an empty map.")
		}
		return false
	}
	switch bareTypeName(c.SQLType) {
	case "hstore", "tsvector", "ltree":
		if inUnique(c) {
			return false
		}
		return set("empty_string", "it is emptied: a "+bareTypeName(c.SQLType)+" holds the words of whatever was written to it.")
	}
	if c.Category == "C" && c.Nullable {
		return set("nullify", "it is emptied: a composite value can hold text in any of its fields.")
	}
	return false
}

func plainText(t Table, c, cc ColumnInfo) bool {
	if t.Engine != "" && t.Engine != enginePostgres {
		return false
	}
	switch strings.ToLower(cc.Type) {
	case "text", "character varying", "character", "varchar", "char", "bpchar", "citext":
		return !strings.EqualFold(c.Type, "name")
	}
	return false
}

type shapeSampler interface {
	sampleShape(context.Context, Table, ColumnInfo) ([]*string, error)
}

// Keep the old treatment for prose and shapes that can still look like
// personal data after masking. No sample leaves the planner.
func hideShape(a *Assignment, c ColumnInfo, p CheckProber, probeKey *Key) string {
	t := a.Table
	const prose = " This column looks like prose."
	const private = " Keeping the format could make the replacement look like personal data."
	if privateTextName(c.Name) {
		return " The column name suggests sensitive personal information."
	}
	name := snakeName(c.Name)
	proseName := strings.HasSuffix(name, "_notes") || name == "logs" || name == "blurb"
	const tooSmall = " Too few rows contain text to check the format."
	if proseName {
		return prose
	}
	if c.ShapeBlocked {
		return " A key, index, generated column, materialized view, constraint or collation rules out keeping the format."
	}
	limit, limited := charLimit(c)
	if limited && limit < remapShort {
		return " The column is too short for a replacement that hides the format."
	}
	if p == nil || probeKey == nil {
		return " No sample was available to check the format."
	}
	var values []*string
	var err error
	if spread, ok := p.(shapeSampler); ok {
		values, err = spread.sampleShape(context.Background(), t, c)
	} else {
		values, err = p.Sample(context.Background(), t, c, 32)
	}
	if err != nil {
		return " The column could not be sampled, so its format is hidden."
	}

	stats := shapeCounts(values)
	a.shapeRepeated = stats.rows != stats.distinct
	for _, v := range values {
		if v == nil {
			continue
		}
		// Prose need not have spaces between its words.
		if utf8.RuneCountInString(*v) >= 160 {
			return prose
		}
		// Even a reserved address would look real after changing its domain.
		if cardShape.MatchString(*v) || unsafeShape(*v) {
			return private
		}
	}
	if stats.rows < shapeSampleMinimum {
		return tooSmall
	}
	// Even one repeated child key discloses how often its parent occurs.
	if a.shapeRepeated {
		for _, ref := range keysOf(Assignment{Table: t, Column: c}) {
			if hasColumn(ref.ChildColumns, c.Name) {
				return " A repeated foreign key would reveal how often a record is used."
			}
		}
	}
	if stats.mostCommon*100 > maxAnswerPercent*stats.rows {
		return " One answer occurs in more than 10 percent of the sample. Its frequency could reveal it on a short list."
	}
	if stats.nonCodes*100 > maxNonCodePercent*stats.rows {
		return " Too few sampled values are plain numbered codes. They could be names or prose."
	}
	if fewValues(stats) {
		return " Length or frequency could reveal an answer from a short list."
	}
	if stats.prefixes > 3 {
		return " The codes have too many different prefixes."
	}
	maxRarePercent := 5
	if stats.rows < 100 {
		maxRarePercent = 20
	}
	if stats.rare*100 > maxRarePercent*(stats.rows-stats.nonCodes) {
		return " Too many codes have a pattern shared by fewer than five rows."
	}

	// Exercise the same replacement as the writer, including the fallback
	// for outliers. Do not include any input or output in a plan message.
	tr := stringRemapTransform{shape: true}
	col := Column{Link: shapeIdentity(*a)}
	for _, v := range values {
		if v == nil {
			continue
		}
		out, err := tr.Apply(probeKey, col, v)
		if err != nil || out == nil || limited && len(*out) > limit || unsafeShape(*out) {
			return private
		}
		if numberedCode.MatchString(*v) && !numberedCode.MatchString(*out) {
			return private
		}
	}
	// A sample can rule out a shared prefix, never prove one.
	if stats.prefixes == 1 && businessPrefix(stats.prefix) {
		a.sampledPrefix = stats.prefix
	}
	return ""
}

var cardShape = regexp.MustCompile(`[0-9]{4}[ -][0-9]{4}[ -][0-9]{4}[ -][0-9]`)

// charLimit is the most characters a column can hold, when its type says so.
func charLimit(c ColumnInfo) (int, bool) {
	sqlType := c.SQLType
	if c.DomainBase != "" {
		sqlType = c.DomainBase
	}
	t := strings.ToLower(strings.TrimSpace(sqlType))
	for _, prefix := range []string{"character varying(", "character(", "varchar(", "char("} {
		var n int
		if strings.HasPrefix(t, prefix) {
			if _, err := fmt.Sscanf(t[len(prefix):], "%d", &n); err == nil {
				return n, true
			}
		}
	}
	return 0, false
}

// uniqueAddress writes an IPv6 documentation address with 96 bits of choice,
// where the ip transform has 256 answers for every IPv4 address there is.
const uniqueAddress = patternPrefix + "^2001:db8(?::[0-9a-f]{4}){6}$"

// holdsText reports a type that can carry something somebody wrote, and that
// must therefore never be copied without a decision. A number, a date, an enum
// and a shape on a map are not among them. They are still listed by the plan
// when nothing decided them.
func holdsText(t Table, c, cc ColumnInfo) bool {
	if c.Enum {
		return false
	}
	if _, ok := unreadableList(t, c); ok {
		return true
	}
	switch strings.ToLower(cc.Type) {
	case "text", "character varying", "character", "varchar", "char", "bpchar", "citext", "json", "jsonb", "xml", "bytea", "inet", "cidr":
		return true
	case "array":
		elem, _ := arrayElementType(c)
		return textElement(elem)
	}
	if t.Engine != "" && t.Engine != enginePostgres {
		raw := strings.ToLower(c.Type)
		for _, holder := range []string{"map(", "tuple(", "variant(", "nested(", "dynamic", "json", "object("} {
			if strings.HasPrefix(raw, holder) {
				return holder != "tuple(" && holder != "variant(" && holder != "nested(" || strings.Contains(raw, "string")
			}
		}
		return false
	}
	switch bareTypeName(c.SQLType) {
	case "hstore", "tsvector", "ltree":
		return true
	}
	return c.Category == "C"
}

// refuseCopies is the last word: a column that can hold text and that nothing
// replaces is a problem with a name, and never a copy.
func refuseCopies(a Assignment, cc ColumnInfo) Assignment {
	if a.Problem != "" || a.Transform != "" || a.Column.Generated || !holdsText(a.Table, a.Column, cc) {
		return a
	}
	a.Problem = fmt.Sprintf("no rule names this column, it can hold text, and nothing built in writes a safe value of type %s here, "+
		"so it is refused and not copied. Write a rule for it, or preserve once you have decided its values are not personal data",
		typeName(a.Column))
	a.Unmatched = false
	return a
}

// inUnique reports a column that any unique index reads, alone or with others.
func inUnique(c ColumnInfo) bool { return c.Unique || c.UniquePartial || c.InUnique }

// bareTypeName is a type's own name, without its schema or its parameters.
func bareTypeName(sqlType string) string {
	t := strings.ToLower(strings.TrimSpace(sqlType))
	if i := strings.IndexByte(t, '('); i >= 0 {
		t = t[:i]
	}
	if i := strings.LastIndexByte(t, '.'); i >= 0 {
		t = t[i+1:]
	}
	return strings.Trim(t, `"`)
}

// typeName is the type as the schema declares it, for a sentence.
func typeName(c ColumnInfo) string {
	if c.SQLType != "" {
		return c.SQLType
	}
	return strings.ToLower(c.Type)
}

// unreadableList reports a list whose elements can hold text and that no
// element transform rewrites, and what it holds. A list of numbers, dates or
// enum labels is not one.
func unreadableList(t Table, c ColumnInfo) (string, bool) {
	if c.Enum {
		return "", false
	}
	if t.Engine != "" && t.Engine != enginePostgres {
		raw := strings.ToLower(c.Type)
		if strings.HasPrefix(raw, "array(") && (strings.Contains(raw, "string") || strings.Contains(raw, "json") || strings.Contains(raw, "dynamic")) {
			return "text", true
		}
		return "", false
	}
	elem, isArray := arrayElementType(c)
	if !isArray || textElement(elem) {
		return "", false
	}
	base := bareTypeName(elem)
	if knownStructural(ColumnInfo{Type: base}) || strings.HasPrefix(base, "timestamp") || strings.HasPrefix(base, "time ") ||
		strings.HasPrefix(base, "bit") || strings.HasPrefix(base, "interval") {
		return "", false
	}
	return elem, true
}

// proveDomain asks the database whether a replacement is legal in a column whose
// type is a domain, which can carry a constraint of its own. The candidates are
// the ones a CHECK gets, and the first that is legal is used.
func proveDomain(a Assignment, cc ColumnInfo, prober CheckProber, probeKey *Key) Assignment {
	if !a.Column.Domain || a.Problem != "" || !a.Rewrites() || a.Transform == "nullify" || a.ChecksProven {
		return a
	}
	refuse := func(why string) Assignment {
		a.Transform, a.Link, a.Unmatched = "", "", false
		a.Problem = fmt.Sprintf("no rule names this column, its type %s is a domain, and %s, so it is refused and not copied. Write a rule for it, or preserve once you have decided its values are not personal data",
			typeName(a.Column), why)
		return a
	}
	if prober == nil && a.Column.Nullable {
		a.Transform, a.Link = "nullify", ""
		a.Why = "The domain could not be tested, so the column is emptied."
		return a
	}
	if prober == nil {
		return refuse("what it accepts could not be tested because planning had no database connection")
	}
	winner, tried, err := proveChecks(context.Background(), prober, a, cc, domainCheck(a.Column), probeKey)
	if err != nil || winner == "" {
		return refuse("no replacement passed. Tried: " + strings.Join(tried, ", "))
	}
	changed := winner != a.Transform
	a.Transform, a.Link = winner, ""
	if changed {
		a.Why = "The domain required a different replacement. It uses " + winner + "." + a.shapeLoss()
	}
	return a
}

// Even a check that always passes must cast the value to the domain.
func domainCheck(c ColumnInfo) []Check {
	return []Check{{Name: typeName(c), Expr: "true", Definition: "CHECK (true)", Columns: []string{c.Name}}}
}

// settleTextKeys decides the text columns that hold another table's key, once
// every column has its decision.
//
// Replacing one on its own would point its rows at nothing. Three cases, and in
// none of them does the real value of a replaced key stay behind:
//   - the key it points at is replaced and the constraint cascades: the database
//     writes the new value here, and writing it a second time would break it;
//   - the key it points at is kept, by a rule or because it is of a type that is:
//     this is that same value, so it is kept too;
//   - the key it points at is replaced and does not cascade: adoptParentTransforms
//     has paired the two, or the plan refuses the parent by name.
//
// It repeats until nothing changes, because the kept child of one key can be the
// parent of the next.
func settleTextKeys(out []Assignment) []Assignment {
	at := assignmentIndex(out)
	follows := map[int]bool{}
	for changed := true; changed; {
		changed = false
		for i := range out {
			c := &out[i]
			if !c.unknown || (!c.Rewrites() && !c.tight) || c.Transform == "nullify" {
				continue
			}
			if settleTextKey(out, at, follows, i) {
				changed = true
			}
		}
	}
	for i := range follows {
		c := &out[i]
		if referencedWithoutCascade(c.Table, c.Column.Name) {
			c.Problem = "the database replaces this key itself through ON UPDATE CASCADE, and another foreign key references it without ON UPDATE CASCADE, " +
				"so the update would be refused partway. Make that constraint ON UPDATE CASCADE too, or keep the column it references with a preserve rule"
		}
	}
	return out
}

// settleTextKey decides one column and reports whether it did.
//
// "It holds the same value as the key it points at" is true only for a
// validated key of one column. A NOT VALID constraint was never checked against
// the rows that were there, and a key over several columns is not checked at all
// for a row where one of them is null, so either can sit on text somebody typed.
// Such a column is refused by name and never kept.
func settleTextKey(out []Assignment, at map[string]map[string]int, follows map[int]bool, i int) bool {
	c := &out[i]
	refused := ""
	for _, ref := range keysOf(*c) {
		k := indexOf(ref.ChildColumns, c.Column.Name)
		if k < 0 || k >= len(ref.ParentColumns) {
			continue
		}
		proven := len(ref.ChildColumns) == 1 && !ref.NotValid
		parent := ref.Parent + "." + ref.ParentColumns[k]
		j, ok := at[ref.Parent][ref.ParentColumns[k]]
		if !ok {
			refused = parent
			continue
		}
		p := out[j]
		switch {
		case follows[j] || candidate(p):
			// Without a cascade, adoptParentTransforms pairs the two or the plan
			// refuses the parent.
			if !ref.Cascades() {
				continue
			}
			if proven {
				keepKey(c, fmt.Sprintf("It references %s, and the database writes the replaced value here itself (ON UPDATE CASCADE).", parent))
				c.cascaded = p.Transform
				if p.cascaded != "" {
					c.cascaded = p.cascaded
				}
				follows[i] = true
				return true
			}
			refused = parent
		case !p.Column.Generated && (p.Transform == PreserveTransform || (p.Transform == "" && p.Problem == "")):
			// An incomplete catalog used to empty a nullable child. Do not
			// start copying its text without a column reference.
			if proven && (c.Column.ForeignKey != "" || !c.Column.Nullable || inUnique(c.Column)) {
				keepKey(c, fmt.Sprintf("It references %s, which is kept, so it holds the same value and is kept with it.", parent))
				return true
			}
			refused = parent
		}
	}
	if refused == "" {
		return false
	}
	if c.Column.Nullable && !inUnique(c.Column) {
		c.Transform, c.Link, c.tight = "nullify", "nullify", false
		c.Why = fmt.Sprintf("No rule names this column, so it is emptied. It references %s through a foreign key that does not prove it holds the same value.", refused)
		return true
	}
	c.Transform, c.Link, c.Unmatched, c.tight = "", "", false, false
	c.Problem = fmt.Sprintf("no rule names this column, and it references %s through a foreign key that does not prove it holds the same value "+
		"(a key over several columns, one marked NOT VALID, or one whose table is not in this plan). Replacing it would break the key, "+
		"so it is refused and not copied. Decide both columns. If they hold nothing about a person: 'af mask decide %s.%s preserve --why \"...\"'",
		refused, c.Table, c.Column.Name)
	return true
}

// keysOf is every foreign key the column is part of. A store that reads its keys
// column by column gives each as a key of one column. Nothing cascades there,
// because the masking session switches its key checks off.
func keysOf(a Assignment) []Reference {
	if len(a.Table.References) > 0 || a.Column.ForeignKey == "" {
		return a.Table.References
	}
	i := strings.LastIndexByte(a.Column.ForeignKey, '.')
	if i < 0 {
		return nil
	}
	return []Reference{{Child: a.Table.String(), ChildColumns: []string{a.Column.Name},
		Parent: a.Column.ForeignKey[:i], ParentColumns: []string{a.Column.ForeignKey[i+1:]}, OnUpdate: "a"}}
}

func keepKey(c *Assignment, why string) {
	c.tight = false
	c.Transform, c.Link, c.Suggest = PreserveTransform, "", ""
	c.Unmatched, c.FromDefault = false, true
	c.Problem, c.refusal = "", nil
	c.Why = why
}

func indexOf(list []string, want string) int {
	for i, s := range list {
		if s == want {
			return i
		}
	}
	return -1
}

// ReplacedByDefault names the text columns the plan replaces only because no
// rule names them, as schema.table.column. When an application stops working on
// a masked copy, these are the columns to look at first.
func (p Plan) ReplacedByDefault() []string {
	var out []string
	for _, t := range p.Tables {
		for _, a := range t.Columns {
			if a.unknown {
				out = append(out, a.Table.String()+"."+a.Column.Name)
			}
		}
	}
	return out
}

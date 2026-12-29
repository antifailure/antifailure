package masking

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"
)

// Rules decide what happens to each column.
//
// The default is the important half. A column nobody wrote a rule for is
// reported as unclassified rather than left alone, because "left alone" for a
// column called customer_notes means the notes ship. The plan lists them and
// refuses to run until each one has an answer, even if the answer is "this is
// fine".
//
// Matching is by name and type rather than by an exhaustive list, so a column
// added tomorrow is classified today.

// Rule assigns a transform to the columns it matches.
type Rule struct {
	// Table matches the schema qualified table name, with * as a wildcard.
	// Empty matches every table.
	Table string `json:"table,omitempty" yaml:"table,omitempty"`
	// Column matches the column name, with * as a wildcard.
	Column string `json:"column,omitempty" yaml:"column,omitempty"`
	// Type matches the type name, in the Postgres vocabulary, whichever store
	// the column is in. Empty matches every type.
	//
	// One rule file covers every store because each engine's names are mapped
	// onto the Postgres ones before a rule is matched, so `type: text` means
	// Postgres text and ClickHouse String and nobody writes the rule twice.
	// The alternative was a rules file per engine, which is a rules file that
	// goes stale for one engine and not the other, and the failure mode of
	// that is a column masked in one store and real in the next.
	Type string `json:"type,omitempty" yaml:"type,omitempty"`
	// Transform is the name of the transform to apply.
	Transform string `json:"transform" yaml:"transform"`

	// preset marks a rule from SupabaseRules, which applies only to a catalog
	// that is Supabase's.
	preset bool
	// placeholder marks a rule drafted by af mask init for a platform table
	// that the provider says holds no production rows. Such a rule must not
	// win when the table is later found to have changed during the copy.
	placeholder bool
	// Link makes several columns mask identically. Two columns joined by a
	// foreign key must share one, or the join breaks the moment they are
	// masked to different values.
	Link string `json:"link,omitempty" yaml:"link,omitempty"`
	// Why is one sentence explaining the rule, printed by af mask plan.
	Why string `json:"why,omitempty" yaml:"why,omitempty"`
	// SatisfiesChecks means the author confirmed this transform's output
	// passes every CHECK constraint on the column, so the plan does not refuse it.
	SatisfiesChecks bool `json:"satisfies_checks,omitempty" yaml:"satisfies_checks,omitempty"`
	// KeepKeys means the author says that every key inside the JSON of this column
	// is the name of a field. The values are replaced all the same.
	KeepKeys bool `json:"keep_keys,omitempty" yaml:"keep_keys,omitempty"`

	table, column *regexp.Regexp
}

// compile prepares a rule for matching.
func (r *Rule) compile() error {
	if r.Transform == "" {
		return fmt.Errorf("masking: a rule for %s has no transform", r.describe())
	}
	if _, ok := Lookup(r.Transform); !ok {
		return fmt.Errorf("masking: %s names the transform %q, which does not exist; there is %s",
			r.describe(), r.Transform, strings.Join(Names(), ", "))
	}
	if r.KeepKeys && !inPlace(r.Transform) {
		return fmt.Errorf("masking: %s has keep_keys, which works only with phone, string_fpe and postcode", r.describe())
	}
	var err error
	if r.table, err = compileGlob(r.Table); err != nil {
		return fmt.Errorf("masking: the table pattern in %s: %w", r.describe(), err)
	}
	if r.column, err = compileGlob(r.Column); err != nil {
		return fmt.Errorf("masking: the column pattern in %s: %w", r.describe(), err)
	}
	return nil
}

func (r Rule) describe() string {
	parts := []string{}
	if r.Table != "" {
		parts = append(parts, "table "+r.Table)
	}
	if r.Column != "" {
		parts = append(parts, "column "+r.Column)
	}
	if r.Type != "" {
		parts = append(parts, "type "+r.Type)
	}
	if len(parts) == 0 {
		return "the catch all rule"
	}
	return "the rule for " + strings.Join(parts, ", ")
}

func compileGlob(pattern string) (*regexp.Regexp, error) {
	if pattern == "" || pattern == "*" {
		return nil, nil
	}
	var b strings.Builder
	b.WriteString("^")
	for _, r := range pattern {
		switch r {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

// matches reports whether a rule applies, and how specifically.
//
// Specificity decides, not order, for the same reason it does in the egress
// policy: appending a rule must not silently change what an existing one does.
func (r Rule) matches(table Table, col ColumnInfo) (int, bool) {
	score := 0
	if r.table != nil {
		switch {
		case r.table.MatchString(table.String()) || r.table.MatchString(table.Name):
			score += 100
		case r.matchesAbove(col):
			score += 50 // A rule for the table itself is closer.
		default:
			return 0, false
		}
	}
	if r.column != nil {
		if !r.column.MatchString(col.Name) {
			return 0, false
		}
		// A literal column name is the most specific thing anybody writes.
		score += 1000
		if !strings.ContainsAny(r.Column, "*?") {
			score += 1000
		}
	}
	if r.Type != "" {
		if !strings.EqualFold(r.Type, col.Type) {
			return 0, false
		}
		score += 10
	}
	return score, true
}

// matchesAbove reports whether the rule names a table the column is inherited from.
// Leaving a column as it is does not carry down: the table below has rows of its own,
// and nobody has said that those are safe.
func (r Rule) matchesAbove(col ColumnInfo) bool {
	return r.Transform != PreserveTransform && slices.ContainsFunc(col.Above, func(parent string) bool {
		_, name, _ := strings.Cut(parent, ".")
		return r.table.MatchString(parent) || r.table.MatchString(name)
	})
}

// RuleSet is the rules plus the defaults they sit on top of.
type RuleSet struct {
	rules    []Rule
	prober   CheckProber
	probeKey *Key
	// carried are the tables whose rows the provider that made the copy says it
	// copied from production, as schema.table. Nil means nobody said, and then
	// nothing is assumed about which platform tables are empty.
	carried map[string]bool
	// deferKeys plans the foreign keys the executor masks together with their
	// tables (WithDeferredKeys). Off by default.
	deferKeys bool
}

// WithCarriedTables says which platform tables' rows the copy brought across.
//
// A Supabase golden copies the rows of auth.users and auth.identities and no
// others; every other table of the auth, storage and realtime schemas holds
// only what the branch itself made, so there is nothing of production's in it
// to mask. That is a fact about the copy, told by the provider that made it,
// and it is never inferred from a table's name: with no list, every rule and
// default applies to every table. The run also checks the left alone tables are
// empty before it writes anything.
func (rs *RuleSet) WithCarriedTables(tables []string) *RuleSet {
	cp := *rs
	cp.carried = map[string]bool{}
	for _, t := range tables {
		cp.carried[t] = true
	}
	return &cp
}

// leavesAlone reports whether a Supabase platform table is known to hold none of
// production's rows, from what the provider said it copied.
func (rs *RuleSet) leavesAlone(t Table) bool {
	return rs.carried != nil && supabaseUncarried(t) && !rs.carried[t.String()]
}

// LeavesTablesAlone reports whether the provider declared which platform
// tables its copy carries, which is what lets any of them be left alone.
func (rs *RuleSet) LeavesTablesAlone() bool { return rs.carried != nil }

// WithoutLeftAlone returns the rule set with no table exempted: every preset
// rule and default applies everywhere. It is what a caller that cannot say what
// the copy wrote gets.
func (rs *RuleSet) WithoutLeftAlone() *RuleSet {
	cp := *rs
	cp.carried = nil
	return &cp
}

// AlsoCarried adds tables the copy turned out to write to, as schema.table, to
// the ones the provider declared it carries, so their rules apply. With no
// declared list it does nothing: nobody has said any table is left alone.
func (rs *RuleSet) AlsoCarried(tables []string) *RuleSet {
	if rs.carried == nil || len(tables) == 0 {
		return rs
	}
	cp := *rs
	cp.carried = map[string]bool{}
	for t := range rs.carried {
		cp.carried[t] = true
	}
	for _, t := range tables {
		cp.carried[t] = true
	}
	return &cp
} // NewRuleSet compiles a set of rules.
// A rule that cannot be compiled is refused rather than skipped, because a
// masking configuration that silently enforces less than it says is the worst
// possible failure for this particular subsystem.
func NewRuleSet(rules []Rule) (*RuleSet, error) {
	preset := SupabaseRules()
	out := make([]Rule, 0, len(rules)+len(preset)+len(DefaultRules()))
	for _, r := range rules {
		if err := r.compile(); err != nil {
			return nil, err
		}
		if draftedVocabularyRule(r) {
			continue
		}
		// A user rule that is a drafted placeholder for a platform table
		// (preserve with the platformTableWhy reason) must not win when the
		// table is later found to have changed during the copy.
		if r.Transform == PreserveTransform && r.Why == platformTableWhy {
			r.placeholder = true
		}
		out = append(out, r)
	}
	// The preset sits underneath user rules but above defaults, so a user
	// rule for the same column still wins on specificity, and the preset beats
	// a default on the same column because it names a table.
	for _, r := range preset {
		if err := r.compile(); err != nil {
			return nil, err
		}
		r.preset = true
		out = append(out, r)
	}
	// The defaults sit underneath, so a user rule for the same column always
	// wins on specificity and nobody has to restate what is already known.
	for _, r := range DefaultRules() {
		if err := r.compile(); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return &RuleSet{rules: out}, nil
}

// Postgres folds unquoted phoneNumber to phonenumber. Accept only
// complete personal field names. A suffix alone can be part of a word.
func builtinName(name string) string {
	normalized := snakeName(name)
	switch normalized {
	case "email", "username", "name", "phone", "address", "street", "city",
		"first_name", "last_name", "full_name", "email_address", "phone_number",
		"address_line1", "address_line2", "home_phone", "work_phone", "home_email", "work_email":
		return normalized
	case "user_name":
		return "username"
	case "firstname":
		return "first_name"
	case "lastname":
		return "last_name"
	case "fullname":
		return "full_name"
	case "emailaddress":
		return "email_address"
	case "phonenumber":
		return "phone_number"
	case "addressline1":
		return "address_line1"
	case "addressline2":
		return "address_line2"
	case "homephone", "workphone":
		return "phone"
	case "homeemail", "workemail":
		return "email"
	}
	return name
}

// structuralName separates the words of a secret or a code that Postgres
// folded together, as in resettoken.
func structuralName(name string) string {
	snake := snakeName(name)
	if snake == "postcode" || snake == "post_code" {
		return "postcode"
	}
	for _, end := range []string{"token", "secret", "number", "key", "code", "hash"} {
		if start, ok := strings.CutSuffix(snake, end); ok && start != "" {
			return strings.TrimSuffix(start, "_") + "_" + end
		}
	}
	return name
}

// DefaultRules classify the columns that appear in almost every schema.
//
// They exist so that a first run of af mask plan is mostly answered rather
// than mostly questions. Every one is a name that means the same thing in
// every application anybody has written, and each carries the reason it is
// there so a reader can disagree with it specifically.
func DefaultRules() []Rule {
	return []Rule{
		{Column: "email", Transform: "email", Why: "An address a real person reads."},
		{Column: "email_address", Transform: "email", Why: "An address a real person reads."},
		{Column: "*_email", Transform: "email", Why: "An address a real person reads."},
		{Column: "username", Transform: "username", Why: "Identifies a person across systems."},
		{Column: "first_name", Transform: "first_name", Why: "A person's name."},
		{Column: "last_name", Transform: "last_name", Why: "A person's name."},
		{Column: "full_name", Transform: "name", Why: "A person's name."},
		{Column: "name", Type: "text", Transform: "name",
			Why: "A name column on a text type is usually a person's."},
		{Column: "phone", Transform: "phone", Why: "A number that rings a real phone."},
		{Column: "phone_number", Transform: "phone", Why: "A number that rings a real phone."},
		{Column: "*_phone", Transform: "phone", Why: "A number that rings a real phone."},
		{Column: "address", Transform: "address", Why: "Where somebody lives."},
		{Column: "address_line1", Transform: "address", Why: "Where somebody lives."},
		{Column: "address_line2", Transform: "address", Why: "Where somebody lives."},
		{Column: "street", Transform: "address", Why: "Where somebody lives."},
		{Column: "city", Transform: "city", Why: "Where somebody lives."},
		{Column: "postcode", Transform: "postcode", Why: "Where somebody lives."},
		{Column: "postal_code", Transform: "postcode", Why: "Where somebody lives."},
		{Column: "zip", Transform: "postcode", Why: "Where somebody lives."},
		{Column: "zip_code", Transform: "postcode", Why: "Where somebody lives."},
		{Column: "company", Transform: "company", Why: "Identifies a real organisation."},
		{Column: "company_name", Transform: "company", Why: "Identifies a real organisation."},
		{Column: "ip", Transform: "ip", Why: "Locates a person."},
		{Column: "ip_address", Transform: "ip", Why: "Locates a person."},
		{Column: "last_ip", Transform: "ip", Why: "Locates a person."},
		{Column: "password", Transform: "hash_hex", Why: "Never needs to survive, and must not."},
		{Column: "password_hash", Transform: "hash_hex", Why: "Never needs to survive, and must not."},
		{Column: "*_token", Transform: "hash_hex", Why: "Grants access if it escapes."},
		{Column: "*_secret", Transform: "hash_hex", Why: "Grants access if it escapes."},
		{Column: "api_key", Transform: "hash_hex", Why: "Grants access if it escapes."},
		{Column: "*_key", Type: "text", Transform: "hash_hex", Why: "Grants access if it escapes."},
		{Column: "session_token", Transform: "nullify", Why: "A live session must not survive into a copy."},
		{Column: "notes", Transform: "free_text", Why: "Free text holds whatever somebody typed."},
		{Column: "description", Transform: "free_text", Why: "Free text holds whatever somebody typed."},
		{Column: "bio", Transform: "free_text", Why: "Free text holds whatever somebody typed."},
		{Column: "comment", Transform: "free_text", Why: "Free text holds whatever somebody typed."},
		{Column: "body", Transform: "free_text", Why: "Free text holds whatever somebody typed."},
		{Column: "card_number", Transform: "credit_card", Why: "A payment instrument."},
		{Column: "*_url", Transform: "url", Why: "A URL can carry a token in its query."},
		{Column: "avatar", Transform: "url", Why: "A URL can carry a token in its query."},
	}
}

// Assignment is what a column gets, and why.
type Assignment struct {
	Table  Table
	Column ColumnInfo
	// Transform is the name to apply, or empty when nothing matched.
	Transform string
	// Link, when set, makes this column mask identically to others sharing it.
	Link string
	// Why explains the decision in one sentence.
	Why string
	// FromDefault reports whether a built in rule decided, rather than one the
	// user wrote. A plan shows these separately so somebody can see what was
	// decided for them.
	FromDefault bool
	// Matched reports whether any rule (built in, preset, or user) matched this
	// column. A column that matched a built in rule or the preset must never be
	// copied unchanged or drafted as preserve automatically.
	Matched bool
	// Unmatched reports that no rule named this column at all, so the
	// transform it carries is the fail-closed default rather than a decision
	// anybody made. A plan still lists it as a question, because "emptied
	// because nobody looked" is not the same fact as "emptied on purpose".
	Unmatched bool
	// Problem, when set, says why this column cannot be masked as assigned.
	Problem string
	// ChecksSatisfied means the transform's output was confirmed to pass every
	// CHECK constraint on the column.
	ChecksSatisfied bool
	// KeepKeys leaves the keys inside JSON as they are.
	KeepKeys bool
	// ChecksProven means the plan tested this transform's output against the
	// column's CHECK constraints in the database and every generated value
	// passed.
	ChecksProven bool
	// Automatic means the planner chose this transform for the column itself,
	// because of its type or its CHECK constraint, and nobody wrote a rule for
	// it. af mask init lists these so a person can see what was decided for
	// them and override it. Never set for a user rule, preserve or nullify.
	Automatic bool
	// Suggest names a transform that the built-in rules would use for this
	// column's elements if it were not an array. When set on an array column,
	// the draft will emit an each: rule.
	Suggest string
	// ProbeFailure is set when a user rule's transform was probed and failed.
	// It contains a detailed message with the constraint name and a failing
	// output example. When set, checkFeasible uses this as the Problem.
	ProbeFailure string
	// unknown says that no rule named the column and the default for its type
	// decided it. It stays set whatever a later step makes of the decision.
	unknown         bool
	savedShape      bool
	vocabulary      bool
	readTimedOut    bool
	checkWidth      bool
	shapeRestricted bool
	shapeRepeated   bool
	shapeLink       string
	sampledPrefix   string
	codePrefix      string
	// cascaded records the replacement Postgres writes through a parent key.
	cascaded string
	// tight says that Problem is only that the type has no room for a unique
	// replacement, which stops mattering when the column follows a kept key.
	tight bool
	// exact says that a rule somebody wrote for this one column decided it.
	exact bool
	// ruleType is the type that the deciding rule names, which a rule has to name too to win.
	ruleType string
	// refusal is set when adaptToReferences refused the column, so the post pass
	// that WithDeferredKeys turns on can tell that refusal from every other one.
	refusal *referenceRefusal
}

// Masked reports whether a rule decided this column, including a decision that
// it is fine as it is.
func (a Assignment) Masked() bool { return a.Transform != "" && a.Problem == "" }

// Rewrites reports whether masking writes this column.
//
// preserve is a decision and not a rewrite. It records that somebody reviewed
// the column and found it safe, and its transform returns the value it was
// given. Writing that value back is a new version of every row and a new entry
// in every index on the column, for no change, so a preserved column is never
// written, never addressed, and never a reason a plan cannot run.
func (a Assignment) Rewrites() bool { return a.Masked() && a.Transform != PreserveTransform }

// adaptToArray adjusts the assignment for array columns that would get a
// scalar transform from the built-in rules. It runs for FromDefault or
// Unmatched columns on Postgres (engine "" or "postgres").
//
// fromBuiltin is true when a built in rule or the preset matched the column
// by exact name. When true and the matched transform is neither preserve nor
// nullify, assign Transform "each:"+T directly instead of Suggest.
func adaptToArray(a Assignment, cc ColumnInfo, compiledDefaults []Rule, fromBuiltin bool) Assignment {
	// Only for Postgres tables.
	if a.Table.Engine != "" && a.Table.Engine != "postgres" {
		return a
	}
	elem, isArray := arrayElementType(a.Column)
	if !isArray || !textElement(elem) {
		return a
	}
	// Only for FromDefault or Unmatched columns.
	if !a.FromDefault && !a.Unmatched {
		return a
	}
	// If it already has an each: transform, keep it.
	if strings.HasPrefix(a.Transform, "each:") {
		return a
	}

	// Probe the default rules with the column typed as its element type.
	probeColumn := a.Column
	probeColumn.Type = "text"
	probeColumn.SQLType = elem

	// Try the name as-is, then singularized.
	candidates := []string{a.Column.Name}
	if singular := singularize(a.Column.Name); singular != a.Column.Name {
		candidates = append(candidates, singular)
	}
	for _, name := range candidates {
		if alias := builtinName(name); alias != name {
			candidates = append(candidates, alias)
		}
	}

	for _, name := range candidates {
		probeColumn.Name = name
		for _, r := range compiledDefaults {
			if r.Transform == "preserve" || r.Transform == "nullify" {
				continue
			}
			// Check if this default rule would match the probe column.
			score, ok := r.matches(a.Table, probeColumn)
			if ok && score > 0 {
				// Found a matching default rule.
				if fromBuiltin && a.Transform != "preserve" && a.Transform != "nullify" {
					// Exact name match from built in rule: apply each: transform directly.
					a.Transform = "each:" + r.Transform
					a.Link = ""
					a.Suggest = ""
					a.Why = a.Why + " Applied to every element because the column is an array."
					return a
				}
				// The name says what the elements are (a plural, or a singular
				// that matches), so each is rewritten the way that rule
				// rewrites one. It was suggested and copied unchanged, which
				// for a list called emails meant the addresses shipped.
				a.Transform = "each:" + r.Transform
				a.Link = ""
				a.Unmatched = false
				a.Suggest = ""
				why := strings.TrimSuffix(r.Why, ".")
				a.Why = fmt.Sprintf("This array's name matches the built in rule for %s (%s), so its elements probably hold the same thing and each is rewritten that way.", name, why)
				return a
			}
		}
	}
	return a
}

// singularize returns a singular form for common plural column name patterns.
func singularize(name string) string {
	if strings.HasSuffix(name, "ies") && len(name) > 3 {
		return name[:len(name)-3] + "y"
	}
	if strings.HasSuffix(name, "s") && len(name) > 3 {
		return name[:len(name)-1]
	}
	return name
}

// Assign classifies every column of every table.
func (rs *RuleSet) Assign(tables []Table) []Assignment {
	defaults := map[string]bool{}
	preset := SupabaseRules()
	for _, r := range preset {
		defaults[r.describe()+"/"+r.Transform] = true
	}
	for _, r := range DefaultRules() {
		defaults[r.describe()+"/"+r.Transform] = true
	}

	// Extract the compiled default rules (they are at the end of rs.rules).
	numDefaults := len(preset) + len(DefaultRules())
	compiledDefaults := rs.rules[len(rs.rules)-numDefaults:]

	numUser := len(rs.rules) - numDefaults
	supabase := detectSupabase(tables)
	chunked := chunkedTextKeys(tables)
	var subjects map[string]vocabularySubject
	if rs.prober != nil {
		subjects = vocabularySubjects(tables, rs.rules[:numUser]...)
	}

	var out []Assignment
	for _, t := range tables {
		if subjects != nil {
			t.subject = tableSubject(t, subjects)
		}
		// The dialect is looked up once per table and its failure is carried
		// onto every column of that table rather than reported once and
		// forgotten. An engine nobody has a dialect for is refused: guessing
		// Postgres would mean matching `type: text` against a vocabulary that
		// does not have the word, so nothing would match, so every column
		// would fall through to a branch that says nobody decided. A column
		// that looks classified and was not is the failure this whole file is
		// written against.
		d, dialectErr := DialectFor(t.Engine)
		unaddressable := ""
		if dialectErr == nil {
			unaddressable = d.Unaddressable(t)
		}

		for _, c := range t.Columns {
			a := Assignment{Table: t, Column: c}
			keepChunks := inUnique(c) && !canStageShape(t) || chunked[c.ForeignKey]
			if dialectErr != nil {
				a.Problem = dialectErr.Error()
				out = append(out, a)
				continue
			}

			// Matched and classified on the CANONICAL type, so that one
			// masking.yaml covers both stores: a rule saying `type: text`
			// means the same thing whether the column is Postgres text or
			// ClickHouse String. Every message below still names the RAW type,
			// because a person reading it is looking at their own schema.
			cc := canonical(t, c)
			normalized := cc
			switch strings.ToLower(cc.Type) {
			case "smallint", "integer", "bigint", "uuid":
				// Unmatched text is emptied. An unmatched number or uuid is
				// kept, so resetToken has to count as reset_token here.
				normalized.Name = structuralName(c.Name)
			default:
				// A flag or a date cannot hold the text an email rule writes,
				// as in hideOrganizerEmail.
				if !knownStructural(cc) {
					normalized.Name = builtinName(c.Name)
				}
			}

			// A table Supabase creates on every branch, whose rows the golden
			// never copies from production, has nothing of production's in it
			// for a rule to mask. Its columns are decided here rather than by
			// the preset and the defaults, which would draft rewrites for
			// storage.objects and realtime.subscription and then fail on
			// triggers owned by roles nobody can act as (fifth Posthouse proof).
			// A rule somebody wrote still applies.
			leaveAlone := supabase && rs.leavesAlone(t)

			best := -1
			var savedShape bool
			var savedLink string

			for i, r := range rs.rules {
				// A saved shape request must go through current defaults and probes.
				if i == numUser && a.Transform == shapeRemap {
					savedShape, savedLink = true, a.Link
					a = Assignment{Table: t, Column: c}
					best = -1
				}
				if leaveAlone && i >= numUser {
					continue
				}
				// The preset describes Supabase's own tables and means nothing for
				// a database that is not one.
				if r.preset && !supabase {
					continue
				}
				// A drafted placeholder rule for a platform table must not apply when
				// the table is not left alone (the copy changed it or there is no baseline).
				// The built-in and preset rules apply instead, and where no rule can mask
				// a column the run refuses, naming the table and saying production rows
				// reached it.
				if r.placeholder && !leaveAlone {
					continue
				}
				score, ok := r.matches(t, cc)
				// User patterns refer to the actual spelling. Never infer a keep.
				if !ok && i >= numUser && !r.preset && normalized.Name != cc.Name && r.Transform != PreserveTransform {
					score, ok = r.matches(t, normalized)
				}
				if !ok {
					continue
				}
				// A rule somebody wrote beats every built in one whatever the
				// scores say. A default that names a column's type scores ten
				// above a user rule that does not, so a user's own decision for
				// `timezone` lost to a default for `timezone` of type text.
				if i < numUser {
					score += userPriority
				}
				if score <= best {
					continue
				}
				best = score
				a.Transform, a.Link, a.Why = r.Transform, r.Link, r.Why
				a.FromDefault = defaults[r.describe()+"/"+r.Transform]
				a.ChecksSatisfied, a.KeepKeys, a.ruleType = r.SatisfiesChecks, r.KeepKeys, r.Type
				a.exact = i < numUser && r.Table != "" && r.Column != "" && !strings.ContainsAny(r.Table+r.Column, "*?") &&
					(r.table.MatchString(t.String()) || count(tables, t.Name) == 1)
			}

			if leaveAlone && best < 0 {
				a.Transform, a.Link, a.Why = PreserveTransform, "", platformTableWhy
				a.FromDefault = true
				best = 1
			}

			// A column matched a rule (built in, preset, or user) if any rule
			// had a positive score. FromDefault is only true for built in and
			// preset rules; user rules have FromDefault false.
			a.Matched = best > 0

			// A migration tool's own record is kept, whatever a built in rule
			// makes of a column called name. A rule somebody wrote still wins.
			if (best < 0 || a.FromDefault) && migrationLedger(t, c.Name) {
				a.Transform, a.Link, a.Why = PreserveTransform, "", migrationLedgerWhy
				a.FromDefault, a.Matched = true, true
			}

			// Only evidence that the values form a vocabulary can keep them.
			if a.Transform == "" && !a.Matched && rs.prober != nil {
				var why string
				var proven bool
				if kind := vocabularyKind(c.Name); kind != "" && looksSensitive(cc) && !isJSON(cc) {
					why, proven = vocabularyEvidence(rs.prober, &a, kind)
				}
				if !proven && !savedShape && ordinaryEvidence(rs.prober, &a, cc) {
					why, proven = ordinaryWhy, true
				}
				if proven {
					a.Transform, a.Link, a.Why = PreserveTransform, "", why
					a.vocabulary = true
					a.FromDefault, a.Matched = true, true
				}
			}
			if a.Transform == "" && !knownStructural(cc) {
				a.Unmatched, a.unknown = true, true
				switch {
				case c.Generated:
					// The database computes it, so nothing can be written to
					// it at all. Assigning a transform here would turn a
					// column nobody classified into a plan that refuses to
					// run, which is a fail-closed default that closes the
					// wrong thing: the whole environment rather than the one
					// column.
					a.Why = "No rule names this column, and the database computes it, " +
						"so it cannot be emptied. Its value comes from columns that can be."
				case unrecognisedDefault(&a, c, cc):
					// Decided by the default for its type: an enum and a
					// reference by name are kept as the fixed vocabulary they
					// are, and a bytea is emptied or hashed.
					a.Unmatched = false
					a.FromDefault, a.Matched = true, true
				case replaceUnknown(&a, c, cc, rs.prober, rs.probeKey, keepChunks):
					// Everything that holds text is replaced, NULL or not. It
					// stays listed as a question, because nobody answered it.
				default:
					// A type nobody classified. A list of text is decided
					// below; one that holds text and is not is refused by
					// refuseCopies. What is left holds numbers or shapes, and
					// the plan says that it is copied.
					a.Why = "This classifier does not recognise the type " + c.Type +
						", so nothing decided what happens to this column and it is " +
						"copied unchanged. Give it a transform, or a rule saying it is fine."
				}
			}

			a.savedShape = savedShape
			a.shapeLink = savedLink
			if savedShape && !a.Matched {
				if !plainText(t, c, cc) || c.Generated {
					a.Problem = "This saved text rule no longer fits the column. Choose a new masking rule."
				} else if a.Transform == shapeRemap {
					a.Link = savedLink
					a.Unmatched = false
					a.Matched, a.FromDefault = true, true
					a.Why = "The saved rule passed the current sample check. " + shapeWhy
				} else {
					a.Why = "The saved shape rule no longer fits, so " + strings.TrimPrefix(a.Why, "No rule names this column, so ")
				}
			}
			// fromBuiltin is true when a built in rule or the preset matched.
			// A user rule has FromDefault false. This flag controls whether the
			// adaptation functions refuse the column (set Problem) instead of
			// letting it fall through to copied unchanged.
			fromBuiltin := a.Matched && a.FromDefault

			// Adapt the default decision for array columns: if a built-in rule
			// would give it a scalar transform, replace with Unmatched and a
			// Suggest for the each: variant. Only applies when the decision
			// came from a default rule or nothing matched.
			if a.FromDefault || a.Unmatched {
				a = adaptToArray(a, cc, compiledDefaults, fromBuiltin)
			}
			// A list of text nothing named gets what a text column gets: its
			// elements are replaced, and it is never copied because a list
			// "cannot be emptied here" (a list called reasons held an email in
			// the fifth Posthouse proof, and only the verifier saw it).
			if a.Unmatched && a.Transform == "" && strings.EqualFold(c.Type, "ARRAY") && !c.Enum {
				if elem, _ := arrayElementType(c); textElement(elem) {
					a.Transform, a.Link = "each:free_text", ""
					if inUnique(c) {
						a.Transform = "each:string_remap"
					}
					a.Unmatched = false
					a.FromDefault, a.Matched = true, true
					a.Suggest = ""
					a.Why = "No rule names this column, and a list of text holds whatever the code that wrote it decided to include, so each element is replaced by generated text."
				}
			}

			// Adapt the default decision to the column's shape (generated,
			// JSON, NOT NULL, unique) before CHECK constraints. Only applies
			// when the decision came from a default rule or nothing matched.
			// A user rule that is infeasible must still be refused by checkFeasible.
			if a.FromDefault || a.Unmatched {
				a = adaptToShape(a, cc, fromBuiltin)
			}

			// A default that picks a text transform for a column whose type
			// cannot hold text gets the transform that writes a valid value of
			// that type instead of a refusal. Before CHECK adaptation so the
			// CHECK is probed against the new transform.
			if a.FromDefault || a.Unmatched {
				a = adaptToType(a)
			}

			// Adapt the default decision when CHECK constraints are present.
			// Only applies when the decision came from a default rule, not a
			// user rule.
			if a.FromDefault || a.Unmatched {
				a = adaptToChecks(a, fromBuiltin, rs.prober, cc, rs.probeKey)
			}

			if a.unknown {
				a = proveDomain(a, cc, rs.prober, rs.probeKey)
			}

			// Probe user rules on columns with CHECK constraints.
			// A user rule is: Matched && !FromDefault && !Unmatched.
			// We only probe if the rule did not declare satisfies_checks.
			// We never probe a preserve transform.
			isUserRule := a.Matched && !a.FromDefault && !a.Unmatched
			hasChecks := len(t.ChecksOn(c.Name)) > 0
			if isUserRule && hasChecks && a.Transform != PreserveTransform && !a.ChecksSatisfied {
				a = probeUserRule(rs.prober, a, t, c, rs.probeKey)
			}

			// Shape links depend on the whole catalog.
			if a.Transform != "" && a.Transform != shapeRemap && a.Link == "" {
				a.Link = a.Transform
			}
			if a.ChecksProven {
				a.ChecksSatisfied = true
			}
			a = adaptToReferences(a)
			a = adaptToTriggers(a)
			a = checkFeasible(a)
			a = refuseCopies(a, cc)
			if a.Problem == "" && a.Rewrites() && unaddressable != "" {
				// The engine cannot say which row a statement means, so the
				// rewrite cannot be carried out. Refused here with every other
				// infeasible assignment rather than discovered by the executor,
				// for the reason above checkFeasible: a run that fails halfway
				// leaves a table neither real nor safe.
				a.Problem = unaddressable
			}
			out = append(out, a)
		}
	}
	// Once every column has its decision, a default child takes its parent's Link
	// (always). With WithDeferredKeys a default child also takes its parent's
	// transform, and a referenced column the executor can mask with its keys is let
	// through. All of these need the whole set.
	planShapeKeys(out)
	rs.keepCodePrefixes(out)
	out = settleTextKeys(out)
	out = alignDefaultChildLinks(out)
	if rs.deferKeys {
		out = adoptParentTransforms(out)
		out = deferReferenceProblems(out)
	}
	for i := range out {
		fitBuiltin(&out[i], rs.prober)
	}
	finishShapes(out)
	return out
}

// A replacement that is longer than the column stops the write, so use one
// that fits. Changing one side of a join or a rule already proved against a
// check would invalidate the plan.
func fitBuiltin(a *Assignment, p CheckProber) {
	name := a.Transform
	if a.cascaded != "" {
		name = a.cascaded
	}
	inner := strings.TrimPrefix(name, "each:")
	width := builtinWidth[inner]
	if width == 0 || a.userRule() || a.Problem != "" {
		return
	}
	c := a.Column
	limit, bounded := charLimit(c)
	if !bounded || limit >= width {
		return
	}
	parent := slices.ContainsFunc(a.Table.ReferencedBy, func(ref Reference) bool { return hasColumn(ref.ParentColumns, c.Name) })
	if parent || a.cascaded != "" || c.ForeignKey != "" || len(a.Table.ChecksOn(c.Name)) > 0 ||
		c.Domain || inUnique(c) && limit < remapShort {
		// No other replacement is safe here, and most values may still fit.
		return
	}
	if short, ok := shortBuiltin[inner]; ok && limit >= short.width {
		// Check again on every copy, even if this one needs the longer form.
		a.checkWidth = true
		if !needsLongForm(p, a, short.mark) {
			return
		}
	}
	replacement := "free_text"
	if inUnique(c) {
		replacement = "string_remap"
	} else if c.Nullable {
		replacement = "nullify"
	}
	if inner != name && replacement != "nullify" {
		replacement = "each:" + replacement
	}
	a.Transform, a.Link = replacement, replacement
	a.Why = fmt.Sprintf("%s can write %d characters. Only %d fit, so this column uses %s.", name, width, limit, replacement)
}

// Only give up the rule if the read finds a value that needs more room.
func needsLongForm(p CheckProber, a *Assignment, mark string) bool {
	t := a.Table
	query := fmt.Sprintf(`SELECT 1 FROM %s
 WHERE pg_catalog.strpos(%s::text COLLATE pg_catalog."C", $2::text) > 0
   AND EXISTS (SELECT FROM pg_catalog.pg_class WHERE oid = $1::text::regclass
               AND relkind IN ('r','p') AND NOT pg_catalog.row_security_active(oid))
 LIMIT 1`, alone(t)+t.Qualified(), quoteIdent(a.Column.Name))
	return len(a.columnEvidence(p, query, []byte(t.Qualified()), []byte(mark))) == 1
}

// checkFeasible records why an assignment cannot be carried out.
//
// Caught here rather than at execution, because a masking run that fails
// halfway leaves a table partly masked, which is worse than not starting: the
// data is neither real nor safe, and nothing says which rows are which.
func checkFeasible(a Assignment) Assignment {
	// If ProbeFailure is set (from a user rule probe that failed), use it as the Problem.
	// This takes precedence over other checks because the probe already ran and failed.
	if a.ProbeFailure != "" {
		a.Problem = a.ProbeFailure
		return a
	}

	if a.Transform == "" || a.Transform == PreserveTransform {
		// Nothing is written, so nothing about writing it can be infeasible.
		return a
	}
	if a.Column.Generated {
		a.Problem = "the database computes this column, so it cannot be written to"
		return a
	}

	if problem := typeMismatch(a); problem != "" {
		a.Problem = problem
		return a
	}

	// Array feasibility checks.
	elem, isArray := arrayElementType(a.Column)
	if isArray {
		if a.Transform == "nullify" || a.Transform == "preserve" || a.Transform == "empty_list" {
			// These are fine on arrays.
		} else if strings.HasPrefix(a.Transform, "each:") {
			if !textElement(elem) {
				a.Problem = fmt.Sprintf("each: rewrites arrays of text and this column holds %s", elem)
				return a
			}
		} else {
			a.Problem = fmt.Sprintf("this column is an array and %s writes a single value, which would corrupt it; use each:%s to rewrite the elements one at a time, or nullify, or preserve", a.Transform, a.Transform)
			return a
		}
	} else if strings.HasPrefix(a.Transform, "each:") {
		a.Problem = "each: is for array columns and this column is not one"
		return a
	}

	t, ok := Lookup(a.Transform)
	if !ok {
		a.Problem = "there is no transform called " + a.Transform
		return a
	}
	if uniqueRefuses(a.Column, a.Transform, t) {
		a.Problem = fmt.Sprintf(
			"%s does not preserve uniqueness and this column has a unique constraint, "+
				"so the update would fail partway through and leave the table half masked",
			a.Transform)
		return a
	}
	if a.Transform == "nullify" && !a.Column.Nullable {
		a.Problem = "the column is not nullable, so it cannot be set to null"
		return a
	}
	if !a.ChecksSatisfied {
		if c := violatedCheck(a); c != nil {
			a.Problem = fmt.Sprintf(
				"%s can violate the CHECK constraint %s on this column, %s, and the plan cannot evaluate a constraint; keep the column with preserve, or set satisfies_checks: true on the rule once you have confirmed its output passes",
				a.Transform, c.Name, c.Definition)
			return a
		}
	}
	return a
}

// violatedCheck returns the first CHECK constraint that the assignment's
// transform can violate. For nullify, a check only counts when it explicitly
// mentions NULL. For every other transform, the first covering check counts.
func violatedCheck(a Assignment) *Check {
	checks := a.Table.ChecksOn(a.Column.Name)
	for _, c := range checks {
		if a.Transform == "nullify" {
			if checkMentionsNull(c.Definition) {
				return &c
			}
			continue
		}
		return &c
	}
	return nil
}

// adaptToChecks adjusts the default assignment when CHECK constraints are
// present on the column. It only runs for decisions that came from a default
// rule (FromDefault or Unmatched).
//
// A fixed vocabulary can keep an unmatched column. It cannot override
// a rule for personal data. Probe plain text before falling back to NULL.
func adaptToChecks(a Assignment, fromBuiltin bool, prober CheckProber, cc ColumnInfo, probeKey *Key) Assignment {
	// (a) A refusal from adaptToShape must not be overwritten.
	if a.Problem != "" {
		return a
	}

	// (b) A generated column is never transformed; adaptToShape already
	// returned early with Transform "", but guard here too.
	if a.Column.Generated {
		return a
	}

	checks := a.Table.ChecksOn(a.Column.Name)
	if len(checks) == 0 {
		return a
	}

	// If the transform is already preserve, there's nothing to adapt.
	if a.Transform == PreserveTransform {
		return a
	}

	// A fixed list can identify a category only on an unmatched column.
	// A private text field can have a short list of answers too.
	if !fromBuiltin && !privateTextName(a.Column.Name) && !privateVocabularyType(a.Column) {
		for _, c := range checks {
			if c.Enumerates(a.Column.Name) {
				a.Transform, a.Link = PreserveTransform, ""
				a.Unmatched, a.FromDefault = false, true
				a.Why = fmt.Sprintf(
					"A CHECK constraint (%s) limits this column to a fixed list of values, which is a category and not personal data, so it is kept.",
					c.Name)
				return a
			}
		}
	}
	if a.Transform == "" {
		if fromBuiltin {
			return a
		}
		return decideUnmatchedConstrained(a, cc, checks, prober, probeKey)
	}

	// If the transform is nullify, keep it unless a check explicitly mentions NULL.
	if a.Transform == "nullify" {
		if !checkMentionsNullAny(checks) {
			a.ChecksSatisfied = true // NULL passes CHECK
			return a
		}
		// Fall through to the default handling below.
	}

	// For a nullable column with a non-enumerated check that does not mention
	// NULL, the safe default is to nullify rather than risk violating the
	// check with a built-in transform like free_text.
	// Try the shape of unrecognised text first when the database can check it.
	if a.Column.Nullable && !checkMentionsNullAny(checks) && (a.Transform != shapeRemap || prober == nil) {
		a.Transform = "nullify"
		a.Link = ""
		a.Unmatched = false
		a.FromDefault = true
		a.ChecksSatisfied = true // NULL passes CHECK
		a.Why = "This column is nullable and has a CHECK constraint that does not mention NULL, so it is safely emptied."
		return a
	}

	// For any other transform (or nullify with a NULL-mentioning check),
	// the built-in transforms cannot promise to satisfy the check.
	// If we have a prober, try to prove the checks with generated values.
	if prober != nil {
		ctx := context.Background()
		winner, tried, err := proveChecks(ctx, prober, a, cc, checks, probeKey)
		if err != nil {
			if a.unknown && plainText(a.Table, a.Column, cc) {
				if a.Column.Nullable && !checkMentionsNullAny(checks) {
					a.Transform, a.Link, a.Why = "nullify", "", "The check could not be tested, so the column is emptied."
					a.ChecksSatisfied = true
					return a
				}
				return unmatchedProblem(a, checks[0], tried, "the check could not be tested. Tried "+strings.Join(tried, ", "))
			}
			c := checks[0]
			a.Transform = ""
			a.Link = ""
			a.Unmatched = false
			a.Problem = fmt.Sprintf("%s.%s matched a built in rule (%s), but the CHECK constraint %s, %s, constrains it and the check could not be tested: %v", a.Table, a.Column.Name, a.Why, c.Name, c.Definition, err)
			return a
		}
		if winner != "" {
			changed := a.Transform == shapeRemap && winner != shapeRemap
			a.Transform = winner
			if changed {
				a.Why = "This column uses " + winner + " to satisfy a check." + a.shapeLoss()
			}
			a.Link = ""
			a.ChecksProven = true
			a.Automatic = true
			// Build constraint names list.
			var names []string
			for _, c := range checks {
				names = append(names, c.Name)
			}
			a.Why = a.Why + " The CHECK constraint " + strings.Join(names, ", ") + " was tested against generated values from the transform and every one passed."
			if !fromBuiltin && !a.Column.Nullable {
				a.Unmatched, a.FromDefault = false, true
			}
			return a
		}
		// None passed or all errored.
		// Fallback: if the column is nullable and no check mentions NULL,
		// nullify is safe because a CHECK passes on NULL and that needs no database.
		if a.Column.Nullable && !checkMentionsNullAny(checks) {
			a.Transform = "nullify"
			a.Link = ""
			a.Unmatched = false
			a.FromDefault = true
			a.Why = "This column is nullable and has a CHECK constraint that does not mention NULL, so it is safely emptied."
			return a
		}
		// No fallback applies.
		if fromBuiltin {
			c := checks[0]
			a.Transform = ""
			a.Link = ""
			a.Unmatched = false
			triedStr := strings.Join(tried, ", ")
			a.Problem = fmt.Sprintf("%s.%s matched a built in rule (%s), but the CHECK constraint %s, %s, constrains it and no built in transform can promise to satisfy it, so it is not copied unchanged. Write a rule with a transform that fits and satisfies_checks: true, or write preserve yourself once you have decided its values are not personal data. It was tested against generated values from these transforms and none passed: %s.", a.Table, a.Column.Name, a.Why, c.Name, c.Definition, triedStr)
			return a
		}
		return unmatchedProblem(a, checks[0], tried, "")
	}

	// No prober available.
	if fromBuiltin {
		// Matched column: set Problem instead of copying unchanged.
		c := checks[0]
		a.Transform = ""
		a.Link = ""
		a.Unmatched = false
		a.Problem = fmt.Sprintf("%s.%s matched a built in rule (%s), but the CHECK constraint %s, %s, constrains it and no built in transform can promise to satisfy it, so it is not copied unchanged. Write a rule with a transform that fits and satisfies_checks: true, or write preserve yourself once you have decided its values are not personal data. The check could not be tested against the database because planning had no database connection.", a.Table, a.Column.Name, a.Why, c.Name, c.Definition)
		return a
	}

	// Unmatched column and no database: the check cannot be tested, so there is
	// no safe default and the column is a decision for the person.
	return unmatchedProblem(a, checks[0], nil, "the check could not be tested against the database because planning had no database connection")
}

// checkMentionsNullAny returns true if any of the checks mentions NULL.
func checkMentionsNullAny(checks []Check) bool {
	for _, c := range checks {
		if checkMentionsNull(c.Definition) {
			return true
		}
	}
	return false
}

// adaptToShape adjusts the default assignment to the column's inherent
// shape: generated, JSON, NOT NULL, and uniqueness. It only runs for
// decisions that came from a default rule (FromDefault) or nothing matched
// (Unmatched). A user rule that is infeasible must still be refused by
// checkFeasible.
//
// fromBuiltin is true when a built in rule or the preset matched the column.
// When true, the two fallbacks that would copy the column unchanged instead
// set a Problem and leave Transform empty with Unmatched false, so the column
// is refused rather than silently preserved.
func adaptToShape(a Assignment, cc ColumnInfo, fromBuiltin bool) Assignment {
	// a. Generated: the database computes this column, so it cannot be
	// written to and no transform is ever applied.
	if a.Column.Generated {
		a.Transform = ""
		a.Link = ""
		a.Unmatched = true
		a.Why = "The database computes it from other columns, so this column cannot be written to and no transform is ever applied to it. It follows the columns it is computed from, which masking rewrites."
		return a
	}

	// If preserve, nothing to adapt.
	if a.Transform == PreserveTransform {
		return a
	}

	// b. JSON: free-form JSON holds whatever the code that wrote it
	// decided to include, and a text transform would write something
	// that is not JSON, so it is emptied.
	if isJSON(cc) && a.Transform != "nullify" && a.Transform != "empty_json" {
		a.Transform = "empty_json"
		a.Link = ""
		a.Why = "Free form JSON holds whatever the code that wrote it decided to include, and a text transform would write something that is not JSON, so it is emptied."
		return a
	}

	// c. Nullify on a column that cannot hold null. An unmatched NOT NULL
	// column with no transform is deliberately left alone: it is copied
	// unchanged and the plan says so.
	if a.Transform == "nullify" && !a.Column.Nullable && looksSensitive(cc) {
		if isJSON(cc) {
			a.Transform = "empty_json"
			a.Link = ""
			a.Why = "Free form JSON holds whatever the code that wrote it decided to include, and a text transform would write something that is not JSON, so it is emptied."
			return a
		}
		a.Transform = "free_text"
		if a.Why == "" {
			a.Why = "No rule names this column, and it cannot hold null, so it is replaced by generated text until somebody says otherwise."
		} else {
			a.Why = a.Why + " The column cannot hold null, so generated text is written instead."
		}
		// Do not return here; fall through to uniqueness check (step d).
	}

	// Also handle the case where nullify was assigned but column is NOT NULL and not sensitive.
	if a.Transform == "nullify" && !a.Column.Nullable {
		if fromBuiltin {
			a.Transform = ""
			a.Link = ""
			a.Unmatched = false
			a.Problem = fmt.Sprintf("%s.%s matched a built in rule (%s), and it cannot hold null and no built in transform fits type %s, so no built in transform can run on it and it is not copied unchanged. Write a rule with a transform that fits, or write preserve yourself once you have decided its values are not personal data.", a.Table, a.Column.Name, a.Why, a.Column.Type)
			return a
		}
		a.Transform = ""
		a.Link = ""
		a.Unmatched = true
		a.Why = "The default would empty this column and it cannot hold null, and no built in transform fits type " + a.Column.Type + ", so it is copied unchanged. Decide whether that is fine."
		return a
	}

	// d. Uniqueness: if the column is unique and the transform does not
	// preserve uniqueness.
	if a.Transform != "" && (a.Column.Unique || a.Column.UniquePartial) {
		t, ok := Lookup(a.Transform)
		if ok && uniqueBlocks(a.Column, a.Transform, t) {
			// For matched built-in columns on text-like types (looksSensitive
			// and not JSON), first try hash_hex which preserves uniqueness.
			// Only when no transform fits (non-text types like inet) set Problem.
			if looksSensitive(cc) && !isJSON(cc) {
				a.Transform = "hash_hex"
				a.Link = ""
				a.Why = a.Why + " The column is unique, so it is replaced by a hash, which keeps every row distinct."
				return a
			}
			if fromBuiltin {
				a.Transform = ""
				a.Link = ""
				a.Unmatched = false
				a.Problem = fmt.Sprintf("%s.%s matched a built in rule (%s), and it is unique but no built in transform keeps a column of type %s unique, so no built in transform can run on it and it is not copied unchanged. Write a rule with a transform that fits, or write preserve yourself once you have decided its values are not personal data.", a.Table, a.Column.Name, a.Why, a.Column.Type)
				return a
			}
			a.Transform = ""
			a.Link = ""
			a.Unmatched = true
			a.Why = "This column is unique and no built in transform keeps a column of type " + a.Column.Type + " unique, so it is copied unchanged. Decide whether that is fine."
			return a
		}
	}

	return a
}

// Unclassified returns the assignments nothing matched.
//
// These are the point of the whole exercise. A column called customer_notes
// that no rule covers holds whatever somebody typed. It is emptied, because
// the safe default is the one that runs when nobody is paying attention, and
// it is listed here because being emptied is not the same as being understood:
// a column that should have been `free_text` so the layout still gets three
// paragraphs, or `preserve` because it holds a currency code, is a rule
// somebody has to write.
func Unclassified(assignments []Assignment) []Assignment {
	var out []Assignment
	for _, a := range assignments {
		// Keyed on Unmatched rather than on an empty transform, because these
		// now carry one: they are emptied by default, and they are still the
		// list somebody has to work through. A column that is emptied because
		// nobody looked at it is a question, not an answer.
		if a.Unmatched {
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

// looksSensitive decides which unmatched columns are worth asking about.
//
// A bigint called quantity is not worth a question, and asking about every
// column in the schema would produce a list nobody reads, which is the same as
// producing no list at all. Free text and unbounded strings are where anything
// unexpected actually lives.
// isJSON reports whether a column holds JSON, which decides how it is emptied.
func isJSON(c ColumnInfo) bool {
	switch strings.ToLower(c.Type) {
	case "json", "jsonb":
		return true
	}
	return false
}

func looksSensitive(c ColumnInfo) bool {
	switch strings.ToLower(c.Type) {
	case "text", "character varying", "character", "json", "jsonb", "xml":
		return true
	}
	return false
}

// knownStructural reports the types worth saying nothing about.
//
// The counterpart to looksSensitive, and the pair is the point: one is a
// known-yes list, this is a known-no list, and a type in NEITHER is one nobody
// has classified. Before this existed the absence of a known-no list meant
// every unrecognised type was silently treated as structural, so citext and
// text[] were passed over as though somebody had decided they were safe.
//
// A bigint called quantity genuinely needs no rule and asking about it would
// produce a list nobody reads, which is the same as producing no list. These
// are the types whose text form cannot carry a sentence somebody typed:
// numbers, times, booleans, and identifiers the database generates.
//
// Deliberately NOT here: bytea, inet, cidr, macaddr, hstore, tsvector, ARRAY
// and USER-DEFINED. A bytea holds whatever was uploaded, an inet locates
// somebody, and the last two are how information_schema reports every array
// and every extension or enum type, citext among them.
func knownStructural(c ColumnInfo) bool {
	switch strings.ToLower(c.Type) {
	case "smallint", "integer", "bigint", "decimal", "numeric", "real",
		"double precision", "money", "smallserial", "serial", "bigserial",
		"boolean", "uuid", "date", "time", "time without time zone",
		"time with time zone", "timestamp", "timestamp without time zone",
		"timestamp with time zone", "interval", "oid", "bit", "bit varying":
		return true
	}
	return false
}

// arrayElementType returns the element type name and whether the column is an
// array. The element type comes from SQLType (format_type, e.g. "text[]",
// "character varying(20)[]") with trailing "[]" removed. If SQLType is empty
// (hand built tables), the element type is "text".
func arrayElementType(c ColumnInfo) (elem string, isArray bool) {
	if c.Type != "ARRAY" {
		return "", false
	}
	sqlType := strings.TrimSpace(c.SQLType)
	if sqlType == "" {
		return "text", true
	}
	elem = strings.TrimSuffix(sqlType, "[]")
	return elem, true
}

// textElement reports whether the element type is a text-like type that the
// each: transforms can rewrite.
func textElement(elem string) bool {
	elem = strings.ToLower(elem)
	switch elem {
	case "text", "citext", "name", "bpchar":
		return true
	}
	if strings.HasSuffix(elem, ".citext") {
		return true
	}
	if strings.HasPrefix(elem, "character") || strings.HasPrefix(elem, "varchar") {
		return true
	}
	return false
}

// Problems returns the assignments that cannot be carried out.
func Problems(assignments []Assignment) []Assignment {
	var out []Assignment
	for _, a := range assignments {
		if a.Problem != "" {
			out = append(out, a)
		}
	}
	return out
}

// decideUnmatchedConstrained chooses the transform for a column nothing
// recognised that carries a CHECK which does not enumerate values.
//
// Copying it unchanged was the old answer, and it put free text such as a
// feedback message or a list of visited paths into a preview environment. The
// candidates for its type (free_text, hash_hex, each: for a list, nullify when
// it may be null) are tried against the check instead, and the first that
// passes is used with the check marked as proven. A column no candidate passes,
// or that cannot be tested, gets a Problem and no drafted rule.
func decideUnmatchedConstrained(a Assignment, cc ColumnInfo, checks []Check, prober CheckProber, probeKey *Key) Assignment {
	if prober == nil {
		return unmatchedProblem(a, checks[0], nil, "the check could not be tested against the database because planning had no database connection")
	}
	winner, tried, err := proveChecks(context.Background(), prober, a, cc, checks, probeKey)
	if err != nil || winner == "" {
		return unmatchedProblem(a, checks[0], tried, "")
	}
	var names []string
	for _, c := range checks {
		names = append(names, c.Name)
	}
	a.Transform = winner
	a.Link = ""
	a.Unmatched = false
	a.FromDefault = true
	a.ChecksProven = true
	a.Automatic = true
	a.Why = "No rule names this column, so it is replaced by " + winner + ". The CHECK constraint " +
		strings.Join(names, ", ") + " was tested against generated values from the transform and every one passed."
	return a
}

// unmatchedProblem refuses an unmatched constrained column that no candidate
// transform satisfies, with no drafted rule, so it is listed as needing a
// decision instead of being copied. reason says why it could not be tested when
// that is the cause; tried lists the candidates and their counts. Nothing from
// the data is put in the text.
func unmatchedProblem(a Assignment, c Check, tried []string, reason string) Assignment {
	a.Transform = ""
	a.Link = ""
	a.Unmatched = false
	what := reason
	if what == "" {
		what = "no built in transform passed the check. Tried: " + strings.Join(tried, ", ")
	}
	a.Problem = fmt.Sprintf("%s.%s has the CHECK constraint %s, %s. Nothing recognised this column and %s. Write a rule with a transform that fits and satisfies_checks: true, or write preserve once you have decided its values are not personal data.",
		a.Table, a.Column.Name, c.Name, c.Definition, what)
	return a
}

// userPriority lifts a rule somebody wrote above every score a built in rule
// can reach, so a matching user rule always wins.
const userPriority = 1_000_000

// typeMismatch says when a transform writes something the column's type cannot
// hold. It exists because the plan passed hash_hex on a uuid column, draft
// wrote it, and the run failed halfway with 22P02 invalid input syntax for type
// uuid (fourth Posthouse proof, lease_token and run_token): a plan that says
// "runnable" and then fails is the failure checkFeasible exists to prevent.
//
// Only the types knownStructural names are judged, because their text form is
// settled: a uuid takes a uuid, a number takes digits, a date takes a date. A
// type this package does not know is left to the database, as before. nullify
// and preserve write nothing the type could refuse.
func typeMismatch(a Assignment) string {
	if !knownStructural(a.Column) || a.Transform == "nullify" || a.Transform == PreserveTransform {
		return ""
	}
	typ := strings.ToLower(a.Column.Type)
	var fits []string
	switch typ {
	case "uuid":
		fits = []string{"uuid_remap"}
	case "smallint", "integer", "bigint", "smallserial", "serial", "bigserial", "oid":
		fits = []string{"int_fpe", "numeric_noise"}
	case "decimal", "numeric", "real", "double precision", "money":
		fits = []string{"numeric_noise"}
	case "date", "timestamp", "timestamp without time zone", "timestamp with time zone":
		fits = []string{"date_shift"}
	}
	for _, f := range fits {
		if a.Transform == f {
			return ""
		}
	}
	use := "nullify, or preserve once you have decided its values are not personal data"
	if len(fits) > 0 {
		use = strings.Join(fits, " or ") + ", nullify, or preserve"
	}
	return fmt.Sprintf("%s writes text and this column is %s, which cannot hold it, so the run would fail partway through; use %s",
		a.Transform, typ, use)
}

// typeDefaultTransform names the transform a default uses on a column of this
// type when the text transform it picked cannot hold the column's values. Only
// uuid and the integer types have one: their replacements write a different
// valid value of the same type. Numeric, date and timestamp columns are left
// out on purpose, because their fitting transforms keep the real value roughly,
// which is a decision for a person.
func typeDefaultTransform(typ string) (string, bool) {
	switch typ {
	case "uuid":
		return "uuid_remap", true
	case "smallint", "integer", "bigint", "smallserial", "serial", "bigserial":
		return "int_fpe", true
	}
	return "", false
}

// adaptToType replaces a built in or unmatched default's text transform with
// the transform that fits a uuid or integer column, instead of refusing the
// column. A user rule is never rewritten: its refusal is the point of
// typeMismatch. Nothing is ever changed to preserve or nullify here, because a
// column a built in rule recognised must still be written.
//
// A unique column is only changed when the replacement keeps values distinct,
// so int_fpe, which does not, leaves a unique integer column refused.
func adaptToType(a Assignment) Assignment {
	if !a.FromDefault && !a.Unmatched {
		return a
	}
	if a.Problem != "" || a.Transform == "" || a.Transform == PreserveTransform || a.Transform == "nullify" {
		return a
	}
	if typeMismatch(a) == "" {
		return a
	}
	fit, ok := typeDefaultTransform(strings.ToLower(a.Column.Type))
	if !ok {
		return a
	}
	if a.Column.Unique || a.Column.UniquePartial {
		if t, found := Lookup(fit); !found || !t.PreservesUniqueness() {
			return a
		}
	}
	old := a.Transform
	a.Transform = fit
	a.Link = ""
	a.Unmatched = false
	a.FromDefault = true
	a.Automatic = true
	sentence := fmt.Sprintf("This column is a %s, which cannot hold the text %s writes, so %s is used: it writes a different valid %s, and the same one every time for the same value.",
		strings.ToLower(a.Column.Type), old, fit, strings.ToLower(a.Column.Type))
	a.Why = strings.TrimSpace(a.Why + " " + sentence)
	return a
}

// uniqueBlocks reports whether a unique index forbids the transform on a column:
// the transform maps distinct values to one, and an index covers the column.
//
// A partial index counts too, with one exception. empty_string collides on
// purpose, and the partial indexes it is meant for (GoTrue's token columns) are
// written to leave the empty string out, which is the only reason they can be
// unique at all while most rows hold nothing.
func uniqueBlocks(c ColumnInfo, transform string, t Transform) bool {
	if t.PreservesUniqueness() {
		return false
	}
	if c.Unique {
		return true
	}
	return c.UniquePartial && transform != "empty_string"
}

// adaptToReferences keeps a column that other tables' foreign keys point at out
// of the rewrite unless the database will carry the new value to them.
//
// Rewriting a referenced key needs ON UPDATE CASCADE: without it the database
// refuses the update, and with foreign keys switched off the child rows would
// keep the real value. The executor refuses at the first such table, one round
// trip to the database per table, which in the fifth Posthouse proof meant
// three full runs to find three columns. This finds every one of them from the
// catalog, before anything is read.
//
// A decision a default made (a built in rule, or nothing matched) becomes
// preserve, with the constraint named, because a key is an identifier that
// carries no personal data on its own and the children pointing at it are masked
// or kept by their own rules. A rule somebody wrote is refused instead of
// overridden, naming every constraint and both ways out.
func adaptToReferences(a Assignment) Assignment {
	if a.Problem != "" || !a.Rewrites() {
		return a
	}
	var blocking []Reference
	for _, ref := range a.Table.ReferencedBy {
		if ref.Cascades() {
			continue
		}
		for _, pc := range ref.ParentColumns {
			if pc == a.Column.Name {
				blocking = append(blocking, ref)
				break
			}
		}
	}
	if len(blocking) == 0 {
		return a
	}
	names := make([]string, len(blocking))
	for i, ref := range blocking {
		names[i] = fmt.Sprintf("%s on %s (%s)", ref.Constraint, ref.Child, strings.Join(ref.ChildColumns, ", "))
	}
	list := strings.Join(names, "; ")
	if keepableSurrogate(a) {
		return keepAsListed(a, "Other tables' foreign keys point at this surrogate key without ON UPDATE CASCADE ("+list+
			"), so the database would refuse to rewrite it and the rows pointing at it would keep the real value. "+
			"A surrogate key carries no personal data; it is copied unchanged and listed as such.")
	}
	a.Problem = fmt.Sprintf("%s is rewritten by %s, and these foreign keys reference it without ON UPDATE CASCADE: %s. "+
		"The database refuses that update, so the run would stop partway. A column something recognised as personal data "+
		"or a secret is never kept for you. Either make each constraint ON UPDATE CASCADE on the source so the rows pointing "+
		"at it follow the new value, exclude the rows, or decide the column is safe with a preserve rule of your own",
		a.Table.Name+"."+a.Column.Name, a.Transform, list)
	if a.unknown {
		a.Problem = fmt.Sprintf("no rule names %s, so it is replaced, and these foreign keys reference it without ON UPDATE CASCADE: %s. "+
			"The database refuses that update, so the run would stop partway. Text is never kept for you. If it is an identifier that says nothing about a person, keep it: "+
			"'af mask decide %s.%s preserve --why \"...\"'. Otherwise make each constraint ON UPDATE CASCADE on the source",
			a.Table.Name+"."+a.Column.Name, list, a.Table, a.Column.Name)
	}
	a.refusal = &referenceRefusal{problem: a.Problem, refs: blocking}
	return a
}

// adaptToTriggers refuses, at plan time, a rewrite the run could not carry out
// because the table's UPDATE triggers or rules cannot be switched off by this
// role.
//
// The run disables a table's triggers for the chunk it writes, which needs the
// owner role, or failing that session_replication_role, which a Supabase branch
// role has but which is never used for a table whose keys other tables
// reference (the cascade would stop). A table that belongs to the platform, such
// as storage.buckets (owned by supabase_storage_admin), fails both, and the
// whole refresh stopped on the first one in the fifth Posthouse proof, with a
// remedy ("run masking as the owner") nobody on a hosted platform can follow.
//
// A default decision becomes preserve with the reason. A rule somebody wrote is
// refused, naming the triggers, the owner and the way out that exists.
func adaptToTriggers(a Assignment) Assignment {
	t := a.Table
	if a.Problem != "" || !a.Rewrites() || len(t.UpdateTriggers)+len(t.UpdateRules) == 0 || t.TriggersControllable {
		return a
	}
	if t.ReplicaAllowed {
		usable := true
		for _, ref := range t.ReferencedBy {
			if ref.OnUpdate != "a" || ref.OnDelete != "a" {
				usable = false
				break
			}
		}
		if usable {
			return a
		}
	}
	inTheWay := make([]userTrigger, 0, len(t.UpdateTriggers)+len(t.UpdateRules))
	for _, name := range t.UpdateTriggers {
		inTheWay = append(inTheWay, userTrigger{name: name})
	}
	for _, name := range t.UpdateRules {
		inTheWay = append(inTheWay, userTrigger{name: name, rule: true})
	}
	what := "triggers"
	if len(t.UpdateTriggers) == 0 {
		what = "rules"
	} else if len(t.UpdateRules) > 0 {
		what = "triggers and rules"
	}
	why := fmt.Sprintf("%s has %s and belongs to the role %s, which this role cannot act as, "+
		"so the run cannot switch the %s off to rewrite it",
		t.Schema+"."+t.Name, describeLive(inTheWay), t.Owner, what)
	if keepableSurrogate(a) {
		return keepAsListed(a, why+". It is a surrogate key and carries no personal data, so it is copied unchanged and listed as such.")
	}
	a.Problem = why + ". A column something recognised as personal data or a secret is never kept for you. Either run masking as a " +
		"role that is a member of " + t.Owner + ", exclude the table's rows from the copy, or decide the column is safe with a preserve rule of your own"
	return a
}

// unrecognisedDefault gives a column of a type this package does not rewrite as
// text the default that type deserves, and reports whether it did.
//
// The scalar and list forms of one thing get one answer: a text column is
// emptied or replaced, so a text[] is rewritten element by element, never kept
// because a list "cannot be emptied here". An enum names a state, a regclass
// names a database object, and neither holds a sentence somebody typed, so they
// are kept with the reason said. A bytea holds whatever was uploaded, so it is
// nulled when it can be and hashed when it cannot hold null.
func unrecognisedDefault(a *Assignment, c, cc ColumnInfo) bool {
	typ := strings.ToLower(cc.Type)
	switch {
	case c.Enum && c.SQLType != "" && privateVocabularyType(c) && (knownColumnName(c.Name) || privateVocabularyName(c.SQLType)):
		if !c.Nullable || inUnique(c) {
			a.Problem = fmt.Sprintf("%s.%s has a private enum type. Choose a rule for it.", a.Table, c.Name)
		} else {
			a.Transform = "nullify"
			a.Why = "The enum type names a private subject, so the column is emptied."
		}
		return true
	case c.Enum:
		a.Transform, a.Link = PreserveTransform, ""
		a.Why = "An enum: a fixed list of names the application matches by value, which holds no free text."
		return true
	case typ == "regclass" || typ == "regtype" || typ == "regproc" || typ == "regprocedure" ||
		typ == "regnamespace" || typ == "regrole" || typ == "regoper" || typ == "regconfig" || typ == "regdictionary":
		a.Transform, a.Link = PreserveTransform, ""
		a.Why = "A reference to a database object by name, which holds no data of anybody's."
		return true
	case typ == "bytea":
		switch {
		case c.Unique || !c.Nullable:
			a.Transform, a.Link = "hash_hex", ""
			a.Why = "No rule names this column and it holds whatever was uploaded, so it is replaced by a hash, which keeps it unique and non null."
		default:
			a.Transform, a.Link = "nullify", ""
			a.Why = "No rule names this column and it holds whatever was uploaded, so it is emptied."
		}
		return true
	}
	return false
}

// keepableSurrogate reports whether a rewrite that cannot be carried out may be
// quietly dropped: only when nothing recognised the column (no rule matched it)
// and its type is a surrogate key's, which holds no personal data on its own.
// Anything a rule recognised as personal data or a secret, and any unrecognised
// text, is refused instead, because keeping it ships it unmasked.
func keepableSurrogate(a Assignment) bool {
	if a.Matched {
		return false
	}
	switch strings.ToLower(a.Column.Type) {
	case "smallint", "integer", "bigint", "smallserial", "serial", "bigserial", "uuid":
		return true
	}
	return false
}

// keepAsListed leaves a column unrewritten and unmatched, so it still appears in
// the copied-unchanged list, the verifier's sample and the attestation, with the
// reason.
func keepAsListed(a Assignment, why string) Assignment {
	a.Transform, a.Link, a.Suggest = "", "", ""
	a.Unmatched = true
	a.Matched = false
	a.Why = why
	return a
}

// uniqueRefuses is uniqueBlocks for a rule that is being carried out as written.
// The difference is nullify: Postgres treats NULLs as distinct in a unique
// index unless it says NULLS NOT DISTINCT, so setting a unique column to NULL
// cannot collide, and refusing it as "does not preserve uniqueness" refused a
// rule that works (sixth Posthouse proof, a unique index with a predicate that
// leaves NULL out). The default adaptation keeps its own choice of a hash.
func uniqueRefuses(c ColumnInfo, transform string, t Transform) bool {
	if transform == "nullify" {
		return c.UniqueNullsCollide
	}
	return uniqueBlocks(c, transform, t)
}

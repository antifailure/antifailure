package masking

import (
	"context"
	"regexp"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// patternTestProber stands in for the database. Every non null value must
// match re, which is what the real CHECK would decide for a single column
// check. A nil re rejects every value, as a CHECK that cannot be met would.
type patternTestProber struct {
	re *regexp.Regexp
}

func (p patternTestProber) Sample(context.Context, Table, ColumnInfo, int) ([]*string, error) {
	return []*string{}, nil
}

func (p patternTestProber) Evaluate(_ context.Context, _ Table, _ ColumnInfo, _ []Check, values []*string, _ bool) (CheckResult, error) {
	res := CheckResult{OK: true, Total: len(values)}
	for _, v := range values {
		if v == nil {
			continue
		}
		if p.re == nil || !p.re.MatchString(*v) {
			res.OK = false
			res.Rejected++
		}
	}
	return res, nil
}

func (p patternTestProber) Admissible(_ context.Context, _ Table, _ ColumnInfo, _ []Check, values []*string) ([]*string, error) {
	return values, nil
}

// patternTestTable is a table with one text column and the given checks on it.
func patternTestTable(column string, unique, nullable bool, checks ...Check) Table {
	for i := range checks {
		checks[i].Columns = []string{column}
	}
	return Table{
		Schema: "public", Name: "brands", PrimaryKey: []string{"id"},
		Columns: []ColumnInfo{
			{Name: "id", Type: "integer"},
			{Name: column, Type: "text", Nullable: nullable, Unique: unique},
		},
		Checks: checks,
	}
}

func TestPatternCandidates_ReadsEachCheckShape(t *testing.T) {
	cases := []struct {
		name    string
		column  string
		def     string
		columns []string
		want    []string
	}{
		{
			name: "hex colour regex", column: "accent",
			def:  `CHECK ((accent ~ '^#[0-9a-fA-F]{6}$'::text))`,
			want: []string{`matches:^#[0-9a-fA-F]{6}$`},
		},
		{
			name: "escaped dollar and class with dots and colons", column: "name",
			def:  `CHECK ((name ~ '^\$?[a-z][a-z0-9_.:-]{0,79}$'::text))`,
			want: []string{`matches:^\$?[a-z][a-z0-9_.:-]{0,79}$`},
		},
		{
			name: "dated path with escaped dots", column: "path",
			def:  `CHECK ((path ~ '^\d{4}-\d{2}-\d{2}/[0-9a-f-]{36}/[0-9]{1,16}-[0-9a-f]{16,64}\.json\.gz$'::text))`,
			want: []string{`matches:^\d{4}-\d{2}-\d{2}/[0-9a-f-]{36}/[0-9]{1,16}-[0-9a-f]{16,64}\.json\.gz$`},
		},
		{
			name: "timestamp to the minute", column: "slot_key",
			def:  `CHECK ((slot_key ~ '^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$'::text))`,
			want: []string{`matches:^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$`},
		},
		{
			name: "one constant", column: "source",
			def:  `CHECK ((source = 'azure'::text))`,
			want: []string{`matches:^azure$`},
		},
		{
			name: "constant with a quote is unescaped and quoted", column: "label",
			def:  `CHECK ((label = 'it''s a.b'::text))`,
			want: []string{`matches:^it's a\.b$`},
		},
		{
			name: "case insensitive regex", column: "code",
			def:  `CHECK ((code ~* '^a+$'::text))`,
			want: []string{`matches:(?i)^a+$`},
		},
		{
			name: "quoted identifier", column: "Mixed",
			def:  `CHECK (("Mixed" ~ '^x$'::text))`,
			want: []string{`matches:^x$`},
		},
		{
			name: "cross column check still offers the regex; the probe decides", column: "id",
			def:     `CHECK (((id ~ '^(claude|codex|cursor)-(3|[0-9a-f]{8})$'::text) AND (split_part(id, '-'::text, 1) = provider)))`,
			columns: []string{"id", "provider"},
			want:    []string{`matches:^(claude|codex|cursor)-(3|[0-9a-f]{8})$`},
		},
		{
			name: "negated regex is not offered", column: "name",
			def:  `CHECK ((name !~ 'x'::text))`,
			want: nil,
		},
		{
			name: "regex under NOT is not offered", column: "name",
			def:  `CHECK ((NOT (name ~ '^a$'::text)))`,
			want: nil,
		},
		{
			name: "constant compared to ANY is not one constant", column: "source",
			def:  `CHECK ((source = ANY (ARRAY['a'::text, 'b'::text])))`,
			want: nil,
		},
		{
			name: "unterminated quote yields nothing", column: "name",
			def:  `CHECK ((name ~ '^abc))`,
			want: nil,
		},
		{
			name: "regex Go refuses yields nothing", column: "name",
			def:  `CHECK ((name ~ '(?=x)'::text))`,
			want: nil,
		},
		{
			name: "another column is not read", column: "name",
			def:  `CHECK ((other ~ '^a$'::text))`,
			want: nil,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			checks := []Check{{Name: "c", Definition: tc.def, Columns: tc.columns}}
			if tc.columns == nil {
				checks[0].Columns = []string{tc.column}
			}
			require.Equal(t, tc.want, patternCandidates(checks, tc.column))
		})
	}
}

func TestPatternCandidates_DedupesAndCapsAtThree(t *testing.T) {
	same := Check{Name: "a", Definition: `CHECK ((x = 'a'::text))`, Columns: []string{"x"}}
	checks := []Check{
		same,
		{Name: "b", Definition: `CHECK ((x = 'b'::text))`, Columns: []string{"x"}},
		same,
		{Name: "c", Definition: `CHECK ((x = 'c'::text))`, Columns: []string{"x"}},
		{Name: "d", Definition: `CHECK ((x = 'd'::text))`, Columns: []string{"x"}},
	}
	require.Equal(t, []string{"matches:^a$", "matches:^b$", "matches:^c$"}, patternCandidates(checks, "x"))
}

func TestPatternCandidates_NoCheckNoCandidates(t *testing.T) {
	require.Nil(t, patternCandidates(nil, "x"))
}

// A mutation check: if the `!` before `~` were ignored, the negated check
// above would be offered as a matches: candidate. This test would then fail.
func TestPatternCandidates_NegationIsNeverAMatch(t *testing.T) {
	checks := []Check{{Name: "n", Definition: `CHECK ((name !~* 'x'::text))`, Columns: []string{"name"}}}
	require.Empty(t, patternCandidates(checks, "name"))
}

func TestCheckCandidates_PatternOnlyForTextLikeColumns(t *testing.T) {
	check := Check{Name: "c", Definition: `CHECK ((accent ~ '^#[0-9a-fA-F]{6}$'::text))`, Columns: []string{"accent"}}
	text := ColumnInfo{Name: "accent", Type: "text", Nullable: false}
	a := Assignment{Column: text}
	require.Contains(t, checkCandidates(a, text, []Check{check}), "matches:^#[0-9a-fA-F]{6}$")
	require.NotContains(t, checkCandidates(a, text, nil), "matches:^#[0-9a-fA-F]{6}$")

	jsonCol := ColumnInfo{Name: "accent", Type: "jsonb", Nullable: false}
	require.NotContains(t, checkCandidates(Assignment{Column: jsonCol}, jsonCol, []Check{check}), "matches:^#[0-9a-fA-F]{6}$")
}

func TestCheckProbe_PatternProvenByProbe_AssignsMatchesTransform(t *testing.T) {
	table := patternTestTable("accent", false, false, Check{
		Name: "accent_hex", Definition: `CHECK ((accent ~ '^#[0-9a-fA-F]{6}$'::text))`,
	})
	rules, err := NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(patternTestProber{re: regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)})

	assignments := rs.Assign([]Table{table})
	require.Len(t, assignments, 2)
	a := assignments[1]
	require.Equal(t, "matches:^#[0-9a-fA-F]{6}$", a.Transform)
	require.True(t, a.ChecksProven)
	require.Empty(t, a.Problem)
	require.Empty(t, Undecided(assignments))

	drafted := DraftRules([]Table{table}, assignments)
	var accent *Rule
	for i := range drafted {
		if drafted[i].Column == "accent" {
			accent = &drafted[i]
		}
	}
	require.NotNil(t, accent)
	require.Equal(t, "matches:^#[0-9a-fA-F]{6}$", accent.Transform)
	require.True(t, accent.SatisfiesChecks)
}

func TestCheckProbe_ConstantProvenByProbe_AssignsMatchesTransform(t *testing.T) {
	table := patternTestTable("source", false, false, Check{
		Name: "source_azure", Definition: `CHECK ((source = 'azure'::text))`,
	})
	rules, err := NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(patternTestProber{re: regexp.MustCompile(`^azure$`)})

	assignments := rs.Assign([]Table{table})
	a := assignments[1]
	require.Equal(t, "matches:^azure$", a.Transform)
	require.True(t, a.ChecksProven)
	require.Empty(t, a.Problem)
}

func TestCheckProbe_CrossColumnCheckRejectedByProbe_StaysADecision(t *testing.T) {
	// slot_ref and lane are not names the built in rules know, so both are
	// unmatched and the check is what decides them.
	table := patternTestTable("slot_ref", false, false, Check{
		Name: "slot_ref_shape",
		Definition: `CHECK (((slot_ref ~ '^(claude|codex|cursor)-(3|[0-9a-f]{8})$'::text) AND ` +
			`(split_part(slot_ref, '-'::text, 1) = lane)))`,
	})
	table.Columns = append(table.Columns, ColumnInfo{Name: "lane", Type: "text"})
	table.Checks[0].Columns = []string{"slot_ref", "lane"}
	rules, err := NewRuleSet(nil)
	require.NoError(t, err)
	// The database rejects every generated value, because the lane column
	// does not hold the prefix the generated value carries.
	rs := rules.Probing(patternTestProber{re: nil})

	assignments := rs.Assign([]Table{table})
	var a Assignment
	for _, x := range assignments {
		if x.Column.Name == "slot_ref" {
			a = x
		}
	}
	require.Empty(t, a.Transform, "no transform may be chosen when the probe rejects all")
	require.NotEmpty(t, a.Problem)
	require.Contains(t, a.Problem, "slot_ref_shape", "the Problem names the constraint")
	require.Contains(t, a.Problem, "split_part")
	require.Contains(t, a.Problem, "matches:", "the regex candidate was tried")

	// Both columns the check ties together are decisions for the person.
	undecided := Undecided(assignments)
	require.Len(t, undecided, 2)
	require.Equal(t, "lane", undecided[0].Column.Name)
	require.Equal(t, "slot_ref", undecided[1].Column.Name)
}

// R5: six hex digits after a # carry about 27 bits, so a unique column must
// not be given the pattern, even though the probe would accept its values.
func TestCheckProbe_UniqueLowEntropyPatternNotOffered(t *testing.T) {
	const pattern = `^#[0-9a-fA-F]{6}$`
	require.Less(t, PatternEntropyBits(pattern), float64(patternMinEntropyBits))

	table := patternTestTable("accent", true, false, Check{
		Name: "accent_hex", Definition: `CHECK ((accent ~ '^#[0-9a-fA-F]{6}$'::text))`,
	})
	rules, err := NewRuleSet(nil)
	require.NoError(t, err)
	// This prober accepts the pattern's own output, so only the uniqueness
	// filter can keep the pattern candidate out.
	rs := rules.Probing(patternTestProber{re: regexp.MustCompile(pattern)})

	assignments := rs.Assign([]Table{table})
	a := assignments[1]
	require.NotEqual(t, "matches:"+pattern, a.Transform)
	require.NotEmpty(t, a.Problem, "a unique column with no uniqueness-preserving candidate is a Problem")
	require.Empty(t, a.Transform)
}

// R1 and R4: a built in matched column whose probe rejects everything becomes
// a Problem. It is never kept or drafted as preserve.
func TestCheckProbe_ProberRejectsEverything_ProblemNeverPreserve(t *testing.T) {
	check := Check{Name: "email_shape", Definition: `CHECK ((email ~ '^[a-z]+@example\.test$'::text))`}
	cases := []struct {
		name  string
		table Table
		col   string
	}{
		{"unmatched accent", patternTestTable("accent", false, false, check), "accent"},
		{"built in email", patternTestTable("email", false, false, check), "email"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rules, err := NewRuleSet(nil)
			require.NoError(t, err)
			rs := rules.Probing(patternTestProber{re: nil})
			assignments := rs.Assign([]Table{tc.table})
			var a Assignment
			for _, x := range assignments {
				if x.Column.Name == tc.col {
					a = x
				}
			}
			require.NotEqual(t, PreserveTransform, a.Transform)
			require.Empty(t, a.Transform)
			require.NotEmpty(t, a.Problem)
			drafted := DraftRules([]Table{tc.table}, assignments)
			for _, r := range drafted {
				require.NotEqual(t, PreserveTransform, r.Transform, "no drafted preserve for %s", r.Column)
			}
		})
	}
}

// R4: with no prober a constrained column is still a Problem, and no matches:
// transform is chosen on the strength of the CHECK text alone.
func TestCheckProbe_NoProber_NoPatternTrusted(t *testing.T) {
	table := patternTestTable("accent", false, false, Check{
		Name: "accent_hex", Definition: `CHECK ((accent ~ '^#[0-9a-fA-F]{6}$'::text))`,
	})
	rules, err := NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rules.Assign([]Table{table})
	a := assignments[1]
	require.Empty(t, a.Transform)
	require.NotEmpty(t, a.Problem)
}

// A mutation check: if proveChecks returned the first candidate without
// evaluating it, this rejecting prober would still see a transform chosen.
func TestCheckProbe_CandidatesAreEvaluatedNotTrusted(t *testing.T) {
	table := patternTestTable("accent", false, false, Check{
		Name: "accent_hex", Definition: `CHECK ((accent ~ '^#[0-9a-fA-F]{6}$'::text))`,
	})
	rules, err := NewRuleSet(nil)
	require.NoError(t, err)
	rs := rules.Probing(patternTestProber{re: nil})
	a := rs.Assign([]Table{table})[1]
	require.Empty(t, a.Transform)
	require.False(t, a.ChecksProven)
}

func TestTransformScalar_OnlyPlainNamesStayUnquoted(t *testing.T) {
	cases := []struct {
		name   string
		quoted bool
	}{
		{"hash_hex", false},
		{"free_text", false},
		{"each:free_text", false},
		{"nullify", false},
		{"preserve", false},
		{"matches:^a$", true},
		{"matches:", true},
		{"each:matches:^a$", true},
		{"has space", true},
		{"with#hash", true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.quoted, needsTransformQuotes(tc.name))
			if tc.quoted {
				require.Equal(t, `"`+tc.name+`"`, transformScalar(tc.name))
			} else {
				require.Equal(t, tc.name, transformScalar(tc.name))
			}
		})
	}
}

// The round trip: a matches: rule written to masking.yaml reads back to the
// same transform string through the loader the engine uses, and NewRuleSet
// accepts it. The regexes carry backslashes, #, $, {, |, a double quote and
// a colon.
func TestRulesFile_MatchesRoundTrip(t *testing.T) {
	patterns := []string{
		`^#[0-9a-fA-F]{6}$`,
		`^\$?[a-z][a-z0-9_.:-]{0,79}$`,
		`^(a|b)-\d+$`,
		`^a"b$`,
	}
	var rules []Rule
	for i, p := range patterns {
		rules = append(rules, Rule{
			Table:           "public.brands",
			Column:          "col" + string(rune('a'+i)),
			Transform:       patternPrefix + p,
			Why:             "round trip",
			SatisfiesChecks: true,
		})
	}
	file := RulesFile(rules, "test", 1, len(rules))

	var loaded struct {
		Rules []Rule `yaml:"rules"`
	}
	require.NoError(t, yaml.Unmarshal([]byte(file), &loaded))
	require.Len(t, loaded.Rules, len(patterns))
	for i, p := range patterns {
		require.Equal(t, patternPrefix+p, loaded.Rules[i].Transform, "transform %d read back changed", i)
	}

	_, err := NewRuleSet(loaded.Rules)
	require.NoError(t, err)
}

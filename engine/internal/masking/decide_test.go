package masking_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// decideFileDocument is the shape the engine loads masking.yaml into.
type decideFileDocument struct {
	Rules []masking.Rule `yaml:"rules"`
}

// readRules decodes a masking file the way the engine does, and fails the test
// when it does not parse.
func readRules(t *testing.T, path string) []masking.Rule {
	t.Helper()
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	var doc decideFileDocument
	require.NoError(t, yaml.Unmarshal(body, &doc), "the masking file must parse")
	return doc.Rules
}

// decisionPath is a masking file in a fresh directory.
func decisionPath(t *testing.T) string {
	t.Helper()
	return filepath.Join(t.TempDir(), "masking.yaml")
}

func preserveRule(table, column string) masking.Rule {
	return masking.Rule{Table: table, Column: column, Transform: masking.PreserveTransform, Why: "Reviewed and found safe."}
}

func TestDecideRule_CreatesTheFileWhenAbsent(t *testing.T) {
	t.Parallel()
	path := decisionPath(t)

	replaced, err := masking.DecideRule(path, preserveRule("public.maker_accounts", "id"))
	require.NoError(t, err)
	require.False(t, replaced)

	body, err := os.ReadFile(path)
	require.NoError(t, err)
	require.True(t, strings.HasPrefix(string(body), "# Masking rules."), "a created file opens with the header")
	require.Contains(t, string(body), "rules:")

	rules := readRules(t, path)
	require.Equal(t, []masking.Rule{preserveRule("public.maker_accounts", "id")}, rules)
}

func TestDecideRule_PutsANewColumnFirst(t *testing.T) {
	t.Parallel()
	path := decisionPath(t)
	_, err := masking.DecideRule(path, preserveRule("public.a", "one"))
	require.NoError(t, err)

	replaced, err := masking.DecideRule(path, preserveRule("public.b", "two"))
	require.NoError(t, err)
	require.False(t, replaced)

	rules := readRules(t, path)
	require.Len(t, rules, 2)
	require.Equal(t, "public.b", rules[0].Table)
	require.Equal(t, "public.a", rules[1].Table)
}

func TestDecideRule_ReplacesInPlaceAndKeepsTheOrder(t *testing.T) {
	t.Parallel()
	path := decisionPath(t)
	for _, c := range []string{"three", "two", "one"} {
		_, err := masking.DecideRule(path, preserveRule("public.t", c))
		require.NoError(t, err)
	}

	replacement := masking.Rule{Table: "public.t", Column: "two", Transform: "hash_hex", Why: "Grants access if it escapes."}
	replaced, err := masking.DecideRule(path, replacement)
	require.NoError(t, err)
	require.True(t, replaced)

	rules := readRules(t, path)
	require.Len(t, rules, 3)
	require.Equal(t, []string{"one", "two", "three"}, []string{rules[0].Column, rules[1].Column, rules[2].Column})
	require.Equal(t, "hash_hex", rules[1].Transform)
	require.Equal(t, "Grants access if it escapes.", rules[1].Why)
}

func TestDecideRule_LeavesOtherRulesAndTheLeadingCommentIntact(t *testing.T) {
	t.Parallel()
	path := decisionPath(t)
	body := "# Our own note, which must survive a decision.\n" +
		"rules:\n" +
		"  - table: \"public.users\"\n" +
		"    column: \"email\"\n" +
		"    transform: email\n" +
		"    why: \"An address a real person reads.\"\n" +
		"  - table: \"public.users\"\n" +
		"    column: \"bio\"\n" +
		"    transform: free_text\n" +
		"    why: \"Free text holds whatever somebody typed.\"\n"
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))

	replaced, err := masking.DecideRule(path, preserveRule("public.users", "bio"))
	require.NoError(t, err)
	require.True(t, replaced)

	written, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(written), "# Our own note, which must survive a decision.")

	rules := readRules(t, path)
	require.Len(t, rules, 2)
	require.Equal(t, "email", rules[0].Column)
	require.Equal(t, "email", rules[0].Transform)
	require.Equal(t, "An address a real person reads.", rules[0].Why)
	require.Equal(t, masking.PreserveTransform, rules[1].Transform)
}

func TestDecideRule_ReplacingAKeepsTheCommentAboveTheOldRule(t *testing.T) {
	t.Parallel()
	path := decisionPath(t)
	body := "rules:\n" +
		"  # The owner asked for this one by name.\n" +
		"  - table: \"public.users\"\n" +
		"    column: \"bio\"\n" +
		"    transform: free_text\n" +
		"    why: \"Free text holds whatever somebody typed.\"\n"
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))

	_, err := masking.DecideRule(path, preserveRule("public.users", "bio"))
	require.NoError(t, err)

	written, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(written), "# The owner asked for this one by name.")
}

// A new decision about the values must not take back the one about the keys.
func TestDecideRule_KeepsWhatWasSaidAboutTheKeys(t *testing.T) {
	t.Parallel()
	path := decisionPath(t)
	for _, step := range []struct {
		transform string
		say, want bool
	}{{"phone", true, true}, {"string_fpe", false, true}, {"email", false, false}, {"phone", false, false}} {
		_, err := masking.DecideRule(path, masking.Rule{Table: "public.users", Column: "phones", Transform: step.transform, Why: "decided", KeepKeys: step.say})
		require.NoError(t, err)
		rules := readRules(t, path)
		require.Len(t, rules, 1)
		require.Equal(t, step.want, rules[0].KeepKeys, step.transform)
	}
}

func TestDecideRule_RefusesWhatItCannotHold(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 401)
	cases := []struct {
		name string
		rule masking.Rule
		want string
	}{
		{"a star in the column", masking.Rule{Table: "public.t", Column: "*_email", Transform: "email", Why: "A person."}, "one column"},
		{"a star in the table", masking.Rule{Table: "public.*", Column: "email", Transform: "email", Why: "A person."}, "one column"},
		{"an unknown transform", masking.Rule{Table: "public.t", Column: "c", Transform: "no_such_transform", Why: "A reason."}, "does not exist"},
		{"an empty why", masking.Rule{Table: "public.t", Column: "c", Transform: "preserve", Why: ""}, "needs a reason"},
		{"a blank why", masking.Rule{Table: "public.t", Column: "c", Transform: "preserve", Why: "   "}, "needs a reason"},
		{"a why of 401 characters", masking.Rule{Table: "public.t", Column: "c", Transform: "preserve", Why: long}, "longer than 400"},
		{"a control character in the why", masking.Rule{Table: "public.t", Column: "c", Transform: "preserve", Why: "line one\nline two"}, "control characters"},
		{"a control character in the column", masking.Rule{Table: "public.t", Column: "c\x01", Transform: "preserve", Why: "A reason."}, "control characters"},
		{"no table", masking.Rule{Column: "c", Transform: "preserve", Why: "A reason."}, "one table and one column"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			path := decisionPath(t)
			_, err := masking.DecideRule(path, tc.rule)
			require.Error(t, err)
			require.Contains(t, err.Error(), tc.want)
			_, statErr := os.Stat(path)
			require.True(t, os.IsNotExist(statErr), "a refused decision must not create the file")
		})
	}
}

func TestDecideRule_AcceptsAReasonOf400Characters(t *testing.T) {
	t.Parallel()
	path := decisionPath(t)
	_, err := masking.DecideRule(path, masking.Rule{
		Table: "public.t", Column: "c", Transform: "preserve", Why: strings.Repeat("a", 400),
	})
	require.NoError(t, err)
}

func TestDecideRule_RefusesAFileThatDoesNotParseAndLeavesItUntouched(t *testing.T) {
	t.Parallel()
	path := decisionPath(t)
	broken := []byte("rules:\n  - table: \"public.t\n    column: [unterminated\n")
	require.NoError(t, os.WriteFile(path, broken, 0o644))

	_, err := masking.DecideRule(path, preserveRule("public.t", "c"))
	require.Error(t, err)
	require.Contains(t, err.Error(), path, "the error names the file")

	after, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Equal(t, broken, after, "a file that does not parse must keep its bytes")
}

func TestDecideRule_ARegularExpressionTransformRoundTrips(t *testing.T) {
	t.Parallel()
	path := decisionPath(t)
	transform := "matches:^#[0-9a-fA-F]{6}$"
	_, err := masking.DecideRule(path, masking.Rule{
		Table: "public.brands", Column: "accent", Transform: transform,
		Why: "A hex colour, which keeps the shape the check needs.", SatisfiesChecks: true,
	})
	require.NoError(t, err)

	rules := readRules(t, path)
	require.Len(t, rules, 1)
	require.Equal(t, transform, rules[0].Transform)
	require.True(t, rules[0].SatisfiesChecks)
	_, err = masking.NewRuleSet(rules)
	require.NoError(t, err, "the rule the file holds must compile")
}

func TestDecideRule_WritesLinkAndSatisfiesChecksOnlyWhenSet(t *testing.T) {
	t.Parallel()
	path := decisionPath(t)
	_, err := masking.DecideRule(path, masking.Rule{
		Table: "public.t", Column: "c", Transform: "email", Why: "A person.", Link: "person_email",
		SatisfiesChecks: true,
	})
	require.NoError(t, err)
	_, err = masking.DecideRule(path, masking.Rule{
		Table: "public.t", Column: "d", Transform: "email", Why: "A person.",
	})
	require.NoError(t, err)

	body, err := os.ReadFile(path)
	require.NoError(t, err)
	text := string(body)
	require.Contains(t, text, `link: "person_email"`)
	require.Equal(t, 1, strings.Count(text, "satisfies_checks"), "only the rule that set it writes it")
	require.Equal(t, 1, strings.Count(text, "link:"), "only the rule that set it writes it")
}

func TestDecideRule_TwoSequentialDecisionsForTwoColumnsKeepBoth(t *testing.T) {
	t.Parallel()
	path := decisionPath(t)
	_, err := masking.DecideRule(path, preserveRule("public.maker_accounts", "id"))
	require.NoError(t, err)
	_, err = masking.DecideRule(path, preserveRule("public.mcp_oauth_codes", "hash"))
	require.NoError(t, err)

	rules := readRules(t, path)
	require.Len(t, rules, 2)
	require.Equal(t, "hash", rules[0].Column)
	require.Equal(t, "id", rules[1].Column)
}

// Concurrent decides in one process are serialised by a mutex, so both rules
// land and the file parses. Two processes are not serialised, so the later
// rename would win; that is documented on decideMu, not tested here.
func TestDecideRule_ConcurrentDecisionsInOneProcessNeverCorruptTheFile(t *testing.T) {
	t.Parallel()
	path := decisionPath(t)
	columns := []string{"alpha", "bravo", "charlie", "delta", "echo", "foxtrot", "golf", "hotel"}

	var wg sync.WaitGroup
	errs := make(chan error, len(columns))
	for _, c := range columns {
		wg.Add(1)
		go func(column string) {
			defer wg.Done()
			_, err := masking.DecideRule(path, preserveRule("public.t", column))
			errs <- err
		}(c)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	rules := readRules(t, path)
	require.Len(t, rules, len(columns), "every decision landed")
	got := map[string]bool{}
	for _, r := range rules {
		got[r.Column] = true
	}
	for _, c := range columns {
		require.True(t, got[c], "the rule for %s is in the file", c)
	}
}

func TestDecideRule_LeavesNoTemporaryFileBehind(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "masking.yaml")
	for _, c := range []string{"one", "two", "three"} {
		_, err := masking.DecideRule(path, preserveRule("public.t", c))
		require.NoError(t, err)
	}
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 1, "only the masking file is in the directory")
	require.Equal(t, "masking.yaml", entries[0].Name())
}

func TestDecideRule_KeepsTheModeOfAnExistingFile(t *testing.T) {
	t.Parallel()
	path := decisionPath(t)
	require.NoError(t, os.WriteFile(path, []byte("rules:\n"), 0o600))
	require.NoError(t, os.Chmod(path, 0o600))

	_, err := masking.DecideRule(path, preserveRule("public.t", "c"))
	require.NoError(t, err)

	info, err := os.Stat(path)
	require.NoError(t, err)
	if runtime.GOOS != "windows" {
		// Windows has no POSIX permission bits: Go reports 0666 for any file
		// that is not read only, so the mode says nothing there.
		require.Equal(t, os.FileMode(0o600), info.Mode().Perm())
	}
}

// Automatic lists only the choices the planner made itself, with a transform
// and no problem, sorted by table then column. preserve and nullify are never
// listed, because neither is a rewrite the type or the check forced.
func TestAutomatic_ListsOnlyThePlannerChoicesThatRewriteAColumn(t *testing.T) {
	t.Parallel()
	table := func(name string) masking.Table { return masking.Table{Schema: "public", Name: name} }
	column := func(name string) masking.ColumnInfo { return masking.ColumnInfo{Name: name, Type: "text"} }
	assignments := []masking.Assignment{
		{Table: table("zeta"), Column: column("c"), Transform: "matches:^a$", Automatic: true, Why: "from the check"},
		{Table: table("alpha"), Column: column("b"), Transform: "uuid_remap", Automatic: true, Why: "a uuid"},
		{Table: table("alpha"), Column: column("a"), Transform: "preserve", Automatic: true, Why: "must not be listed"},
		{Table: table("alpha"), Column: column("n"), Transform: "nullify", Automatic: true, Why: "must not be listed"},
		{Table: table("alpha"), Column: column("p"), Transform: "hash_hex", Automatic: true, Problem: "refused", Why: "must not be listed"},
		{Table: table("alpha"), Column: column("e"), Transform: "", Automatic: true, Why: "nothing chosen"},
		{Table: table("alpha"), Column: column("u"), Transform: "free_text", Automatic: false, Why: "a rule somebody wrote"},
	}

	got := masking.Automatic(assignments)
	require.Len(t, got, 2)
	require.Equal(t, "public.alpha", got[0].Table.String())
	require.Equal(t, "b", got[0].Column.Name)
	require.Equal(t, "public.zeta", got[1].Table.String())
	require.Equal(t, "c", got[1].Column.Name)
	for _, a := range got {
		require.NotEqual(t, masking.PreserveTransform, a.Transform)
		require.NotEqual(t, "nullify", a.Transform)
	}
}

// crmName is a decision for public.crm_people.full_name.
func crmName(transform string) masking.Rule {
	return masking.Rule{Table: "public.crm_people", Column: "full_name", Transform: transform, Why: "decided"}
}

// afterDeciding writes body, decides, and says what the plan then does to a column
// crm_people.full_name of this type. It also returns the file.
func afterDeciding(t *testing.T, columnType, body string, decisions ...masking.Rule) (transform, file string) {
	t.Helper()
	path := decisionPath(t)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o644))
	for _, r := range decisions {
		_, err := masking.DecideRule(path, r)
		require.NoError(t, err)
	}
	set, err := masking.NewRuleSet(readRules(t, path))
	require.NoError(t, err)
	got := set.Assign([]masking.Table{{Schema: "public", Name: "crm_people", Columns: []masking.ColumnInfo{{Name: "full_name", Type: columnType}}}})
	written, err := os.ReadFile(path)
	require.NoError(t, err)
	return got[0].Transform, string(written)
}

// A decision for one column has to win against a rule for many that names the column too.
func TestDecideRule_WinsAgainstARuleForManyTables(t *testing.T) {
	t.Parallel()
	const own = `  - {table: "public.crm_people", column: "full_name", transform: free_text, why: "earlier"}` + "\n"
	for _, d := range []struct{ was, now string }{{"preserve", "name"}, {"name", "preserve"}} {
		for _, typed := range []string{"", ", type: text"} {
			broad := `  - {table: "crm_*", column: full_name` + typed + `, transform: ` + d.was + `, why: "a shortcut"}` + "\n"
			for name, body := range map[string]string{"new": broad, "replaced below": broad + own, "replaced above": own + broad} {
				for _, columnType := range []string{"text", "character varying"} {
					t.Run(name+" "+d.now+typed+" "+columnType, func(t *testing.T) {
						t.Parallel()
						got, _ := afterDeciding(t, columnType, "rules:\n"+body, crmName(d.now))
						require.Equal(t, d.now, got)
						got, file := afterDeciding(t, columnType, "rules:\n"+body, crmName(d.was), crmName(d.now))
						require.Equal(t, d.now, got, "changed again")
						require.NotContains(t, file, "earlier")
						require.Equal(t, 1+strings.Count(typed, "type"), strings.Count(file, "public.crm_people"), file)
					})
				}
			}
		}
	}
}

// Only a rule above that is as specific moves a decision.
func TestDecideRule_AReplacedRuleStaysWhereItWins(t *testing.T) {
	t.Parallel()
	body := `rules:
  - {table: "crm_*", column: "*_name", transform: name, why: "less specific"}
  - {table: "crm_*", column: "email", transform: email, why: "another column"}
  - {table: "shop_*", column: "full_name", transform: name, why: "other tables"}
  - {table: "public.crm_people", column: "full_name", transform: name, why: "earlier"}
  - {table: "crm_*", column: "full_name", transform: name, why: "below"}
`
	got, file := afterDeciding(t, "text", body, crmName("preserve"))
	require.Equal(t, "preserve", got)
	require.Less(t, strings.Index(file, "other tables"), strings.Index(file, "decided"))
	require.Less(t, strings.Index(file, "decided"), strings.Index(file, "below"))
}

// The comments stay with what they are about: the file, and the rule below them.
func TestDecideRule_KeepsEachCommentInItsPlace(t *testing.T) {
	t.Parallel()
	for name, body := range map[string]string{
		"with rules": `# About this file.

# Read this first.
rules:
  # About the shops.
  - {table: "shop_*", column: "city", transform: preserve, why: "a city"}
`,
		"without rules": "# About this file.\n\n# Read this first.\nrules:\n",
		"empty list":    "# About this file.\n\n# Read this first.\nrules: []\n",
		"only comments": "# About this file.\n\n# Read this first.\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got, file := afterDeciding(t, "text", body, crmName("preserve"))
			require.Equal(t, "preserve", got)
			require.True(t, strings.HasPrefix(file, "# About this file.\n\n# Read this first.\n"), file)
			if name == "with rules" {
				require.Less(t, strings.Index(file, "decided"), strings.Index(file, "# About the shops."), file)
				require.Less(t, strings.Index(file, "# About the shops."), strings.Index(file, "shop_*"), file)
			}
		})
	}
}

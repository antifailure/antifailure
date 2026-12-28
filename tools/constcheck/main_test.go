package main

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var rules = map[string][]string{
	"DDL lint rules":      seventeen(),
	"detection analyzers": thirteen(),
	"fidelity states":     {"unmeasured", "absent", "refused", "substituted", "reproduced"},
}

func seventeen() []string {
	out := make([]string, 0, 17)
	for i := 0; i < 17; i++ {
		out = append(out, "rule_"+string(rune('a'+i)))
	}
	return out
}

func thirteen() []string {
	out := make([]string, 0, 13)
	for i := 0; i < 13; i++ {
		out = append(out, "analyzer_"+string(rune('a'+i)))
	}
	return out
}

func found(t *testing.T, body string) []finding {
	t.Helper()
	return checkCounts("f.md", body, rules, map[string]int{})
}

// The defect this tool exists for, in the words it was actually written in.
func TestTheHistoricalDefect(t *testing.T) {
	for _, text := range []string{
		"| `migration_lint` | Any of the six migration lint rules. |",
		"Every migration finding, including the six lint rules, has a rule name.",
		"MigrationLint governs all six lint rules together.",
		"It diffs pg_stat_statements and applies six lint rules.",
	} {
		f := found(t, text)
		if len(f) != 1 {
			t.Fatalf("%q: got %d findings, want 1", text, len(f))
		}
		if !strings.Contains(f[0].why, "There are 17") {
			t.Fatalf("%q: %s", text, f[0].why)
		}
	}
}

// The regression for the bug that made this tool report success while missing
// half of what it was pointed at.
//
// A greedy quantifier for the words between a number and its noun consumed
// "analyzers read the" out of this sentence, leaving the noun outside the
// match. Two of the four wrong analyzer counts went unreported and the tool
// exited having said nothing about them, which is exactly what a working tool
// on a clean tree looks like. If this goes green while TestFillerWords stays
// green, the gap measurement has been replaced by something that only handles
// one of the two shapes.
func TestNounImmediatelyAfterTheCount(t *testing.T) {
	f := found(t, "Twelve analyzers read the repository and say what they assumed.")
	if len(f) != 1 {
		t.Fatalf("got %d findings, want 1: the noun directly after the count was missed", len(f))
	}
	if !strings.Contains(f[0].why, "There are 13") {
		t.Fatal(f[0].why)
	}
}

func TestFillerWordsBetweenCountAndNoun(t *testing.T) {
	if f := found(t, "Any of the six migration lint rules."); len(f) != 1 {
		t.Fatalf("got %d findings, want 1", len(f))
	}
	// Four words is past the limit, so this is a different sentence rather
	// than a longer noun phrase.
	if f := found(t, "Six of the ways a very short lint rules list can be read."); len(f) != 0 {
		t.Fatalf("got %d findings, want 0: %v", len(f), f[0].why)
	}
}

// The three correct comments that a rule keyed only on the count called wrong.
func TestCountInsideAHypotheticalIsNotAClaim(t *testing.T) {
	for _, text := range []string{
		"When two analyzers disagree, the stronger evidence wins.",
		"Questions are the things af init has to ask, because a finding was below the confidence threshold or two analyzers disagreed.",
		"It caches file contents so that ten analyzers reading package.json read the disk once.",
	} {
		if f := found(t, text); len(f) != 0 {
			t.Fatalf("%q: %s", text, f[0].why)
		}
	}
}

// The restraint that is the whole reason a gate like this stays believed.
func TestUnclaimedSubsetIsNotFlagged(t *testing.T) {
	for _, text := range []string{
		"The lint rules cover VACUUM FULL and CLUSTER, both of which rewrite the table offline.",
		"A lint rule that says unsafe and stops is a lint people disable.",
		"Two of those rules are worth reading before you write any code.",
	} {
		if f := found(t, text); len(f) != 0 {
			t.Fatalf("%q: %s", text, f[0].why)
		}
	}
}

// A number joined to the token before it by a hyphen is part of that token.
//
// Found by declaring a set whose noun appears in markup, which none of the
// earlier sets did: a class attribute puts several Tailwind classes within
// three words of any noun that follows, and this exact string was read as a
// claim that there are three verdicts.
func TestHyphenatedNumberIsNotACount(t *testing.T) {
	body := `<span className="gap-6 text-black/35"> lint rules</span>`
	if f := found(t, body); len(f) != 0 {
		t.Fatalf("a Tailwind class was read as a count: %s", f[0].why)
	}
	// The same number standing on its own is still a count.
	if f := found(t, "There are 3 lint rules."); len(f) != 1 {
		t.Fatalf("got %d findings, want 1: the hyphen guard swallowed a real count", len(f))
	}
}

// A page's sidebar order is configuration and not a claim about the page's
// subject, which is the false alarm providers/databases.md produced: a colon
// ends a sentence here, so "order: 2" left a sentence beginning "2" carrying
// the first noun of the body.
func TestFrontmatterOrderIsNotACount(t *testing.T) {
	const frontmatter = "---\ntitle: Lint rules\nsidebar:\n  order: 3\n---\n\n"

	if f := found(t, frontmatter+"A lint rule is what a migration is measured against."); len(f) != 0 {
		t.Fatalf("a sidebar order was read as a count: %s", f[0].why)
	}
	// The guard must not blind the file it appears in. A wrong count in the
	// body of a page that has frontmatter is still a wrong count.
	if f := found(t, frontmatter+"There are 3 lint rules."); len(f) != 1 {
		t.Fatalf("got %d findings, want 1: the frontmatter guard swallowed a count in the body", len(f))
	}
	// And only numeric scalars are blanked, because description is prose that
	// states counts. The overview page's says "The five things a build can add".
	if f := found(t, "---\ntitle: Lint rules\ndescription: There are 3 lint rules.\n---\n\nBody."); len(f) != 1 {
		t.Fatalf("got %d findings, want 1: a counted claim in a description went unread", len(f))
	}
}

func TestCorrectCountIsSilent(t *testing.T) {
	for _, text := range []string{
		"Any of the seventeen migration lint rules.",
		"Thirteen analyzers read the repository.",
		"17 lint rules run against every migration.",
	} {
		if f := found(t, text); len(f) != 0 {
			t.Fatalf("%q: %s", text, f[0].why)
		}
	}
}

// The number has to count the noun, not merely appear beside it.
func TestNounMustBeWhatIsCounted(t *testing.T) {
	for _, text := range []string{
		"Six tables were rewritten, and the lint rules ran against all of them.",
		"Six statements, then the lint rules report what they found.",
	} {
		if f := found(t, text); len(f) != 0 {
			t.Fatalf("%q: %s", text, f[0].why)
		}
	}
}

// nineteenSurfaces stands in for the change surfaces, which is the set the
// false alarm below was raised against.
func nineteenSurfaces() map[string][]string {
	out := make([]string, 0, 19)
	for i := 0; i < 19; i++ {
		out = append(out, "surface_"+string(rune('a'+i)))
	}
	return map[string][]string{"change surfaces": out}
}

// The false alarm that failed this gate on a correct page, in the shape it had
// there. Prose in TypeScript is string literals. A literal ending `version.",`
// has no space after its full stop, so the sentence ran on through the end of
// the array and the start of a component and took in the heading below. The
// list item supplied the word "change", the heading supplied "Two ...
// surfaces", and neither is about the other.
func TestASentenceDoesNotRunOnPastTheEndOfAStringLiteral(t *testing.T) {
	body := strings.Join([]string{
		`  "Interfaces marked internal may change without notice. The documented API will not change incompatibly without a version.",`,
		`];`,
		``,
		`export function DeveloperPolicyPage() {`,
		`  return (`,
		`    <StaticPage`,
		`      heading="Two programmable surfaces, and what each one is allowed to do."`,
		`      lead="The control plane has an HTTP API."`,
	}, "\n")
	if f := checkCounts("legal-pages.tsx", body, nineteenSurfaces(), map[string]int{}); len(f) != 0 {
		t.Fatalf("a heading was read as a count of the set a sentence in another string literal mentions: %s", f[0].why)
	}
}

// The same run-on where a string literal closes an attribute or an expression:
// `.">`, `."/>` and `."}` end the sentence as `.",` does, so a heading in the
// next element is not read as part of the sentence before it.
func TestASentenceDoesNotRunOnPastTheEndOfAnAttributeOrExpression(t *testing.T) {
	for _, end := range []string{`">`, `"/>`, `"}`} {
		body := strings.Join([]string{
			`    <StaticPage lead="Interfaces marked internal may change without notice.` + end,
			`      <h2>{"Two programmable surfaces, and what each one is allowed to do."}</h2>`,
		}, "\n")
		if f := checkCounts("legal-pages.tsx", body, nineteenSurfaces(), map[string]int{}); len(f) != 0 {
			t.Errorf("after %s a heading was read as a count of the set the sentence before it mentions: %s", end, f[0].why)
		}
	}
}

// The other half: a claim that sits inside one string literal, with its
// context word beside it, is still a claim. Ending sentences at a closing quote
// must not be how this gate stops reading TypeScript.
func TestAMiscountInsideOneStringLiteralIsStillFound(t *testing.T) {
	body := `  "The classifier sorts every change into two surfaces.",` + "\n" + `];`
	f := checkCounts("legal-pages.tsx", body, nineteenSurfaces(), map[string]int{})
	if len(f) != 1 {
		t.Fatalf("got %d findings, want 1", len(f))
	}
	if !strings.Contains(f[0].why, "There are 19") {
		t.Fatalf("%s", f[0].why)
	}
}

// A wrapped paragraph puts the count on one line and the noun on the next.
func TestClaimWrappedAcrossLines(t *testing.T) {
	f := found(t, "the lock a migration held, what Postgres rewrote, the six lint\nrules, the plans that changed and the query counts")
	if len(f) != 1 {
		t.Fatalf("got %d findings, want 1: a wrapped claim was not seen as one claim", len(f))
	}
	if f[0].line != 1 {
		t.Fatalf("line %d, want the line the count is on", f[0].line)
	}
}

// Rule 2 on an identifier column says which member is missing.
func TestTableNamesTheMissingMember(t *testing.T) {
	rows := [][]string{{"`absent`", "x"}, {"`refused`", "x"}, {"`substituted`", "x"}, {"`reproduced`", "x"}}
	f, ok := checkTable("inventory.md", "fidelity states", rows, rules["fidelity states"])
	if !ok {
		t.Fatal("a table missing a member was accepted")
	}
	if !strings.Contains(f.why, "unmeasured") {
		t.Fatalf("did not name the missing member: %s", f.why)
	}
}

func TestCompleteIdentifierTablePasses(t *testing.T) {
	var rows [][]string
	for _, m := range rules["fidelity states"] {
		rows = append(rows, []string{"`" + m + "`", "x"})
	}
	if _, ok := checkTable("inventory.md", "fidelity states", rows, rules["fidelity states"]); ok {
		t.Fatal("a complete table was rejected")
	}
}

// The lint rules table names each rule in English rather than by identifier,
// so only the row count can be compared. That half has to work, because it is
// the only thing standing between an eighteenth rule and a page that
// documents seventeen.
func TestEnglishTableComparesRowCount(t *testing.T) {
	var rows [][]string
	for i := 0; i < 16; i++ {
		rows = append(rows, []string{"**Some rule in prose**", "why", "fix"})
	}
	f, ok := checkTable("insights.md", "DDL lint rules", rows, rules["DDL lint rules"])
	if !ok {
		t.Fatal("a table one row short of the set was accepted")
	}
	if !strings.Contains(f.why, "16 rows for 17 members") {
		t.Fatalf("%s", f.why)
	}
	rows = append(rows, []string{"**One more**", "why", "fix"})
	if _, ok := checkTable("insights.md", "DDL lint rules", rows, rules["DDL lint rules"]); ok {
		t.Fatal("a complete table was rejected")
	}
}

func TestTableUnderHeading(t *testing.T) {
	body := strings.Join([]string{
		"## Before", "| A | B |", "| --- | --- |", "| ignore | me |", "",
		"## The states", "Some prose introducing it.", "",
		"| State | Means |", "| --- | --- |", "| `a` | x |", "| `b` | y |", "",
		"## After", "| A | B |", "| --- | --- |", "| ignore | me |",
	}, "\n")
	rows, err := tableUnder(body, "The states")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2: %v", len(rows), rows)
	}
	if rows[0][0] != "`a`" {
		t.Fatalf("first row %q, want the first member and not the header", rows[0][0])
	}
}

// A renamed heading has to stop the run. Returning no rows would make rule 2 a
// check that reads nothing and passes, which is the failure this whole tool is
// about one level up.
func TestMissingHeadingIsAnError(t *testing.T) {
	if _, err := tableUnder("## Something else\n\n| A |\n| --- |\n| x |\n", "The states"); err == nil {
		t.Fatal("a missing heading was not an error")
	}
	if _, err := tableUnder("## The states\n\nProse and no table at all.\n", "The states"); err == nil {
		t.Fatal("a missing table was not an error")
	}
}

func write(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "x.go")
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// Go carries the type only on the first spec of a const run. An untyped
// constant in the middle would be dropped by a reader that looked at each spec
// alone, and the count would come out short, which is the error this tool
// reports rather than makes.
func TestConstRunCarriesTheTypeForward(t *testing.T) {
	p := write(t, `package x
type Rule string
const (
	A Rule = "a"
	B      = "b"
	C      = "c"
)
type Other string
const D Other = "d"
`)
	got, err := goSet(p, constType, "Rule")
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "a,b,c" {
		t.Fatalf("got %v, want a b c", got)
	}
}

func TestSliceFuncAndRegistries(t *testing.T) {
	p := write(t, `package x
func DefaultAnalyzers() []Analyzer {
	return []Analyzer{&One{}, &Two{}, &Three{}}
}
var things = []Thing{{Name: "alpha"}, {Name: "beta"}, {Name: "gamma"}}
var reg = map[string]P{"stripe": {}, "github": {}, "resend": {}}
`)
	got, err := goSet(p, sliceFunc, "DefaultAnalyzers")
	if err != nil || len(got) != 3 || got[0] != "One" {
		t.Fatalf("slice func: %v %v", got, err)
	}
	got, err = goSet(p, sliceVar, "things")
	if err != nil || strings.Join(got, ",") != "alpha,beta,gamma" {
		t.Fatalf("slice var: %v %v", got, err)
	}
	got, err = goSet(p, mapVar, "reg")
	if err != nil || len(got) != 3 {
		t.Fatalf("map var: %v %v", got, err)
	}
}

func TestARenamedSymbolIsAnError(t *testing.T) {
	p := write(t, "package x\ntype Rule string\nconst A Rule = \"a\"\n")
	if _, err := goSet(p, constType, "Renamed"); err == nil {
		t.Fatal("a symbol that is not there was not an error")
	}
}

// The guard against this tool going quiet. Every declaration has to resolve
// against the real repository and come back with the size the code has, so a
// package move or a rename fails the build instead of silently reducing this
// gate to nothing.
func TestEveryDeclaredSetResolves(t *testing.T) {
	root := filepath.Join("..", "..")
	for _, s := range sets {
		got, err := goSet(filepath.Join(root, s.file), s.kind, s.symbol)
		if err != nil {
			t.Fatalf("%s: %v", s.name, err)
		}
		if len(got) < 3 {
			t.Fatalf("%s: %d members", s.name, len(got))
		}
		if s.noun == nil {
			t.Fatalf("%s: no noun", s.name)
		}
	}
	if len(sets) < 10 {
		t.Fatalf("%d sets declared; sets were removed rather than fixed", len(sets))
	}
}

// The lint rules are the reason this exists, so their real size is asserted
// here rather than only read. A test that reads the same file the tool reads
// proves they agree and nothing else.
func TestLintRulesAreSeventeen(t *testing.T) {
	got, err := goSet(filepath.Join("..", "..", "engine", "internal", "insights", "lint.go"), constType, "Rule")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 17 {
		t.Fatalf("%d lint rules, want 17. If a rule was added, the documentation "+
			"and this number both need it", len(got))
	}
}

// run has to say what it examined. Zero findings and a green exit are what a
// check that has stopped reaching its subject looks like, and the only thing
// that separates the two is the tool saying what it read.
func TestRunReportsWhatItExamined(t *testing.T) {
	var out bytes.Buffer
	_ = run(filepath.Join("..", ".."), &out)
	got := out.String()
	for _, want := range []string{
		"closed sets read from Go source",
		"sentences stating a count considered",
		"reference tables checked row for row",
		// Per set coverage, so that a set no sentence counts any more is
		// visible rather than absorbed into a total that still looks healthy.
		"held by",
		// Silence is not coverage. Nineteen oracle kinds that nothing
		// enumerates is a fine reason not to check them, and it has to be
		// visible as a decision rather than absent as an oversight.
		"deliberately not checked",
		"already gated elsewhere",
		// The anti-vacuum property, stated where a reader of the output sees
		// it rather than only in a comment they would have to go and find.
		"fails this command rather than being skipped",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("output does not say %q:\n%s", want, got)
		}
	}
	if m := regexp.MustCompile(`(\d+) sentences stating a count considered`).FindStringSubmatch(got); m == nil || m[1] == "0" {
		t.Fatalf("no counted sentences were considered at all:\n%s", got)
	}
	if m := regexp.MustCompile(`(\d+) reference tables checked`).FindStringSubmatch(got); m == nil || m[1] == "0" {
		t.Fatalf("no reference tables were checked at all:\n%s", got)
	}
	if len(unchecked) == 0 {
		t.Fatal("the deliberately unchecked list is empty, so the output claims a decision it no longer records")
	}
}

// The reachability half, proved able to fail three ways rather than assumed.
//
// Each mutation was also run against the real report.go and produced the
// message named here; these are the same three shapes as unit cases so they
// stay proved without editing the engine.
func TestReachabilityCatchesADeadConstant(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) string {
		p := filepath.Join(dir, "r.go")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ref := reachRef{name: "x", file: "r.go", prefix: "V", fn: "Verdict", want: 3}

	good := `package x
const (
	VA = "a"
	VB = "b"
	VC = "c"
)
func (r Run) Verdict() string {
	switch {
	case true:
		return VA
	case false:
		return VB
	}
	return VC
}
`
	write(good)
	got, err := checkReachable(dir, ref)
	if err != nil || len(got) != 0 {
		t.Fatalf("a complete function was rejected: %v %v", got, err)
	}

	// One constant no branch returns.
	write(strings.Replace(good, "\t\treturn VB", "\t\treturn VA", 1))
	got, err = checkReachable(dir, ref)
	if err != nil || len(got) != 1 || !strings.Contains(got[0].why, "VB") {
		t.Fatalf("a dead constant was not named: %v %v", got, err)
	}

	// A bare literal where a constant belongs.
	write(strings.Replace(good, "\treturn VC", "\treturn \"c\"", 1))
	got, err = checkReachable(dir, ref)
	if err != nil {
		t.Fatal(err)
	}
	var sawLiteral bool
	for _, f := range got {
		if strings.Contains(f.why, "bare string") {
			sawLiteral = true
		}
	}
	if !sawLiteral {
		t.Fatalf("a bare literal return was not reported: %v", got)
	}

	// The precondition. A block that changed size stops the run rather than
	// being checked against reasoning done for a different block.
	write(strings.Replace(good, `	VC = "c"`, "\tVC = \"c\"\n\tVD = \"d\"", 1))
	if _, err = checkReachable(dir, ref); err == nil {
		t.Fatal("a block that grew did not stop the run")
	}

	// And it refuses to read the wrong block at all rather than passing.
	write("package x\nconst QA = \"a\"\n")
	if _, err = checkReachable(dir, ref); err == nil {
		t.Fatal("a missing block did not stop the run")
	}
}

// The real declaration has to keep resolving, so a package move fails the
// build rather than quietly reducing this to nothing.
func TestDeclaredReachabilityResolves(t *testing.T) {
	root := filepath.Join("..", "..")
	if len(reachable) == 0 {
		t.Fatal("no reachability declarations")
	}
	for _, r := range reachable {
		got, err := checkReachable(root, r)
		if err != nil {
			t.Fatalf("%s: %v", r.name, err)
		}
		if len(got) != 0 {
			t.Fatalf("%s: %v", r.name, got[0].why)
		}
	}
}

// A markdown table row carries the same number of cells as its header, and a
// row that does not is two rows welded onto one line.
//
// This is not hypothetical and it is not cosmetic. A merge once joined two rows
// of a table in this repository into a single line, and one of them stopped
// existing as a row at all. Nothing noticed, because the file still parsed as a
// table and the defect is invisible in a diff of two long lines.
//
// What makes it worth a gate rather than a rule people follow during a merge:
// a resolution that drops a clause is at least legible in review. A resolution
// that drops a line break is not, and no amount of care during a merge finds
// it. Counting cells does, every time, in a few lines.
func TestEveryDocumentTableRowHasItsHeadersCellCount(t *testing.T) {
	root := filepath.Join("..", "..", "docs", "src", "content", "docs")
	var docs []string
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && filepath.Ext(path) == ".md" {
			docs = append(docs, path)
		}
		return err
	})
	if err != nil || len(docs) == 0 {
		t.Fatalf("no documentation pages found to check: %v", err)
	}

	checked := 0
	for _, path := range docs {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		for _, bad := range weldedRows(string(body)) {
			t.Errorf("%s:%d has %d cells where its header has %d. "+
				"A row with too many cells is usually two rows joined by a lost "+
				"newline during a merge, which still parses as a table. The row "+
				"starts: %s",
				filepath.Base(path), bad.line, bad.cells, bad.want, bad.excerpt)
		}
		checked++
	}
	if checked == 0 {
		t.Fatal("checked no documents, so this proved nothing")
	}
}

type weldedRow struct {
	line    int
	cells   int
	want    int
	excerpt string
}

// weldedRows returns every row whose cell count differs from the header of the
// table it is in. A table is a run of consecutive lines starting with "|"; the
// header is its first line and the delimiter row beneath it is skipped. Fenced
// code is not a table: a shell pipeline in one can start a line with "|".
func weldedRows(md string) []weldedRow {
	var out []weldedRow
	lines := strings.Split(md, "\n")
	want, row := 0, 0
	fenced := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "```") {
			fenced = !fenced
		}
		if fenced || !strings.HasPrefix(trimmed, "|") {
			want, row = 0, 0
			continue
		}
		n := countCellBoundaries(trimmed)
		row++
		if row == 1 {
			want = n
			continue
		}
		if row == 2 && strings.Trim(trimmed, "| -:") == "" {
			continue // the delimiter row
		}
		if n != want {
			excerpt := trimmed
			if len(excerpt) > 60 {
				excerpt = excerpt[:60] + "..."
			}
			out = append(out, weldedRow{line: i + 1, cells: n, want: want, excerpt: excerpt})
		}
	}
	return out
}

// countCellBoundaries counts the pipes that divide cells, which is not the same
// as counting pipes. GFM treats a pipe preceded by an odd number of backslashes
// as literal content, and a code span can carry one:
// `af model set\|show\|test\|rm`. Counting raw pipes called that row welded,
// and a gate whose findings are not all real gets ignored along with its true
// ones.
func countCellBoundaries(row string) int {
	n := 0
	for i := 0; i < len(row); i++ {
		if row[i] != '|' {
			continue
		}
		slashes := 0
		for j := i - 1; j >= 0 && row[j] == '\\'; j-- {
			slashes++
		}
		if slashes%2 == 0 {
			n++
		}
	}
	return n
}

// The gate has to be able to fail, so this is the exact shape of the defect:
// two well formed rows with the newline between them removed.
func TestAWeldedRowIsCaught(t *testing.T) {
	good := "| a | b |\n| --- | --- |\n| 8.9 Design | built |\n| 8.10 Deploy | written |\n"
	if bad := weldedRows(good); len(bad) != 0 {
		t.Fatalf("a well formed table was reported: %+v", bad)
	}
	pipeline := "```sh\ncat plan.json\n| jq .a\n| \"x | y\"\n```\n"
	if bad := weldedRows(pipeline); len(bad) != 0 {
		t.Fatalf("a shell pipeline in a code fence was read as a table: %+v", bad)
	}
	// And the fence closes, or everything after the first one goes unread.
	if bad := weldedRows(pipeline + "| a | b |\n| --- | --- |\n| 1 | 2 | 3 |\n"); len(bad) != 1 {
		t.Fatalf("a welded row after a code fence was missed: %+v", bad)
	}

	welded := "| a | b |\n| --- | --- |\n| 8.9 Design | built || 8.10 Deploy | written |\n"
	bad := weldedRows(welded)
	if len(bad) != 1 {
		t.Fatalf("the welded row was not caught, got %+v", bad)
	}
	if bad[0].cells <= bad[0].want {
		t.Errorf("expected more cells than the header, got %d against %d", bad[0].cells, bad[0].want)
	}
}

// The escape has to hold in both directions, because the fix for a false
// finding is the usual way a gate quietly stops catching the real thing.
// A cell holding `af model set\|show\|test\|rm` has three escaped pipes that
// GFM renders as text; a row carrying them is not welded. A pipe behind an
// escaped backslash still divides a cell, so parity is what decides it rather
// than the presence of a backslash.
func TestAnEscapedPipeIsNotACellBoundary(t *testing.T) {
	escaped := `| a | b |
| --- | --- |
| set\|show\|rm | built |
`
	if bad := weldedRows(escaped); len(bad) != 0 {
		t.Errorf("escaped pipes were counted as cell boundaries: %+v", bad)
	}

	// Two backslashes are one escaped backslash, so the pipe after them is a
	// real boundary and this row genuinely has one cell too many.
	realBoundary := `| a | b |
| --- | --- |
| ends with a backslash \\| built | spilled |
`
	if bad := weldedRows(realBoundary); len(bad) != 1 {
		t.Fatalf("a pipe behind an escaped backslash should divide a cell, got %+v", bad)
	}

	if n := countCellBoundaries(`| set\|show |`); n != 2 {
		t.Errorf("counted %d boundaries where the row has 2", n)
	}
}

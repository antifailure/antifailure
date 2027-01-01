package cli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spf13/cobra"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/verify"
)

// MaskPlanJSON is the machine readable plan.
type MaskPlanJSON struct {
	RulesHash string `json:"rules_hash"`
	Runnable  bool   `json:"runnable"`
	// Which database the schema was read from. A plan is about a schema, and
	// two databases here can differ by the migration somebody is writing.
	Source  string `json:"source,omitempty"`
	Tables  int    `json:"tables"`
	Columns int    `json:"columns"`
	Rows    int64  `json:"rows_estimated"`
	// Reviewed counts the columns a preserve rule covers. They are listed among
	// the assignments with their decision, nothing is written to them, and so
	// they are not counted in Columns.
	Reviewed int `json:"reviewed"`
	// TablesNotWritten counts the tables whose every assigned column is
	// preserved. Each gets no statement, and none is counted in Tables.
	TablesNotWritten int              `json:"tables_not_written"`
	Assignments      []AssignmentJSON `json:"assignments"`
	Unclassified     []AssignmentJSON `json:"unclassified"`
	// CopiedUnchanged counts the unclassified columns the default could not
	// empty, which ship holding exactly what production holds. It is the
	// number that used to be discoverable only by reading the unclassified
	// list to the end and counting the ones that did not say emptied.
	CopiedUnchanged int              `json:"copied_unchanged"`
	Problems        []AssignmentJSON `json:"problems"`
	// Definitions names the parts of the schema, such as a default or a function,
	// that hold what looks like real data. Masking leaves them as they are.
	Definitions []string `json:"definitions,omitempty"`
	// NotLooked names columns that a foreign key fills with the masked value in a
	// table the login may not read, so nobody could look for rows the key leaves out.
	NotLooked []string `json:"not_looked,omitempty"`
}

// AssignmentJSON is one column's decision.
type AssignmentJSON struct {
	Table       string `json:"table"`
	Column      string `json:"column"`
	Type        string `json:"type"`
	Transform   string `json:"transform,omitempty"`
	Link        string `json:"link,omitempty"`
	Why         string `json:"why,omitempty"`
	FromDefault bool   `json:"from_default,omitempty"`
	Problem     string `json:"problem,omitempty"`
}

func assignmentJSON(a masking.Assignment) AssignmentJSON {
	return AssignmentJSON{
		Table: a.Table.String(), Column: a.Column.Name, Type: a.Column.Type,
		Transform: a.Transform, Link: a.Link, Why: a.Why,
		FromDefault: a.FromDefault, Problem: a.Problem,
	}
}

// VerifyJSON is the machine readable verification report.
type VerifyJSON struct {
	Clean       bool          `json:"clean"`
	Tables      int           `json:"tables"`
	Columns     int           `json:"columns"`
	RowsSampled int64         `json:"rows_sampled"`
	SampleSize  int           `json:"sample_size"`
	Findings    []FindingJSON `json:"findings"`
	Skipped     []string      `json:"skipped,omitempty"`
	// Unread names the columns the scanner could not read, with the type
	// that made them unreadable, so clean is read as a claim about the
	// columns that were opened and not about these.
	Unread []UnreadJSON `json:"unread,omitempty"`
	// Unruled names the columns masking copied unchanged because no rule
	// covered them, and UnruledCount is how many. The count is a field of
	// its own so a script can read it without counting a list.
	Unruled      []string `json:"unruled,omitempty"`
	UnruledCount int      `json:"unruled_count"`
	// Definitions names what holds real looking data in the schema itself, and
	// NotLooked the places the scan did not look at.
	Definitions []string `json:"definitions,omitempty"`
	NotLooked   []string `json:"not_looked_at,omitempty"`
	// ReplacedKeys names the columns with JSON that the app may not be able to read.
	ReplacedKeys []verify.ReplacedKeys `json:"replaced_keys,omitempty"`
	// Kept names the columns that hold real values and are not plainly harmless.
	Kept []verify.KeptColumn `json:"kept,omitempty"`
}

// UnreadJSON is one column the scanner could not read.
type UnreadJSON struct {
	Table  string `json:"table"`
	Column string `json:"column"`
	Type   string `json:"type"`
	Reason string `json:"reason"`
	Ruled  bool   `json:"ruled"`
}

// verifyJSON renders a report for every command that carries one, so the
// four of them cannot drift into four different documents.
func verifyJSON(report verify.Report) VerifyJSON {
	doc := VerifyJSON{
		Clean: report.Clean(), Tables: report.Tables, Columns: report.Columns,
		RowsSampled: report.RowsSampled, SampleSize: report.SampleSize,
		Skipped: report.Skipped, Unruled: report.Unruled, UnruledCount: len(report.Unruled),
		Definitions: report.Definitions, NotLooked: report.NotLooked,
		ReplacedKeys: report.ReplacedKeys,
		Kept:         report.Kept,
	}
	for _, f := range report.Findings {
		doc.Findings = append(doc.Findings, FindingJSON{
			Table: f.Schema + "." + f.Table, Column: f.Column,
			Detector: f.Detector, Example: f.Example, Rows: f.Rows, Keep: f.Keep,
		})
	}
	for _, u := range report.Unread {
		doc.Unread = append(doc.Unread, UnreadJSON{
			Table: u.Schema + "." + u.Table, Column: u.Column, Type: u.Type,
			Reason: u.Reason, Ruled: u.Ruled,
		})
	}
	return doc
}

// verifyFailure is the error for a report that is not clean.
//
// A finding first, because a column the scan read and disliked is the more
// specific answer, and the unread finding gets its own code because the fix
// it asks for is a rule rather than a detector. Then a skip. This used to
// index Findings[0] on any unclean report, and a report whose only problem
// is a skipped column has no findings, so the strict Clean() that counts a
// skip turned a silent pass into an index out of range.
func verifyFailure(report verify.Report) error {
	if len(report.Findings) > 0 {
		f := report.Findings[0]
		if f.Detector == verify.DetectorUnreadSensitive {
			return aferrors.Coded(aferrors.AFMSK013,
				"table", f.Schema+"."+f.Table, "column", f.Column, "type", f.Example)
		}
		return aferrors.Coded(aferrors.AFMSK002,
			"detector", f.Detector, "table", f.Schema+"."+f.Table, "column", f.Column)
	}
	if len(report.Skipped) > 0 {
		where, detail, _ := strings.Cut(report.Skipped[0], ": ")
		table, column := where, ""
		if i := strings.LastIndex(where, "."); i >= 0 {
			table, column = where[:i], where[i+1:]
		}
		return aferrors.Coded(aferrors.AFMSK011, "table", table, "column", column, "detail", detail)
	}
	return nil
}

// printScan is shared by both verify commands, refresh and pull.
func printScan(env *Env, rep verify.Report, label string) {
	if why := rep.NothingToScan(); why != "" {
		env.Out.Println("  " + why)
	} else {
		env.Out.Status(SymbolOK, label, fmt.Sprintf("%d columns across %d tables, %d rows sampled",
			rep.Columns, rep.Tables, rep.RowsSampled))
	}
	printVerifyCoverage(env, rep)
}

// printVerifyCoverage says what the scan did not read and what masking left
// alone, after the verdict line of every command that verifies.
//
// Printed on a clean result as well as a failed one, which is the point: a
// clean line followed by nothing used to be the whole story, and the story
// had a bytea column in it that the scan never opened.
func printVerifyCoverage(env *Env, report verify.Report) {
	for _, s := range report.Skipped {
		env.Out.Printf("  %s could not be read: %s\n", env.Out.S(StyleWarn, SymbolWarn), s)
	}
	for _, u := range report.Unread {
		ruled := "no rule, copied unchanged"
		if u.Ruled {
			ruled = "replaced by its rule"
		}
		env.Out.Printf("  %s %s (%s)\n", env.Out.S(StyleWarn, SymbolWarn), u, ruled)
	}
	env.Out.Printf("  %d columns copied unchanged with no rule.\n", len(report.Unruled))
	for _, r := range report.ReplacedKeys {
		env.Out.Printf("  %s %s\n      %s\n", env.Out.S(StyleWarn, SymbolWarn), env.Out.Wrap(r.Explain(), 4), r.Keep)
	}
	for _, k := range report.Kept {
		env.Out.Printf("  %s %s\n", env.Out.S(StyleWarn, SymbolWarn), k)
	}
	printDefinitions(env, report.Definitions)
	for _, place := range report.NotLooked {
		// What no scan ever looks at is in the documentation and in the signed
		// report. Here it would be the same three lines on every run.
		if slices.Contains(verify.NeverLooked, place) {
			continue
		}
		env.Out.Printf("  Not looked at: %s.\n", place)
	}
}

// printDefinitions names what stands in the schema itself, which masking leaves
// as it is.
func printDefinitions(env *Env, definitions []string) {
	for _, d := range definitions {
		env.Out.Printf("  %s %s. Masking does not change the schema.\n", env.Out.S(StyleWarn, SymbolWarn), d)
	}
}

// printVerifyRefusal shows every reason a scan will not let a golden through.
//
// One printer for the three commands that refuse, because they had three
// copies of it and one of them was missing a half. `af golden refresh` printed
// its findings and stopped, then told the reader to add a rule for each column
// above. On a report whose only problem was a column the scan COULD NOT READ
// there were no findings, so the refusal printed nothing at all above an
// instruction pointing at a list that was never there, and the error naming
// the column went out through silent() with its message discarded. The golden
// was correctly refused and the reason reached nobody, which is the half of
// "say no" this product exists to get right.
func printVerifyRefusal(env *Env, report verify.Report) {
	for _, f := range report.Findings {
		env.Out.Printf("  %s %s\n", env.Out.S(StyleBad, SymbolFail), f)
	}
	printVerifyCoverage(env, report)
}

// refusalAdvice is what to do about a refusal, which depends on which kind it
// is.
//
// "Add a rule" is the wrong instruction for a column nobody could read: no
// rule makes an unreadable column readable, and a reader who follows it writes
// a rule, refreshes, and is refused again for the same reason.
func refusalAdvice(report verify.Report) string {
	const preamble = "The database copy was not published, so no app copy can use it. "
	if len(report.Findings) > 0 {
		return preamble + "Add a rule for each column above and refresh again."
	}
	return preamble + "A column the scan could not read has not passed. " +
		"Give the scan access to each column above, or remove the column, and refresh again."
}

// FindingJSON is one value that still looks real.
type FindingJSON struct {
	Table    string `json:"table"`
	Column   string `json:"column"`
	Detector string `json:"detector"`
	Example  string `json:"example"`
	Rows     int    `json:"rows"`
	Keep     string `json:"keep,omitempty"`
}

func newMaskCommand(env *Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "mask",
		Short: "Replace personal data in the app copy with fake values",
		Long: strings.TrimSpace(`
Masking replaces personal data, such as names and email addresses, with fake
values. It reads your current database schema each time, so it sees columns you
added since the last run. A column no rule covers is reported to you.

Start with 'af mask init' to write the rules and 'af mask plan' to see what they
do.`),
	}
	cmd.AddCommand(newMaskInitCommand(env))
	cmd.AddCommand(newMaskDecideCommand(env))
	cmd.AddCommand(newMaskPlanCommand(env))
	cmd.AddCommand(newMaskApplyCommand(env))
	cmd.AddCommand(newMaskVerifyCommand(env))
	cmd.AddCommand(newMaskPreviewCommand(env))
	cmd.AddCommand(newMaskCrossStoreCommand(env))
	return cmd
}

// maskingWritten is what af mask init did, for the two commands that report it.
type maskingWritten struct {
	Path      string             `json:"path"`
	Source    string             `json:"source"`
	Tables    int                `json:"tables"`
	Columns   int                `json:"columns"`
	Rules     int                `json:"rules"`
	Undecided []maskingUndecided `json:"undecided,omitempty"`
	// Automatic lists the columns the planner chose a transform for itself,
	// because of their type or CHECK constraint. Each is a replacement that
	// somebody can override with af mask decide.
	Automatic []maskingAutomatic `json:"automatic,omitempty"`
}

// maskingAutomatic is one column the planner decided for the person.
type maskingAutomatic struct {
	Table     string `json:"table"`
	Column    string `json:"column"`
	Transform string `json:"transform"`
	Why       string `json:"why"`
}

// maskingUndecided is one column that needs a decision.
type maskingUndecided struct {
	Table  string `json:"table"`
	Column string `json:"column"`
	Reason string `json:"reason"`
}

func newMaskInitCommand(env *Env) *cobra.Command {
	var branch string
	var force bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Write masking.yaml with a rule for every column that needs one",
		Long: strings.TrimSpace(`
Reads your database schema and writes masking.yaml, with one rule per column. It
uses this app copy's database when one is running, and your source database
otherwise.

A column it recognizes, such as an email address, gets a matching rule.
Other Postgres text can be scrambled in place if a sample looks like codes
and passes the privacy checks. Length, punctuation and equal rows stay
visible. Use nullify to empty a nullable column.
Numbers, times and UUIDs usually keep their values.

It does not replace an existing masking.yaml unless you add --force.
`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			written, err := writeMaskingRules(cmd.Context(), env, branch, force)
			if err != nil {
				return err
			}
			if env.Out.Format == FormatJSON {
				return env.Out.JSON(written)
			}
			env.Out.Status(env.Out.S(StyleGood, SymbolOK), "masking rules",
				fmt.Sprintf("written from %d tables, %d columns", written.Tables, written.Columns))
			env.Out.Printf("  %s, read from %s\n", short(env.WorkDir, written.Path), written.Source)
			renderUndecided(env, written)
			renderAutomatic(env, written)
			env.Out.Hint("Read it, then see what it does column by column with", "af mask plan")
			return nil
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose app copy to read (default: the current branch)")
	cmd.Flags().BoolVar(&force, "force", false, "Replace an existing masking file. Your edits to it are lost")
	return cmd
}

// writeMaskingRules is the work behind af mask init, shared with af init.
func writeMaskingRules(ctx context.Context, env *Env, branch string, force bool) (*maskingWritten, error) {
	o, err := orchestrator(env, branch, false)
	if err != nil {
		return nil, err
	}
	path := o.MaskingRulesPath()
	if _, statErr := os.Stat(path); statErr == nil && !force {
		return nil, aferrors.Coded(aferrors.AFMSK012, "path", path)
	}
	manifestPath, err := manifest.Find(env.WorkDir)
	if err != nil {
		return nil, err
	}
	root := repoRoot(manifestPath)
	// Before the database is opened, so that a refusal costs nothing.
	if rel, relErr := filepath.Rel(root, path); relErr == nil {
		if err := refuseUnplain(root, filepath.ToSlash(rel)); err != nil {
			return nil, err
		}
	}
	res, err := o.MaskDraft(ctx)
	if err != nil {
		return nil, err
	}
	rules := masking.DraftRules(res.Tables, res.Assignments)
	columns := 0
	for _, t := range res.Tables {
		columns += len(t.Columns)
	}
	body := masking.RulesFile(rules, res.Source, len(res.Tables), columns)
	if err := writePlain(root, path, []byte(body), 0o644, 0o755); err != nil {
		return nil, fmt.Errorf("mask init: %w", err)
	}
	undecidedOut := undecidedEntries(res.Assignments, res.Refused)
	return &maskingWritten{
		Path: path, Source: res.Source, Tables: len(res.Tables), Columns: columns, Rules: len(rules),
		Undecided: undecidedOut, Automatic: automaticEntries(res.Assignments),
	}, nil
}

// automaticEntries lists the planner's own choices for the columns that were
// not decided by a rule anybody wrote. preserve is kept out by masking.Automatic.
func automaticEntries(assignments []masking.Assignment) []maskingAutomatic {
	var out []maskingAutomatic
	for _, a := range masking.Automatic(assignments) {
		out = append(out, maskingAutomatic{
			Table: a.Table.String(), Column: a.Column.Name, Transform: a.Transform, Why: a.Why,
		})
	}
	return out
}

// undecidedEntries lists every column that needs a decision: the ones the
// built in rules could not decide, and the drafted rules the plan will refuse.
// A column appears once, sorted by table then column.
func undecidedEntries(assignments, refused []masking.Assignment) []maskingUndecided {
	seen := map[string]bool{}
	var out []maskingUndecided
	for _, group := range [][]masking.Assignment{masking.Undecided(assignments), refused} {
		for _, a := range group {
			key := a.Table.String() + "." + a.Column.Name
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, maskingUndecided{Table: a.Table.String(), Column: a.Column.Name, Reason: a.Problem})
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Table != out[j].Table {
			return out[i].Table < out[j].Table
		}
		return out[i].Column < out[j].Column
	})
	return out
}

// renderUndecided prints the "Needs your decision" section for columns that
// matched a built in rule but were refused. It is called by af mask init and
// by af init when it writes masking rules.
func renderUndecided(env *Env, written *maskingWritten) {
	if len(written.Undecided) == 0 {
		return
	}
	env.Out.Println("")
	env.Out.Section("Needs your decision")
	for _, u := range written.Undecided {
		env.Out.Printf("  %s\n", u.Table+"."+u.Column)
		env.Out.Printf("    %s\n", env.Out.Wrap(u.Reason, 4))
	}
	env.Out.Println("")
	env.Out.Printf("  %s\n", env.Out.Wrap("af mask plan refuses these until masking.yaml says what to do with each", 0))
}

// automaticShown is how many chosen columns the summary lists before it says
// how many more there are. The JSON output always lists all of them.
const automaticShown = 8

// renderAutomatic prints the "Chosen for you" section: the columns the planner
// picked a transform for from their type or CHECK constraint, each with the
// reason and how to choose differently. Called by af mask init and by af init
// when it writes masking rules.
func renderAutomatic(env *Env, written *maskingWritten) {
	if len(written.Automatic) == 0 {
		return
	}
	env.Out.Println("")
	env.Out.Section("Chosen for you")
	shown := written.Automatic
	if len(shown) > automaticShown {
		shown = shown[:automaticShown]
	}
	for _, a := range shown {
		env.Out.Printf("  %s  %s\n", a.Table+"."+a.Column, a.Transform)
		env.Out.Printf("    %s\n", env.Out.Wrap(a.Why, 4))
	}
	if more := len(written.Automatic) - len(shown); more > 0 {
		env.Out.Printf("  and %d more; af mask plan shows each one\n", more)
	}
	env.Out.Println("")
	env.Out.Printf("  %s\n", env.Out.Wrap(
		"Each one is a replacement, never a copy. To choose differently: "+
			"af mask decide <schema.table.column> <transform> --why <reason>", 0))
}

func newMaskPlanCommand(env *Env) *cobra.Command {
	var branch string
	cmd := &cobra.Command{
		Use:   "plan",
		Short: "Show what masking would do to each column",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o, err := orchestrator(env, branch, false)
			if err != nil {
				return err
			}
			res, err := o.MaskPlan(cmd.Context())
			if err != nil {
				return err
			}
			return renderMaskPlan(env, res.Plan, res.RulesHash, res.Source, res.Definitions...)
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose app copy to read (default: the current branch)")
	return cmd
}

// renderMaskPlan prints a masking plan as text or JSON.
//
// Apart from the command so it can be tested on a plan built by hand: the command
// itself needs a database to read a schema from, and what it prints is decided
// entirely here.
func renderMaskPlan(env *Env, plan masking.Plan, rulesHash, source string, definitions ...string) error {
	if env.Out.Format == FormatJSON {
		doc := MaskPlanJSON{
			RulesHash: rulesHash, Runnable: plan.Runnable(), Source: source,
			Tables: len(plan.Tables), Columns: plan.Columns(), Rows: plan.Rows(),
			Reviewed: len(plan.Reviewed()), TablesNotWritten: len(plan.Unwritten),
			CopiedUnchanged: len(plan.CopiedUnchanged()),
			Definitions:     definitions,
			NotLooked:       plan.NotLooked,
		}
		for _, t := range append(slices.Clone(plan.Tables), plan.Unreached...) {
			for _, a := range t.Columns {
				doc.Assignments = append(doc.Assignments, assignmentJSON(a))
			}
		}
		// The reviewed columns are decisions too, and a machine reading
		// the plan sees them with the rest.
		for _, a := range plan.Reviewed() {
			doc.Assignments = append(doc.Assignments, assignmentJSON(a))
		}
		for _, a := range plan.Unclassified {
			doc.Unclassified = append(doc.Unclassified, assignmentJSON(a))
		}
		for _, a := range plan.Problems {
			doc.Problems = append(doc.Problems, assignmentJSON(a))
		}
		return env.Out.JSON(doc)
	}

	env.Out.Section("Masking plan")
	// Which database this describes. A plan read from the source and a
	// plan read from a branch can differ by exactly the migration
	// somebody is working on, and a plan that does not say which it is
	// is a plan that can be trusted for the wrong schema.
	if source != "" {
		env.Out.Printf("  Read from %s.\n", source)
	}
	env.Out.Printf("  %d columns across %d tables, about %d rows.\n",
		plan.Columns(), len(plan.Tables), plan.Rows())
	// Reviewed columns are decisions and are listed below, and nothing
	// is written to them, so they are counted apart from the rewrites.
	if reviewed := len(plan.Reviewed()); reviewed > 0 {
		env.Out.Printf("  %d columns were reviewed and found safe, so nothing is written to them. "+
			"%d tables have only such columns and are not changed.\n",
			reviewed, len(plan.Unwritten))
	}
	// The count that matters, at the top, beside the count that
	// reassures. It used to be discoverable only by reading the
	// unclassified list at the very end and counting the rows that
	// did not say emptied, which on this repository was 145 lines
	// after several hundred lines of assignments.
	env.Out.Printf("  %d columns have no rule, and %d of those are copied unchanged.\n",
		len(plan.Unclassified), len(plan.CopiedUnchanged()))
	printDefinitions(env, definitions)
	env.Out.Println("")
	env.Out.Raw(plan.Explain())

	if len(plan.Unclassified) > 0 {
		env.Out.Section("Columns no rule covers")
		// Which of these actually shipped, per row.
		//
		// This said "so they ship as they are" about the whole list, and
		// most of the list is emptied by the default rather than shipped.
		// The two are genuinely different outcomes and a person reading
		// their own schema could not tell which had happened to which
		// column, which is the one thing the list is for.
		env.Out.Println(env.Out.Wrap(
			"No rule says what happens to these. Each one shows what the default did "+
				"with it. Add a rule for each, or decide that the default is fine.", 0))
		env.Out.Println("")
		for _, a := range plan.Unclassified {
			did := "COPIED UNCHANGED"
			if a.Transform != "" {
				did = "emptied by default (" + a.Transform + ")"
				if a.Transform != "nullify" && !strings.HasPrefix(a.Transform, "empty_") {
					did = "replaced by default (" + a.Transform + ")"
				}
			}
			env.Out.Printf("  %s.%s  (%s)  %s\n",
				a.Table, a.Column.Name, a.Column.Type, did)
		}
		env.Out.Println("")
	}
	if len(plan.Problems) > 0 {
		env.Out.Section("Problems")
		for _, a := range plan.Problems {
			env.Out.Printf("  %s %s.%s: %s\n",
				env.Out.S(StyleBad, SymbolFail), a.Table, a.Column.Name, a.Problem)
		}
		env.Out.Println("")
		env.Out.Println(env.Out.Wrap(
			"This plan will not be run. A masking run that fails partway leaves a table "+
				"neither real nor safe, and you cannot tell which rows are which.", 0))
		return aferrors.Coded(aferrors.AFMSK010,
			"detail", masking.DescribeProblems(plan.Problems))
	}
	return nil
}

func newMaskApplyCommand(env *Env) *cobra.Command {
	var branch string
	cmd := &cobra.Command{
		Use:   "apply",
		Short: "Mask the data in this app copy's database",
		Long: strings.TrimSpace(`
Overwrites an unmasked branch with fake values. This cannot be undone.
A branch made from a masked copy is refused. Masking twice can bring back
original values. Use 'af mask plan' and 'af mask preview' to try rules.
Run 'af golden refresh' to use them on a fresh copy.
`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o, err := orchestrator(env, branch, false)
			if err != nil {
				return err
			}
			res, err := o.MaskApply(cmd.Context())
			if err != nil {
				return err
			}
			if env.Out.Format == FormatJSON {
				return env.Out.JSON(map[string]any{
					"tables": res.Tables, "rows": res.Rows,
					"duration":         res.Duration.Round(time.Millisecond).String(),
					"resumed":          res.Resumed,
					"copied_unchanged": len(res.CopiedUnchanged),
					"unruled":          res.CopiedUnchanged,
					"not_looked":       res.NotLooked,
				})
			}
			env.Out.Status(env.Out.S(StyleGood, SymbolOK), "masked",
				fmt.Sprintf("%d rows across %d tables in %s",
					res.Rows, res.Tables, res.Duration.Round(time.Second)))
			env.Out.Printf("  %d columns copied unchanged with no rule.\n", len(res.CopiedUnchanged))
			if note := masking.DescribeNotLooked(res.NotLooked); note != "" {
				env.Out.Printf("  %s\n", note)
			}
			env.Out.Hint("Check it with", "af mask verify")
			return nil
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose app copy to mask (default: the current branch)")
	return cmd
}

func newMaskVerifyCommand(env *Env) *cobra.Command {
	var branch string
	cmd := &cobra.Command{
		Use:   "verify",
		Short: "Scan the masked data for anything that still looks real",
		Long: strings.TrimSpace(`
Reads a sample of every column it can read as text and looks for personal data.
Exits 7 when it finds any.

Columns it cannot read are listed. If such a column has no masking rule and its
name suggests a secret, the check fails. It also prints how many columns were
copied unchanged because no rule covered them.`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o, err := orchestrator(env, branch, false)
			if err != nil {
				return err
			}
			report, err := o.MaskVerify(cmd.Context())
			if err != nil {
				return err
			}

			if env.Out.Format == FormatJSON {
				if err := env.Out.JSON(verifyJSON(report)); err != nil {
					return err
				}
				if !report.Clean() {
					return silent(verifyFailure(report))
				}
				return nil
			}

			if report.Clean() {
				printScan(env, report, "clean")
				return nil
			}

			env.Out.Section("What the scan found")
			printVerifyRefusal(env, report)
			env.Out.Println("")
			env.Out.Println(env.Out.Wrap(
				"A database copy like this cannot be used for app copies. Add a rule for each column above, "+
					"then run 'af mask plan' to see what is covered.", 0))
			return verifyFailure(report)
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose app copy to check (default: the current branch)")
	return cmd
}

func newMaskPreviewCommand(env *Env) *cobra.Command {
	var branch, table string
	var rows int
	cmd := &cobra.Command{
		Use:   "preview",
		Short: "Show what a few rows would look like after masking",
		Long: strings.TrimSpace(`
Reads a few rows, masks them in memory and prints them. It writes nothing.`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o, err := orchestrator(env, branch, false)
			if err != nil {
				return err
			}
			preview, err := o.MaskPreview(cmd.Context(), table, rows)
			if err != nil {
				return err
			}
			if env.Out.Format == FormatJSON {
				return env.Out.JSON(preview)
			}
			if len(preview) == 0 {
				env.Out.Println("Nothing is being masked. Run 'af mask plan' to see why.")
				return nil
			}
			for i, row := range preview {
				env.Out.Printf("\n  Row %d\n", i+1)
				for _, cell := range row {
					env.Out.Printf("    %-20s %s\n", cell.Column, env.Out.S(StyleDim, cell.Before))
					env.Out.Printf("    %-20s %s\n", "", env.Out.S(StyleGood, cell.After))
				}
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&table, "table", "", "Table to preview (default: the first one being masked)")
	cmd.Flags().IntVar(&rows, "rows", 3, "How many rows to show")
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose app copy to read (default: the current branch)")
	return cmd
}

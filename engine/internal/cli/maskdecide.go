package cli

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// af mask decide records one answer to a question under "Needs your decision"
// as a rule in the masking file, so nobody has to open masking.yaml to write
// it. The file stays the one place decisions live: this command only adds or
// replaces the rule for one column, and every other rule is left as it was.

// decideJSON is what af mask decide reports in JSON mode.
type decideJSON struct {
	Path      string `json:"path"`
	Table     string `json:"table"`
	Column    string `json:"column"`
	Transform string `json:"transform"`
	Replaced  bool   `json:"replaced"`
}

// errSayWhy is the refusal for a decision with no reason. The reason is kept in
// the file on purpose: it is what the next person reads before they change it.
var errSayWhy = errors.New("say why: a decision is kept in the file so the next person can read it")

func newMaskDecideCommand(env *Env) *cobra.Command {
	var branch, why, link string
	var satisfies bool
	cmd := &cobra.Command{
		Use:   "decide <table.column> <transform>",
		Short: "Record one masking decision as a rule in the masking file",
		Long: strings.TrimSpace(`
Answers one column by writing its rule into the masking file. The rule replaces
the existing rule for the same table and column, in the same place, or is added
at the end. Every other rule is left as it was.

The column is schema.table.column, the way the plan prints it. The reason is
required, because the file is read by the next person who has to decide the
same thing.`),
		Example: "af mask decide public.maker_accounts.id preserve --why \"A provider and a short id, kept as the account name.\"",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if strings.TrimSpace(why) == "" {
				return &usageError{err: errSayWhy}
			}
			table, column, err := splitColumnArgument(args[0])
			if err != nil {
				return &usageError{err: err}
			}
			rule := masking.Rule{
				Table: table, Column: column, Transform: args[1],
				Link: link, Why: why, SatisfiesChecks: satisfies,
			}
			path, replaced, err := recordDecision(env, branch, rule)
			if err != nil {
				return err
			}
			return renderDecision(env, decideJSON{
				Path: path, Table: table, Column: column, Transform: args[1], Replaced: replaced,
			})
		},
	}
	cmd.Flags().StringVar(&why, "why", "", "Why this transform, kept in the file for the next person (required)")
	cmd.Flags().StringVar(&link, "link", "", "Make this column mask identically to every other column with the same link")
	cmd.Flags().BoolVar(&satisfies, "satisfies-checks", false, "Confirm this transform's output passes every CHECK constraint on the column")
	cmd.Flags().StringVar(&branch, "branch", "", "Branch whose masking file to write, defaulting to the checked out one")
	return cmd
}

// decideMasking records a decision without printing anything, for the setup
// command to call with the answers it has already collected. column is
// schema.table.column, as the plan prints it.
func decideMasking(env *Env, branch, column, transform, why string) (replaced bool, err error) {
	if strings.TrimSpace(why) == "" {
		return false, errSayWhy
	}
	table, col, err := splitColumnArgument(column)
	if err != nil {
		return false, err
	}
	_, replaced, err = recordDecision(env, branch, masking.Rule{
		Table: table, Column: col, Transform: transform, Why: why,
	})
	return replaced, err
}

// recordDecision writes one rule into the masking file of the branch and
// returns the path it wrote.
func recordDecision(env *Env, branch string, rule masking.Rule) (path string, replaced bool, err error) {
	o, err := orchestrator(env, branch, false)
	if err != nil {
		return "", false, err
	}
	path = o.MaskingRulesPath()
	replaced, err = masking.DecideRule(path, rule)
	if err != nil {
		return path, false, err
	}
	return path, replaced, nil
}

// splitColumnArgument reads schema.table.column. The split is at the last dot,
// so the table keeps its schema: public.maker_accounts.id is the table
// public.maker_accounts and the column id.
func splitColumnArgument(arg string) (table, column string, err error) {
	const want = "is not a column: name it as schema.table.column, for example public.maker_accounts.id"
	i := strings.LastIndex(arg, ".")
	if i < 0 {
		return "", "", fmt.Errorf("%q %s", arg, want)
	}
	table, column = arg[:i], arg[i+1:]
	if column == "" || !strings.Contains(table, ".") || strings.HasPrefix(table, ".") || strings.HasSuffix(table, ".") {
		return "", "", fmt.Errorf("%q %s", arg, want)
	}
	return table, column, nil
}

// renderDecision prints the one line that says what was written, and where to
// check it.
func renderDecision(env *Env, doc decideJSON) error {
	if env.Out.Format == FormatJSON {
		return env.Out.JSON(doc)
	}
	name := doc.Table + "." + doc.Column
	if doc.Replaced {
		env.Out.Printf("replaced the rule for %s %s\n", name, doc.Transform)
	} else {
		env.Out.Printf("recorded: %s %s\n", name, doc.Transform)
	}
	env.Out.Printf("Check it with: af mask plan\n")
	return nil
}

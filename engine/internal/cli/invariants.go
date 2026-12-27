package cli

import (
	"strings"

	"github.com/spf13/cobra"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// InvariantsJSON is the machine readable result of asking the data.
type InvariantsJSON struct {
	Skipped    string                `json:"skipped,omitempty"`
	Held       bool                  `json:"held"`
	Violated   int                   `json:"violated"`
	Blocked    int                   `json:"blocked"`
	Invariants []env.InvariantResult `json:"invariants"`
	// MustHappen says whether such a row is there now. No run is going on, so
	// it never counts against anything.
	MustHappen []env.MustHappenResult `json:"mustHappen,omitempty"`
}

func newInvariantsCommand(e *Env) *cobra.Command {
	var branch string
	cmd := &cobra.Command{
		Use:   "invariants",
		Short: "Run your data rules against this app copy's database",
		Long: strings.TrimSpace(`
A data rule (invariants in antifailure.yaml) is a SQL query that must return no
rows, such as "orders with no customer". It catches a flow that looks fine on
screen and saves bad data. List them under invariants in antifailure.yaml.

'af test' and 'af ci' run them while your tasks (workflows in antifailure.yaml)
run, and again after them. Use this command to run them on their own. Each query
runs in a read-only transaction with its own time limit, so it cannot change
data.

If a query returns rows, the command exits 8. It prints the rows on your own
computer, and only the rule name and the count in CI. If a query could not run,
policy.unevaluated decides whether the command fails.

A data rule with must_happen says what a run should have done. There is no run
here, so the command only says whether such a row is there now.
`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o, m, err := orchestratorWithManifest(e, branch)
			if err != nil {
				return err
			}

			results, err := o.RunInvariants(cmd.Context())
			if err != nil {
				return err
			}
			must, err := o.AskMustHappen(cmd.Context())
			if err != nil {
				return err
			}
			if len(results)+len(must) == 0 {
				if e.Out.Format == FormatJSON {
					return e.Out.JSON(InvariantsJSON{Skipped: "This manifest declares no invariants."})
				}
				e.Out.Println("")
				// No full stop after the address. A reader's terminal and this
				// repository's own claimcheck both take the trailing period as
				// part of the URL, and /docs/guides/invariants. is a 404 that
				// somebody follows at the moment they already needed help.
				e.Out.Empty(
					"This manifest declares no invariants. They are the assertions the "+
						"application cannot make from the outside, and they are described at "+
						"https://antifailure.dev/docs/guides/invariants", "", "")
				return nil
			}

			return finishInvariants(e, m, results, must)
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose app copy to check (default: the current branch)")
	return cmd
}

// finishInvariants prints what the data said and turns it into the exit status.
func finishInvariants(e *Env, m *schema.Manifest, results []env.InvariantResult, must []env.MustHappenResult) error {
	if sharedLog(e) {
		results, must = env.SharedInvariants(results), env.SharedMustHappen(must)
	}
	rep := &env.TestReport{Invariants: results}
	violated, blocked := rep.InvariantsViolated(), rep.InvariantsBlocked()
	// The exit status is decided once, for both outputs, so a script that
	// reads the JSON and a person who reads the text get the same answer.
	note, exit := invariantsVerdict(m, rep)

	if e.Out.Format == FormatJSON {
		if err := e.Out.JSON(InvariantsJSON{
			Held: violated == 0 && blocked == 0, Violated: violated,
			Blocked: blocked, Invariants: results, MustHappen: must,
		}); err != nil {
			return err
		}
		return exit
	}

	e.Out.Section("Asking the data")
	printInvariants(e, rep)
	printThereNow(e, must)

	e.Out.Println("")
	e.Out.Printf("  %d held, %d violated, %d could not be checked\n",
		len(results)-violated-blocked, violated, blocked)
	if note != "" {
		e.Out.Note(StyleDim, note)
	}
	return exit
}

// printThereNow writes what a run must do, asked while no run is going on.
func printThereNow(e *Env, must []env.MustHappenResult) {
	if len(must) == 0 {
		return
	}
	e.Out.Println("")
	e.Out.Printf("  %s\n", e.Out.S(StyleDim, "must happen during a run"))
	for _, m := range must {
		switch {
		case m.Error != "":
			e.Out.Status(e.Out.S(StyleAccent, SymbolSkip), m.Name, "could not be asked")
			e.Out.Printf("      %s\n", asData(e.Out.Wrap(m.Error, 8), 6))
		case m.Happened:
			e.Out.Status(e.Out.S(StyleDim, SymbolSkip), m.Name, "such a row is there now")
			printRows(e, m.Columns, m.Rows)
		default:
			e.Out.Status(e.Out.S(StyleDim, SymbolSkip), m.Name, "no such row is there now")
		}
	}
}

// invariantsVerdict is what the invariants mean for the exit status of af
// invariants, and the note a person reads under the counts.
//
// A violated invariant fails the command, as it always has. An invariant that
// could not be checked is a finding at policy.unevaluated, the same finding af
// test and af ci build, so the three cannot disagree. At fail it fails the
// command. At warn it is noted and the command exits zero. At ignore it is
// dropped without a word. The note names the policy key, so the reader knows
// which setting decided it.
func invariantsVerdict(m *schema.Manifest, rep *env.TestReport) (note string, exit error) {
	if rep.InvariantsViolated() > 0 {
		return "", silent(failure(rep))
	}
	if rep.InvariantsBlocked() == 0 {
		return "", nil
	}
	run := report.Run{Invariants: reportInvariants(rep.Invariants)}
	f := unevaluatedFinding(run, report.Configure(m.Policy))
	if f == nil {
		return "An invariant that could not be checked is ignored, because policy.unevaluated is ignore.", nil
	}
	if f.Level == report.LevelWarn {
		return f.Title + " policy.unevaluated is warn, so this is recorded and does not fail the command.", nil
	}
	return "An invariant that could not be checked has not found anything. Because policy.unevaluated is fail, it counts against the change.",
		silent(gateError(*f))
}

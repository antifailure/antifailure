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
	Held       bool                  `json:"held"`
	Violated   int                   `json:"violated"`
	Blocked    int                   `json:"blocked"`
	Invariants []env.InvariantResult `json:"invariants"`
}

func newInvariantsCommand(e *Env) *cobra.Command {
	var branch string
	cmd := &cobra.Command{
		Use:   "invariants",
		Short: "Ask the data the questions the manifest declares",
		Long: strings.TrimSpace(`
An invariant is a read only statement that must return no rows, asked of the
branch, so that a flow which appears to succeed while corrupting data is caught
by the data rather than by the screen.

They are asked automatically after the workflows in 'af test' and 'af ci'. This
runs them on their own, which is what you want while writing one, or after a
migration, or when a run failed and you want to know whether the data is the
reason.

Every statement runs inside a transaction opened READ ONLY, so a write is
refused by Postgres rather than trusted not to happen, and each one has its own
timeout. Rows returned means the invariant is violated, and the rows are the
evidence: they are printed, because a check that tells you something is wrong
without telling you which rows has told you to go and do the work yourself.`),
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
			if len(results) == 0 {
				if e.Out.Format == FormatJSON {
					return e.Out.JSON(InvariantsJSON{Held: true})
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

			rep := &env.TestReport{Invariants: results}
			violated, blocked := rep.InvariantsViolated(), rep.InvariantsBlocked()
			// The exit status is decided once, for both outputs, so a script that
			// reads the JSON and a person who reads the text get the same answer.
			note, exit := invariantsVerdict(m, rep)

			if e.Out.Format == FormatJSON {
				if err := e.Out.JSON(InvariantsJSON{
					Held: violated == 0 && blocked == 0, Violated: violated,
					Blocked: blocked, Invariants: results,
				}); err != nil {
					return err
				}
				return exit
			}

			e.Out.Section("Asking the data")
			printInvariants(e, rep)

			e.Out.Println("")
			e.Out.Printf("  %d held, %d violated, %d could not be checked\n",
				len(results)-violated-blocked, violated, blocked)
			if note != "" {
				e.Out.Note(StyleDim, note)
			}
			return exit
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Branch to ask, defaulting to the checked out one")
	return cmd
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

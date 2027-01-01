package cli

import (
	"strings"

	"github.com/spf13/cobra"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/fidelity"
)

// FidelityJSON is the machine readable inventory.
//
// The score is a field rather than something a reader computes, and the
// exclusions travel with it in the same object, so that a caller cannot
// serialise the number without the list of what it left out.
type FidelityJSON struct {
	Inventory    fidelity.Inventory     `json:"inventory"`
	Score        fidelity.Score         `json:"score"`
	Percent      *int                   `json:"percent"`
	Requirements []fidelity.Requirement `json:"requirements,omitempty"`
}

func newFidelityCommand(e *Env) *cobra.Command {
	var branch string
	cmd := &cobra.Command{
		Use:   "fidelity",
		Short: "Show how closely this app copy matches production",
		Long: strings.TrimSpace(`
Lists each part of the app copy and says whether it is the real thing, a
stand-in, blocked or missing. The parts include your services, the data, the
test users and the outside APIs.

The percentage at the top counts the parts that match production. Parts that
could not be measured are left out of it and listed by name. Read the section
for the area you are changing, because the percentage covers everything.

To make this command fail when an area does not fully match, list the area
under fidelity.require in antifailure.yaml. It then exits 6, or 1 if the area
could not be measured.`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o, m, err := orchestratorWithManifest(e, branch)
			if err != nil {
				return err
			}
			if m.Fidelity != nil && m.Fidelity.Enabled != nil && !*m.Fidelity.Enabled {
				e.Out.Println(e.Out.Wrap(
					"The list is turned off by fidelity.enabled in antifailure.yaml. "+
						"Nothing was measured, which is not the same as everything having passed.", 0))
				return nil
			}

			inventory, err := o.Fidelity(cmd.Context())
			if err != nil {
				return err
			}

			var require []fidelity.Requirement
			if m.Fidelity != nil {
				require = inventory.Check(m.Fidelity.Require)
			}

			if e.Out.Format == FormatJSON {
				out := FidelityJSON{
					Inventory: inventory, Score: inventory.Score(), Requirements: require,
				}
				if pct, ok := out.Score.Percent(); ok {
					out.Percent = &pct
				}
				if err := e.Out.JSON(out); err != nil {
					return err
				}
				return requirementError(require)
			}

			e.Out.Section("How closely " + inventory.EnvID + " matches production")
			e.Out.Raw(inventory.Explain())
			if text := fidelity.ExplainRequirements(require); text != "" {
				e.Out.Println("")
				e.Out.Raw(text)
			}
			return requirementError(require)
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "",
		"Git branch whose app copy to check (default: the current branch)")
	return cmd
}

// requirementError turns an unmet requirement into the exit code for it.
//
// Two codes rather than one, because the two outcomes are different facts. A
// dimension that was measured and found wanting is a statement about the
// environment; a dimension that could not be measured is a statement about
// what we could see. Reporting the second as the first is how a report stops
// being believed, and it is exactly the failure this whole feature exists to
// avoid.
//
// The unmeasurable one is reported first when both are present. Somebody whose
// gate cannot be evaluated needs to know that before they are told which
// component is missing, because until it can be evaluated the other answer is
// not the whole answer.
func requirementError(reqs []fidelity.Requirement) error {
	for _, r := range reqs {
		if !r.Met && !r.Measurable {
			return aferrors.Coded(aferrors.AFFID002,
				"dimension", string(r.Dimension), "detail", r.Because)
		}
	}
	for _, r := range reqs {
		if !r.Met {
			return aferrors.Coded(aferrors.AFFID001,
				"dimension", string(r.Dimension), "detail", r.Because)
		}
	}
	return nil
}

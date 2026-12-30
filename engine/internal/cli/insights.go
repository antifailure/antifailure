package cli

import (
	"encoding/json"
	"os"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func newInsightsCommand(e *Env) *cobra.Command {
	var branch, baseline, save, against, runner string
	var limit int
	var skipRehearsal bool
	cmd := &cobra.Command{
		Use:   "insights",
		Short: "Check your migrations and queries against production-like data",
		Long: strings.TrimSpace(`
Runs your migrations on a temporary database made from your safe database copy
and times each statement, so you see a slow migration before you deploy. It also compares query
plans before and after, and compares this app copy's queries with a report you
saved from your base branch.

If a migration removes something, it also runs your previous release against the
migrated database. During a rolling deploy, both releases use that database.

Exits 5 when a migration fails. Exits 8 when the previous release breaks, or when
a migration loses records, unless policy.migration_failed in antifailure.yaml is
set to warn or ignore. Exits 7 when your migrations could not be tested. Checks
you turned off are listed by name.
`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o, manifest, err := orchestratorWithManifest(e, branch)
			if err != nil {
				return err
			}

			opts := env.InsightsOptions{
				Limit: limit, SkipRehearsal: skipRehearsal,
				Against: against, RunnerPath: runner,
			}
			if baseline != "" {
				body, rErr := os.ReadFile(baseline)
				switch {
				case rErr != nil:
					e.Out.Printf("  no baseline at %s, so nothing is compared\n", baseline)
				default:
					var prior insights.Baseline
					if json.Unmarshal(body, &prior) != nil {
						e.Out.Printf("  the baseline at %s could not be read\n", baseline)
					} else {
						opts.Baseline = &prior
					}
				}
			}

			// A person at a terminal gets the short report; everything else
			// gets the full one, byte for byte what it was.
			brief := e.Out.TTY && !e.Out.Verbose && e.Out.Format != FormatJSON

			full, err := o.RunInsights(cmd.Context(), opts)
			if err != nil {
				return err
			}

			policy := report.Configure(manifest.Policy)
			applyRecordPolicy(&full, policy)
			if save != "" {
				body, mErr := json.MarshalIndent(
					insights.BaselineOf(full), "", "  ")
				if mErr == nil {
					if wErr := os.WriteFile(save, body, 0o644); wErr != nil {
						e.Out.Printf("  could not save the baseline: %v\n", wErr)
					} else {
						e.Out.Printf("  baseline saved to %s\n", save)
					}
				}
			}

			result := showInsights(e, full, brief, opts.Baseline != nil, policy)
			// The interruption and any measured failure were already printed.
			if full.Rehearsal != nil && full.Rehearsal.Interrupted != "" {
				switch aferrors.ExitCodeOf(result) {
				case aferrors.ExitVerification, aferrors.ExitTestFailure:
					return silent(result)
				}
			}
			return result
		},
	}
	cmd.Flags().IntVar(&limit, "limit", 20, "How many queries to show")
	cmd.Flags().StringVar(&baseline, "baseline", "", "Compare with a report you saved earlier")
	cmd.Flags().StringVar(&save, "save", "", "Save this report to compare with later")
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose app copy to read (default: the current branch)")
	cmd.Flags().BoolVar(&skipRehearsal, "no-rehearsal", false,
		"Skip running the migrations. No temporary database is made")
	cmd.Flags().StringVar(&against, "against", "",
		"Commit of the previous release, overriding antifailure.yaml")
	cmd.Flags().StringVar(&runner, "runner", "", "Path to the runner's entry point")
	cmd.AddCommand(newInsightsLiveCommand(e))
	return cmd
}

// showInsights prints the run. Everybody who can read a build log can read it
// there, so a database error that can quote a row is replaced first.
func showInsights(e *Env, full insights.Full, brief, compared bool, policy ...report.Policy) error {
	full = full.Measured()
	if sharedLog(e) && full.Rehearsal.Broke() {
		r := *full.Rehearsal
		r.Error = report.SharedMigrationError(r.Error)
		full.Rehearsal = &r
	}
	if e.Out.Format != FormatJSON {
		e.Out.Section("Database insights")
		if brief {
			e.Out.Raw(briefInsights(e.Out, full))
		} else {
			e.Out.Raw(full.Explain())
		}
	}

	if e.Out.Format != FormatJSON && !compared && !brief {
		e.Out.Println(e.Out.Wrap(
			"No baseline, so query counts are not compared. Save one on main with "+
				"--save and pass it here with --baseline: a query running 412 times "+
				"means nothing without knowing it ran 4 times before.", 0))
	}
	return insightsResult(e, full, policy...)
}

// insightsResult renders the run in whichever format was asked for and
// returns the exit, which is the same exit either way.
//
// The format used to decide both. `af insights -o json` returned the moment
// the document was written, so every exit below it was unreachable and the
// command reported SUCCESS on a migration that had failed on a branch with
// production's shape. Adding `-o json` turned a break into a pass. `af ci` in
// this package already keeps these apart, writeReport rendering and ciExit
// deciding, and two commands in one tool must not disagree about whether a
// break is a break.
//
// Order matters and it is the reverse of what reads naturally. A proven break
// is reported before a blocked check, because a run that both broke and could
// not measure something is a break, and the break is the more urgent.
func insightsResult(e *Env, full insights.Full, policy ...report.Policy) error {
	full = full.Measured()
	if e.Out.Format == FormatJSON {
		if err := e.Out.JSON(full); err != nil {
			return err
		}
	}
	if r := full.Rehearsal; r != nil && r.Interrupted != "" {
		p := report.Configure(nil)
		if len(policy) > 0 {
			p = policy[0]
		}
		found, _ := gate.MigrationFindings(full, p)
		for _, f := range found {
			if f.Level == report.LevelFail && !f.NotChecked {
				if e.Out.Format != FormatJSON {
					e.Out.Println("Not ready to merge. " + f.Title)
				}
				return gateError(f)
			}
		}
	}
	if err := insightsBreaks(full); err != nil {
		return err
	}
	if e.Out.Format == FormatJSON {
		_, err := insightsSummary(full)
		return err
	}
	return printInsightsSummary(e, full)
}

// insightsBreaks is the proven breaks, and only the proven breaks.
func insightsBreaks(full insights.Full) error {
	if full.Rehearsal.Broke() {
		// A migration that fails on a branch with production's shape is one
		// that would have failed in production, so exiting zero would turn
		// the whole check into a note nobody reads.
		return aferrors.Coded(aferrors.AFDB030, "detail", coverage.Flatten(full.Rehearsal.Error))
	}
	if r := full.Rehearsal; r != nil {
		for _, c := range r.Records {
			if c.Kind == insights.RecordLoss {
				return aferrors.Coded(aferrors.AFDB031, "rule", gate.RuleRecordLoss, "detail", coverage.Flatten(c.Detail))
			}
		}
	}
	if full.Rolling.Failed() {
		// Non zero for the same reason, and only for a proven break. A
		// rolling check that could not run exits zero and says so, because a
		// blocked check and a broken change must never be the same exit code.
		return aferrors.Coded(aferrors.AFDB032, "detail", rollingDetail(full.Rolling))
	}
	return nil
}

// printInsightsSummary writes the last line, or writes nothing at all.
//
// The guard is the whole point and it is why this is a function rather than
// four lines inside RunE: an empty line from insightsSummary must produce no
// output, not a bare ok with nothing after it. That is testable here against a
// buffer and was not testable inside a cobra RunE that needs a database.
func printInsightsSummary(e *Env, full insights.Full) error {
	line, err := insightsSummary(full)
	if line != "" {
		e.Out.Status(e.Out.S(StyleGood, SymbolOK), line, "from the checks that ran")
	}
	return err
}

// insightsSummary is the last line and the exit code, decided together.
//
// They are decided together because they were decided apart, and that is the
// defect this function exists for. af insights said "the migrations were not
// rehearsed: no migration tool was recognised in this repository" in its body
// and then printed
//
//	ok  nothing to report
//
// and exited zero. Every individual sentence was honest and the last line was
// not, and the last line is the one a developer reads.
//
// Three states, three answers, and the middle one is the new one:
//
//   - a proven break exits 5 or 8 and is handled by the caller before this,
//     because a run that both broke and could not measure something is a
//     break and the break is the more urgent fact;
//   - a check that was asked for and did not run exits 7 and prints no ok,
//     because a blocked check and a passing one must not be the same exit
//     code;
//   - everything else is a pass and says so.
//
// Exit 7 rather than reusing a failure code, for the reason already written
// into the rolling check above: a blocked check and a broken change must
// never be the same exit code, or people learn to ignore the one that cries
// wolf. 7 is the code this catalog already gives to "could not verify".
//
// An empty line means print nothing, which is the case where a check found
// something and has already printed it.
func insightsSummary(full insights.Full) (string, error) {
	if full.IsBlocked() {
		full = full.Measured()
		return "", aferrors.Coded(aferrors.AFDB033, "detail",
			strings.Join(full.Blocked, "; "))
	}
	if full.Clean() && (full.Rehearsal == nil || full.Rehearsal.Tool != insights.ToolCommand) {
		return "nothing to report", nil
	}
	return "", nil
}

// rollingDetail is the one sentence the failure carries out to the exit code.
//
// The named workflow and the named object, because a code with "a workflow
// failed" in it is a code somebody has to open the log to understand, and the
// log is the part that scrolls away in CI.
func rollingDetail(r *insights.Rolling) string {
	if broken := r.Broken(); len(broken) > 0 {
		return broken[0]
	}
	return "the previous release fails against the migrated schema"
}

// Apply the same decision before rendering either format and deciding the exit.
func applyRecordPolicy(full *insights.Full, p report.Policy) {
	if full.Rehearsal == nil {
		return
	}
	if p.MigrationFailed == report.LevelIgnore {
		full.Rehearsal.Records = slices.DeleteFunc(full.Rehearsal.Records, func(c insights.RecordChange) bool {
			return c.Kind == insights.RecordLoss
		})
	}
	for i, c := range full.Rehearsal.Records {
		if c.Kind == insights.RecordLoss && p.MigrationFailed == report.LevelWarn {
			full.Rehearsal.Records[i].Kind = insights.RecordRemoval
		}
	}
}

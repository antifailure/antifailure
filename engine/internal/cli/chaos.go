package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// ChaosJSON is the machine readable result of breaking the environment.
type ChaosJSON struct {
	Held     bool                `json:"held"`
	Verified bool                `json:"verified"`
	Faults   []report.ChaosFault `json:"faults"`
	Findings []report.Finding    `json:"findings,omitempty"`
	Skipped  string              `json:"skipped,omitempty"`
}

func newChaosCommand(e *Env) *cobra.Command {
	var branch string
	cmd := &cobra.Command{
		Use:   "chaos",
		Short: "Break the app copy on purpose and check that it recovers",
		Long: strings.TrimSpace(`
Causes the failures listed under chaos in antifailure.yaml, one at a time, and
reports how the app copy recovered. Examples are killing a process, stopping or
freezing a container, and cutting a container off from the network.

The failures are real, but they only reach containers this app copy created.
The network proxy that blocks outside calls is never a target.

When a failure hits the database, writers keep saving rows during it.
Afterwards the command checks that every confirmed save is still there and that
no unknown row appeared.

Anything it could not check is reported as not checked. A failure that changed
nothing is refused. The command exits non-zero when a finding is set to fail
under policy in antifailure.yaml.
`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o, m, err := orchestratorWithManifest(e, branch)
			if err != nil {
				return err
			}
			if m.Chaos == nil || !m.Chaos.Enabled {
				if e.Out.Format == FormatJSON {
					return e.Out.JSON(ChaosJSON{
						Skipped: "this manifest declares no chaos block, or declares one that is off"})
				}
				e.Out.Println("")
				e.Out.Empty(
					"This manifest declares no faults. They are the failures a rehearsal injects "+
						"into its own environment so that a recovery can be proved rather than hoped for, "+
						"and they are described at https://antifailure.dev/docs/guides/chaos", "", "")
				return nil
			}

			// Named policy rather than gate, because engine/internal/gate is
			// the package that decides what the findings MEAN and the two
			// cannot share a name in one function.
			policy := report.Configure(m.Policy)
			sayOlderCopy(cmd.Context(), e, o, branch)
			run, err := o.RunChaos(cmd.Context(), policy)
			if err != nil {
				return err
			}
			if run == nil {
				return nil
			}

			if sharedLog(e) {
				shared := (report.Run{Chaos: &run.Report, Findings: run.Findings}).ForSharing()
				run = &env.ChaosRun{Report: *shared.Chaos, Findings: shared.Findings}
			}
			held, verified := gate.ChaosHolds(run.Findings)
			if e.Out.Format == FormatJSON {
				if err := e.Out.JSON(ChaosJSON{
					Held: held, Verified: verified, Faults: run.Report.Faults,
					Findings: run.Findings, Skipped: run.Report.Skipped,
				}); err != nil {
					return err
				}
				if !held {
					return silent(chaosFailure(run.Findings))
				}
				return nil
			}

			e.Out.Section("Breaking it on purpose")
			printChaos(e, run)
			if !held {
				return silent(chaosFailure(run.Findings))
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose app copy to break (default: the current branch)")
	return cmd
}

// printChaos renders a run for a terminal.
func printChaos(e *Env, run *env.ChaosRun) {
	if run.Report.Skipped != "" {
		e.Out.Println("")
		e.Out.Note(StyleDim, "No fault was injected: "+run.Report.Skipped)
		return
	}
	for _, f := range run.Report.Faults {
		e.Out.Println("")
		switch {
		case f.Refused:
			e.Out.Status(SymbolSkip, f.Name, f.Kind+" on "+f.Target)
			e.Out.Note(StyleDim, "Refused before it touched anything: "+f.Error)
			continue
		case f.Error != "" && f.Injected && !f.Undone:
			e.Out.Status(SymbolWarn, f.Name, f.Kind+" on "+f.Target)
			e.Out.Note(StyleDim, "Injected and not undone, so this environment is still broken: "+f.Error)
			printChaosInvariants(e, f)
			continue
		case f.Error != "":
			// A fault that WENT IN and then failed is not a fault that could
			// not be injected, and this branch used to say it was. A database
			// that does not come back after a crash arrives here, with the
			// fault applied and undone and the proof unfinished, and "could
			// not inject" sent the reader to look at a fault that had landed.
			// It is also the run where the project's own rules were never
			// asked of a recovered database, which is the most important line
			// on that screen, so the arm prints under it.
			if f.Injected {
				e.Out.Status(SymbolWarn, f.Name, f.Kind+" on "+f.Target)
				e.Out.Note(StyleDim, "Injected, and the run around it did not finish: "+f.Error)
				printChaosInvariants(e, f)
				continue
			}
			e.Out.Status(SymbolSkip, f.Name, f.Kind+" on "+f.Target)
			e.Out.Note(StyleDim, "Could not inject: "+f.Error)
			continue
		case !f.Injected:
			e.Out.Status(SymbolSkip, f.Name, "did not run")
			continue
		}
		e.Out.Status(SymbolOK, f.Name, f.Kind+" on "+f.Target)
		e.Out.Note(StyleDim, f.Evidence)
		e.Out.Note(StyleDim, "It was "+f.InPlaceSays()+".")
		rec := f.Recovery
		if rec == nil {
			printChaosInvariants(e, f)
			continue
		}
		e.Out.Printf("      crash          %s\n", crashLine(rec))
		e.Out.Printf("      replay         %s\n", replayLine(rec))
		e.Out.Printf("      commits        %d acknowledged, %d lost, %d phantom, %d in flight landed\n",
			rec.Acknowledged, rec.Lost, rec.Phantom, rec.InFlightLanded)
		e.Out.Printf("      relations      heap %d, index %d\n", rec.HeapRows, rec.IndexRows)
		e.Out.Printf("      amcheck        %s\n", e.Out.Wrap(rec.AmcheckSays(), chaosValueIndent))
		e.Out.Printf("      pages          %s\n", e.Out.Wrap(rec.PagesSay(), chaosValueIndent))
		e.Out.Printf("      unreachable    %s\n", e.Out.Wrap(rec.UnreachableSays(), chaosValueIndent))
		printChaosInvariants(e, f)
	}

	e.Out.Println("")
	for _, f := range run.Findings {
		if f.Level == report.LevelIgnore {
			continue
		}
		symbol := SymbolWarn
		if f.Level == report.LevelFail {
			symbol = SymbolFail
		}
		e.Out.Status(symbol, f.Rule, f.Title)
		e.Out.Note(StyleDim, f.Detail)
	}
	if len(run.Findings) == 0 {
		e.Out.Println("  Nothing was lost and nothing was invented.")
	}
}

// printChaosInvariants prints what this project's own rules about its own data
// said either side of the fault.
//
// Nothing at all for a manifest that declares no invariants, which is the
// common case, so a run that has nothing to say here says nothing.
//
// Both sides on one line, because the after side alone cannot be read: a rule
// that does not hold after a crash and did not hold before it is not something
// the crash did, and a line that showed only the second would put that on the
// fault. The sentences come from engine/internal/report, which is where the
// pull request comment gets them, so the terminal and the comment cannot say
// two different things about the same run.
//
// The side is NAMED BEFORE its answer, which reads worse in isolation and
// better in the case that matters. An answer can end in a reason, and the
// reason for an unasked invariant ends in the words "after the fault", so
// putting the label last produced "the database did not answer a query after
// the fault after the recovery" on the one screen this arm exists for.
func printChaosInvariants(e *Env, f report.ChaosFault) {
	for _, i := range f.Invariants {
		text := e.Out.Wrap(fmt.Sprintf("%s: before the fault %s; after the recovery %s",
			i.Name, i.BeforeSays(), i.AfterSays()), chaosValueIndent)
		lines := strings.Split(text, "\n")
		for n := range lines {
			lines[n] = oneLineOnly(lines[n])
		}
		e.Out.Printf("      invariant      %s\n", strings.Join(lines, "\n"))
	}
}

// crashLine says whether the database crashed.
func crashLine(rec *report.ChaosRecovery) string {
	if !rec.Crashed {
		return "no process was killed by a signal"
	}
	return fmt.Sprintf("a server process was killed by signal %d", rec.Signal)
}

// replayLine says how far replay reached.
func replayLine(rec *report.ChaosRecovery) string {
	if !rec.Replayed {
		return "the log records no replay"
	}
	return rec.RedoStart + " to " + rec.RedoEnd
}

// chaosValueIndent is the column the values in a fault's block start at, so a
// value long enough to wrap continues under itself rather than under the label.
const chaosValueIndent = len("      pages          ")

// chaosFailure is the error a failing run exits with.
//
// The catalog code rather than a bare exit, because a script that branches on
// the code has to be able to tell a lost commit from a fault that would not go
// in, and those are two codes with two exits.
func chaosFailure(findings []report.Finding) error {
	for _, f := range findings {
		if f.Level != report.LevelFail {
			continue
		}
		return gateError(f)
	}
	return nil
}

// chaosPrefix is what every rule this feature raises starts with, the way
// every dynamic security rule starts with security.
const chaosPrefix = "chaos."

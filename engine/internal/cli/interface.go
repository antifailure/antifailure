package cli

import (
	"fmt"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
)

// maxInterfaceWarnings is how many smaller findings are printed in full. The
// ones that fail the run are always all printed.
const maxInterfaceWarnings = 5

// printInterface writes what the inspection of the interface found: what stops
// the merge, each with how to see it, then the rest in brief.
func printInterface(e *Env, rep *env.TestReport) {
	if rep.UI == nil {
		return
	}
	e.Out.Section("Interface")
	warned := 0
	for _, level := range []report.Level{report.LevelFail, report.LevelWarn} {
		for _, f := range rep.UIFindings {
			// printFindings lists every older problem, even when no task came back.
			if f.Level != level || f.Older {
				continue
			}
			symbol := e.Out.S(StyleBad, SymbolFail)
			if f.NotChecked {
				symbol = e.Out.S(StyleWarn, SymbolWarn)
			}
			if level == report.LevelWarn {
				if warned++; warned > maxInterfaceWarnings {
					continue
				}
				symbol = e.Out.S(StyleWarn, SymbolWarn)
			}
			e.Out.Printf("  %s %s\n", symbol, f.Title)
			e.Out.Printf("      %s\n", e.Out.Wrap(f.Detail, 6))
			e.Out.Printf("      %s\n", e.Out.S(StyleDim, e.Out.Wrap(f.Fix, 6)))
		}
	}
	if more := warned - maxInterfaceWarnings; more > 0 {
		e.Out.Printf("  %s %s\n", e.Out.S(StyleDim, SymbolSkip), fmt.Sprintf("%s. af test -o json lists them", plural(more, "smaller finding more", "smaller findings more")))
	}
	e.Out.Printf("  %s\n", e.Out.Wrap(uiinspect.Summary(rep.UI, nil), 2))
	if missing := rep.UI.NotChecked(); len(missing) > 0 {
		e.Out.Printf("  %s\n", e.Out.S(StyleDim, e.Out.Wrap(fmt.Sprintf("Not checked: %s The first: %s", plural(len(missing), "thing.", "things."), missing[0]), 2)))
	}
}

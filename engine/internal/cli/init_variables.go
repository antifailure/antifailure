package cli

import (
	"fmt"

	"github.com/antifailure/antifailure/engine/internal/detect"
)

// envUnsetRowsShown bounds the rows of "left unset" in the Variables table. A
// repository with forty third party names is common, and each of them is the
// same sentence; the first few show the pattern and the JSON report has all.
const envUnsetRowsShown = 12

// renderEnvDecisions prints what the draft did with each variable the code reads,
// so that a reader sees every value af init set on their behalf and every one it
// deliberately left for them, with the reason.
//
// A variable whose purpose is unknown is not a row: the table is for decisions a
// reader can act on, and a long list of "nothing says what this is" is noise. Those
// are counted in one sentence after the table. The JSON report has every decision.
func renderEnvDecisions(env *Env, decisions []detect.EnvDecision) {
	var rows [][]string
	unknown, unset, hidden := 0, 0, 0
	for _, d := range decisions {
		switch d.Class {
		case detect.EnvClassUnknown:
			unknown++
			continue
		case detect.EnvClassUnset:
			unset++
			if unset > envUnsetRowsShown {
				hidden++
				continue
			}
		}
		rows = append(rows, []string{d.Name, envClassWords(d.Class), d.Why})
	}
	if len(rows) == 0 && unknown == 0 {
		return
	}
	env.Out.Section("Variables")
	if len(rows) > 0 {
		env.Out.Table([]Column{Col("NAME"), Col("WHAT"), Prose("WHY")}, rows)
	}
	if hidden > 0 {
		env.Out.Note(StyleDim, fmt.Sprintf("and %d more", hidden))
	}
	if unknown > 0 {
		env.Out.Note(StyleDim, fmt.Sprintf("%d other variables the code reads were left unset because nothing says what they are.", unknown))
	}
}

// envClassWords says in plain words what a class means to the person reading the
// summary, which is not the same as what the class is called in the report.
func envClassWords(class string) string {
	switch class {
	case detect.EnvClassProvided:
		return "supplied by the environment"
	case detect.EnvClassGenerated:
		return "random secret, made for you"
	case detect.EnvClassDerived:
		return "made by the environment"
	case detect.EnvClassSandbox:
		return "test mode key"
	case detect.EnvClassValue:
		return "set by af init"
	case detect.EnvClassUnset, detect.EnvClassUnknown:
		return "left unset"
	}
	return class
}

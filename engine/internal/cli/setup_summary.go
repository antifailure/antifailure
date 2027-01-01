package cli

import (
	"fmt"
	"sort"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// setupSummary is the three blocks of the screen a run ends on. The same
// strings are the JSON summary, so a script and a person read one list.
type setupSummary struct {
	Works      []string
	Assumed    []string
	NotCovered []string
}

// unsetNamesShown bounds the variable names listed on the screen. The JSON
// report of af init has all of them.
const unsetNamesShown = 8

// summary builds the screen from what the run observed and decided. It reads
// the manifest as it is now, so a run that edited it is described correctly.
func (r *setupRun) summary() setupSummary {
	s := setupSummary{Works: []string{}, Assumed: []string{}, NotCovered: []string{}}
	m := r.loadManifest()
	r.summaryWorks(m, &s)
	r.summaryAssumed(m, &s)
	r.summaryNotCovered(m, &s)
	return s
}

func (r *setupRun) summaryWorks(m *schema.Manifest, s *setupSummary) {
	switch {
	case r.upInfo != nil:
		line := fmt.Sprintf("The app copy %s is up, %s", r.upInfo.EnvID, plural(r.upInfo.Services, "service", "services"))
		if r.upInfo.URL != "" {
			line += ", reachable at " + r.upInfo.URL
		}
		s.Works = append(s.Works, line)
	case !r.downed && r.alreadyUp != "":
		s.Works = append(s.Works, "The app copy is up: "+r.alreadyUp)
	}
	if m != nil && len(m.Personas) > 0 && (m.HasPostgres() || !noPersonaSignsIn(m.Personas)) {
		names := make([]string, 0, len(m.Personas))
		for _, p := range m.Personas {
			names = append(names, p.Name)
		}
		s.Works = append(s.Works, fmt.Sprintf("%s to sign in as: %s", plural(len(names), "test user", "test users"), strings.Join(names, ", ")))
	}
	switch {
	case r.goldenInfo != nil:
		s.Works = append(s.Works, fmt.Sprintf("The database copy %s, made in this run: %d rows across %d tables",
			r.goldenInfo.Version, r.goldenInfo.Rows, r.goldenInfo.Tables))
	case r.copyHere != nil:
		s.Works = append(s.Works, "The database copy: "+copyMade(r.copyHere))
	case m.HasPostgres() && r.stage("a golden").state == StageDone:
		s.Works = append(s.Works, "The database copy: "+r.stage("a golden").detail)
	}
	if r.report != nil {
		if passed := verdictNames(r.report, "pass"); len(passed) > 0 {
			s.Works = append(s.Works, fmt.Sprintf("%s passed: %s", plural(len(passed), "task", "tasks"), strings.Join(passed, ", ")))
		}
	}
}

func (r *setupRun) summaryAssumed(m *schema.Manifest, s *setupSummary) {
	if r.initOut != nil {
		for _, id := range SortedKeys(r.initOut.Assumed) {
			s.Assumed = append(s.Assumed, id+": "+r.initOut.Assumed[id])
		}
		s.Assumed = append(s.Assumed, r.initOut.Report.DeploymentNotes...)
		if r.initOut.Res != nil {
			for _, line := range imageSources(r.initOut.Res) {
				s.Assumed = append(s.Assumed, line.text)
			}
		}
	}
	if m.HasPostgres() && m.Database != nil {
		switch {
		case r.copyHere != nil:
			s.Assumed = append(s.Assumed, m.Database.SourceURLEnv+" has no value here, so app copies use the masked copy that was already here. The next refresh needs it")
		case m.Database.Seed != "":
			s.Assumed = append(s.Assumed, "database.seed fills the database copy with test data, with no copy of production")
		case m.Database.SourceURLEnv == "":
			s.Assumed = append(s.Assumed, "database.source = no: app copies start from the schema alone, with no copy of production. "+
				"For rows, set database.seed to a command that creates and fills the tables")
		}
	}
	if r.maskWritten != nil && len(r.maskWritten.Automatic) > 0 {
		s.Assumed = append(s.Assumed, fmt.Sprintf("%s chosen for you by the masking planner. af mask plan shows each one and af mask decide changes one",
			plural(len(r.maskWritten.Automatic), "column", "columns")))
	}
	if len(r.generated) > 0 {
		s.Assumed = append(s.Assumed, fmt.Sprintf("%s made for you, random and never printed: %s",
			plural(len(r.generated), "variable", "variables"), strings.Join(r.generated, ", ")))
	}
	if m != nil {
		blocked := 0
		for _, rule := range m.Egress.Rules {
			if rule.Mode == schema.ModeBlock {
				blocked++
			}
		}
		s.Assumed = append(s.Assumed, fmt.Sprintf("%s written for the network, %d of them block",
			plural(len(m.Egress.Rules), "outside call rule", "outside call rules"), blocked))
	}
}

func (r *setupRun) summaryNotCovered(m *schema.Manifest, s *setupSummary) {
	if r.upInfo != nil {
		s.NotCovered = append(s.NotCovered, r.upInfo.Untested...)
	}
	if r.initOut != nil {
		var unset []string
		for _, d := range r.initOut.Report.Env {
			if d.Class == detect.EnvClassUnset || d.Class == detect.EnvClassUnknown {
				unset = append(unset, d.Name)
			}
		}
		if len(unset) > 0 {
			shown := unset
			if len(shown) > unsetNamesShown {
				shown = shown[:unsetNamesShown]
			}
			line := fmt.Sprintf("%d variables the code reads were left unset: %s", len(unset), strings.Join(shown, ", "))
			if len(unset) > len(shown) {
				line += ", and more"
			}
			s.NotCovered = append(s.NotCovered, line)
		}
	}
	if m != nil {
		s.NotCovered = append(s.NotCovered, thirdPartyLines(m.Egress.Rules)...)
	}
	if r.report != nil {
		if open := verdictNames(r.report, "blocked", "unverified"); len(open) > 0 {
			s.NotCovered = append(s.NotCovered, fmt.Sprintf(
				"%s got no result: %s. An expectation written as a sentence cannot be checked without a model key. Set one with af model set anthropic, or quote the text the page should show",
				plural(len(open), "task", "tasks"), strings.Join(open, ", ")))
		}
	}
	if len(r.kept) > 0 {
		s.NotCovered = append(s.NotCovered, fmt.Sprintf("%s kept as they are by a decision of yours: %s",
			plural(len(r.kept), "column", "columns"), strings.Join(r.kept, ", ")))
	}
	s.NotCovered = append(s.NotCovered,
		"Anything antifailure.yaml does not list, such as background workers, was not started or tested by this run.")
}

// thirdPartyLines says which outside hosts the environment does not reach
// directly, grouped by what happens to them.
func thirdPartyLines(rules []schema.EgressRule) []string {
	byMode := map[string][]string{}
	for _, rule := range rules {
		mode := string(rule.Mode)
		if rule.Mode == schema.ModeAllow || mode == "" {
			continue
		}
		byMode[mode] = append(byMode[mode], rule.Host)
	}
	modes := make([]string, 0, len(byMode))
	for mode := range byMode {
		modes = append(modes, mode)
	}
	sort.Strings(modes)
	var out []string
	for _, mode := range modes {
		out = append(out, fmt.Sprintf("Third party hosts with the %s rule, not reached directly: %s", mode, strings.Join(byMode[mode], ", ")))
	}
	return out
}

// verdictNames lists the workflows with one of the verdicts, in the order the
// run reported them.
func verdictNames(report *env.TestReport, verdicts ...string) []string {
	var out []string
	for _, res := range report.Results {
		for _, v := range verdicts {
			if res.Outcome.Verdict == v {
				out = append(out, res.Workflow)
				break
			}
		}
	}
	return out
}

// setupPlanRow is one step as a plan describes it.
type setupPlanRow struct {
	name     string
	observed string
	state    string
	would    string
}

// planRows reads the rungs the plan may observe and says what a run would do at
// each step. It calls nothing but the probe, which the caller already did.
func planRows(stages []stage) []setupPlanRow {
	at := func(name string) stage {
		for _, s := range stages {
			if s.name == name {
				return s
			}
		}
		return stage{name: name, state: StageUnchecked, detail: "not checked here"}
	}
	fromStage := func(name, stageName, would string) setupPlanRow {
		s := at(stageName)
		state := stepNeeds
		if s.state == StageDone || s.state == StageWarn {
			state = stepDone
		}
		return setupPlanRow{name: name, observed: s.detail, state: state, would: would}
	}
	unobserved := func(name, would string) setupPlanRow {
		return setupPlanRow{name: name, observed: "not checked until it runs", state: stepNeeds, would: would}
	}
	return []setupPlanRow{
		fromStage(stepNameMachine, "Docker", "stop here if Docker is not reachable. Setup never installs it"),
		fromStage(stepNameRunner, "the agent runner", "install the runner when it is not there"),
		fromStage(stepNameManifest, "a manifest", "draft antifailure.yaml from the repository when there is none"),
		fromStage(stepNameDatabase, "the database source", "ask whether to copy production, and which variable holds its connection string, or which command makes test data"),
		unobserved(stepNameValues, "make the values it can make, and ask once for the rest"),
		fromStage(stepNameMasking, "masking rules", "write masking.yaml when absent, then ask about each undecided column"),
		fromStage(stepNameGolden, "a golden", "make a new database copy unless a verified one exists"),
		fromStage(stepNameEnvironment, "an environment", "start the app copy unless it is running"),
		unobserved(stepNameWorkflows, "run every task, unless --skip-test"),
	}
}

// renderSetupPlan prints the steps and what was observed. It writes nothing,
// runs nothing and exits 0.
func renderSetupPlan(e *Env, stages []stage, opts setupOptions) error {
	rows := planRows(stages)
	if e.Out.Format == FormatJSON {
		doc := setupDoc{Steps: []setupStepJSON{}, Needs: []string{}, Exit: 0,
			Summary: setupSummaryJSON{Works: []string{}, Assumed: []string{}, NotCovered: []string{}}}
		for _, row := range rows {
			doc.Steps = append(doc.Steps, setupStepJSON{Name: row.name, State: row.state, Detail: row.observed + "; would " + row.would})
		}
		return e.Out.JSON(doc)
	}
	e.Out.Section("Setup would run these steps, in order")
	for _, row := range rows {
		symbol := SymbolOK
		if row.state == stepNeeds {
			symbol = SymbolPending
		}
		e.Out.Status(symbol, row.name, row.observed+"; would "+row.would)
	}
	e.Out.Println("")
	e.Out.Hint("Nothing was run or written. Run the steps with", "af setup")
	return nil
}

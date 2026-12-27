package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/explore"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// ExploreJSON is the machine readable result of an exploratory run.
type ExploreJSON struct {
	Headline     string                `json:"headline"`
	Explorations []explore.Exploration `json:"explorations"`
	Findings     []explore.Finding     `json:"findings"`
	Blocked      int                   `json:"blocked"`
	Notes        []string              `json:"notes,omitempty"`
}

func exploreJSON(r *explore.Report) ExploreJSON {
	return ExploreJSON{
		Headline: r.Headline(), Explorations: r.Explorations, Findings: r.Findings(), Blocked: r.Blocked(), Notes: r.Notes,
	}
}

// exploreFlags is what the command line adds to the manifest's goal.
//
// Kept as a struct rather than five locals so that a test can parse a flag
// set into it and read the options it produces without building an
// orchestrator, which needs a manifest, a state directory and a branch.
type exploreFlags struct {
	persona, start, viewport, budget, focus string
}

// options turns the flags into the orchestrator's options.
//
// The viewport and the budget are parsed here, before the orchestrator exists,
// so that a typo in either is answered before the manifest is read. The
// persona is checked later, by the orchestrator, because only it knows which
// personas the manifest declares. Both refusals are the same coded errors the
// orchestrator would return, so a caller sees one vocabulary wherever the
// mistake was caught.
func (f exploreFlags) options() (explore.Steering, error) {
	steer := explore.Steering{
		Persona: f.persona, StartPath: f.start, Viewport: f.viewport,
		Budget: f.budget, Focus: f.focus,
	}
	if _, err := explore.ParseStartPath(steer.StartPath); err != nil {
		return steer, err
	}
	if _, err := explore.ParseViewport(steer.Viewport); err != nil {
		return steer, err
	}
	if _, err := explore.ParseBudget(steer.Budget); err != nil {
		return steer, err
	}
	return steer, nil
}

func newExploreCommand(e *Env) *cobra.Command {
	var branch, runner, seed string
	var only []string
	var headed, emit bool
	var steer exploreFlags
	cmd := &cobra.Command{
		Use:   "explore",
		Short: "Send an AI agent to use your app and note what is confusing",
		Long: strings.TrimSpace(`
You give a goal, such as "upgrade to a paid plan", with no steps. An agent works
toward it in a real browser and writes down each place your app made that hard.
Goals are listed under explore in antifailure.yaml.

Findings are notes and never fail the command. A run that could not start is
reported as blocked. Each finding comes with the command that repeats it, because
the same seed makes the same choices.

Flags change the goal for one run and write nothing. --viewport takes phone
(390x844 with touch), tablet (768x1024), desktop (1440x900), or a size such as
1024x600, from 320 to 3840 a side. --budget takes a number of steps such as 8, or
a time such as 5m. --persona takes a test user from antifailure.yaml.
`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			steering, err := steer.options()
			if err != nil {
				return err
			}
			o, err := orchestrator(e, branch, false)
			if err != nil {
				return err
			}
			sayOlderCopy(cmd.Context(), e, o, branch)
			e.Out.Section("Exploring")
			report, err := o.Explore(cmd.Context(), env.ExploreOptions{
				Only: only, Seed: seed, Headed: headed, RunnerPath: runner, Steer: steering,
			})
			if err != nil {
				return err
			}

			if emit {
				return emitWorkflows(e, o, report)
			}

			if e.Out.Format == FormatJSON {
				return e.Out.JSON(exploreJSON(report))
			}

			printExplorations(e, report)
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&only, "only", nil, "Explore only these goals, by name")
	cmd.Flags().StringVar(&seed, "seed", "",
		"Repeat a run with this seed, overriding the one in antifailure.yaml")
	cmd.Flags().BoolVar(&headed, "headed", false, "Show the browser window")
	cmd.Flags().BoolVar(&emit, "emit-workflow", false,
		"Print a task that repeats what was explored, in place of the report")
	cmd.Flags().StringVar(&runner, "runner", "", "Path to the runner's entry point")
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose app copy to use (default: the current branch)")
	cmd.Flags().StringVar(&steer.persona, "persona", "",
		"Explore as this test user from antifailure.yaml")
	cmd.Flags().StringVar(&steer.start, "start", "",
		"Start at this path, such as /settings/billing")
	cmd.Flags().StringVar(&steer.viewport, "viewport", "",
		"Window size: phone (390x844, mobile), tablet (768x1024), desktop (1440x900), or WIDTHxHEIGHT")
	cmd.Flags().StringVar(&steer.budget, "budget", "",
		"The most this run may use: a number of steps such as 8, or a time such as 5m")
	cmd.Flags().StringVar(&steer.focus, "focus", "",
		"A sentence about what to look at. Its words decide which controls the agent tries first")
	return cmd
}

// printExplorations writes what each goal found.
//
// The findings are printed under the exploration that produced them rather
// than collected into one list, because the first thing somebody asks about a
// finding is which run saw it and what it was trying to do at the time.
func printExplorations(e *Env, report *explore.Report) {
	e.Out.Println("")
	for _, n := range report.Notes {
		e.Out.Printf("  %s %s\n", e.Out.S(StyleWarn, SymbolWarn), e.Out.Wrap(n, 4))
	}
	for _, x := range report.Explorations {
		symbol, style := verdictStyle(e, x.Outcome.Verdict)
		e.Out.Status(symbol, x.Name, style)
		// Who, where from, and in what window, before what happened. A finding
		// on a phone is a different finding from the same one on a desktop,
		// and the reader has to know which this was before reading it. A
		// runner that predates the fields reports neither, and a line saying
		// "signed out" about a run that signed in would be false.
		if x.StartPath != "" || x.Viewport.Width > 0 {
			e.Out.Printf("      %s\n", e.Out.S(StyleDim, x.Setting()))
		}
		e.Out.Printf("      %s\n", e.Out.Wrap(x.Outcome.Detail, 6))

		for _, f := range (explore.Report{Explorations: []explore.Exploration{x}}).Findings() {
			where := f.URL
			if f.Control != "" {
				where = fmt.Sprintf("%q on %s", f.Control, f.URL)
			}
			e.Out.Printf("      %s %s at step %d, %s\n",
				e.Out.S(StyleWarn, SymbolWarn),
				e.Out.S(StyleAccent, f.Kind.Title()), f.Step,
				e.Out.S(StyleDim, where))
			e.Out.Printf("        %s\n", e.Out.Wrap(f.Detail, 8))
			e.Out.Printf("        %s\n", e.Out.S(StyleDim, e.Out.Wrap(f.Fix, 8)))
		}

		// What was not explored, before the evidence. A corner nobody looked
		// at has to read as unexplored rather than as clean, and putting it
		// after the trace would leave it below where people stop reading.
		for _, m := range x.Missing {
			e.Out.Printf("      %s %s\n", e.Out.S(StyleDim, "not explored"), e.Out.Wrap(m, 6))
		}
		if x.Evidence.Trace != "" {
			e.Out.Printf("      %s %s\n",
				e.Out.S(StyleDim, "trace"), e.Out.S(StyleDim, x.Evidence.Trace))
		}
		// The detail is printed above, so a closing Got: that only repeats it
		// is left out here, as af test leaves it out.
		for _, line := range withoutRepeatedGot(x.Outcome.Reproduction, x.Outcome.Detail) {
			e.Out.Printf("      %s\n", e.Out.S(StyleDim, line))
		}
	}

	e.Out.Println("")
	e.Out.Println("  " + e.Out.Wrap(report.Headline(), 2))
	if report.Blocked() > 0 {
		e.Out.Println(e.Out.Wrap(
			"  Blocked means the runner or the app copy could not carry the exploration "+
				"through, so nothing was explored rather than nothing being found.", 2))
	}
}

// emitWorkflows prints the manifest block that replays what was explored.
//
// This is the point of the whole feature. A report is read once; a workflow
// runs on every pull request, so a discovery that stays a report is a
// discovery that stops mattering the week after somebody read it.
func emitWorkflows(e *Env, o *env.Orchestrator, report *explore.Report) error {
	var workflows []schema.Workflow
	var notes []string
	for _, x := range report.Explorations {
		if x.Outcome.Verdict == "blocked" {
			// Nothing was explored, so there is no path to compile. Emitting
			// an empty workflow would look like a result.
			continue
		}
		// The persona the runner signed in as, when it said. A steered run
		// explored as somebody the manifest's goal did not name, and a
		// compiled workflow naming the goal's persona would run as the wrong
		// person. The manifest is the fallback for a runner that predates the
		// field.
		persona := x.Persona
		if persona == "" {
			persona = personaFor(o, x)
		}
		w, n := explore.Compile(x, persona)
		workflows = append(workflows, w)
		notes = append(notes, n...)
	}
	if len(workflows) == 0 {
		return aferrors.Coded(aferrors.AFAGT020,
			"detail", "no exploration got far enough to turn into a task")
	}

	body, err := yaml.Marshal(struct {
		Workflows []schema.Workflow `yaml:"workflows"`
	}{Workflows: workflows})
	if err != nil {
		return err
	}
	e.Out.Println("")
	e.Out.Raw(string(body))
	e.Out.Println("")
	// On the terminal rather than as comments inside the block, because a
	// comment pasted into somebody's manifest stays there forever.
	for _, n := range notes {
		e.Out.Printf("  %s %s\n", e.Out.S(StyleDim, "note"), e.Out.Wrap(n, 7))
	}
	return nil
}

// personaFor finds which persona a goal declares, for the compiled block when
// the runner did not say which persona it signed in as.
func personaFor(o *env.Orchestrator, x explore.Exploration) string {
	for _, g := range o.Goals() {
		if g.Name == x.Name {
			return g.Persona
		}
	}
	return ""
}

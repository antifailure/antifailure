package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
)

// A platform cron is an HTTP route the host calls on a schedule with a secret
// header. Nothing in an environment calls it, so a pipeline that runs on
// schedules was never exercised: every test passed over a part of the product
// that had not run once. af cron fires one on demand, with the header the
// platform would send, and says what the route answered.

// CronListJSON is the machine readable list of scheduled routes.
type CronListJSON struct {
	Crons []env.CronJob `json:"crons"`
}

func newCronCommand(e *Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "cron",
		Short: "Fire the scheduled routes the platform would call",
		Long: strings.TrimSpace(`
A scheduled route is an HTTP path the hosting platform calls on a schedule, such
as the crons in vercel.json. An environment has no clock to call it, so af cron
fires one now, with the bearer header the platform sends. The secret is made for
the environment and is never the value production holds.`),
	}
	cmd.AddCommand(newCronListCommand(e), newCronRunCommand(e))
	return cmd
}

func newCronListCommand(e *Env) *cobra.Command {
	var branch string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the scheduled routes and what each calls",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			o, _, err := orchestratorWithManifest(e, branch)
			if err != nil {
				return err
			}
			jobs := o.Crons()
			if e.Out.Format == FormatJSON {
				return e.Out.JSON(CronListJSON{Crons: jobs})
			}
			if len(jobs) == 0 {
				e.Out.Println("The manifest declares no scheduled routes.")
				return nil
			}
			rows := make([][]string, 0, len(jobs))
			for _, j := range jobs {
				calls := "runs a command"
				if j.Path != "" {
					calls = j.Method + " " + j.Path
				}
				if j.Service != "" {
					calls += " on " + j.Service
				}
				state := "can be fired"
				if !j.Fireable() {
					state = "cannot be fired: " + j.Reason
				}
				rows = append(rows, []string{j.Name, j.Schedule, calls, state})
			}
			e.Out.Table([]Column{Col("NAME"), Col("SCHEDULE"), Col("CALLS"), Flex("STATE")}, rows)
			return nil
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Branch to read, defaulting to the checked out one")
	return cmd
}

func newCronRunCommand(e *Env) *cobra.Command {
	var branch, expectBody string
	var expectStatus int
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "run <name>",
		Short: "Fire one scheduled route now",
		Long: strings.TrimSpace(`
Calls the route on the web service it belongs to, with the method and the
bearer header the platform sends. The answer is printed as it came back. With no
flags a 2xx is a pass and anything else exits with the response shown, so a
route that rejects the secret fails here the way it would fail in production.
--expect-status asserts one exact status, and --expect-body asserts that the
start of the response contains a string.`),
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			o, _, err := orchestratorWithManifest(e, branch)
			if err != nil {
				return err
			}
			run, err := o.FireCron(cmd.Context(), args[0], timeout)
			if err != nil {
				return err
			}
			recordCronFire(e, args[0])
			failure := env.JudgeCronRun(run, expectStatus, expectBody)

			if e.Out.Format == FormatJSON {
				if err := e.Out.JSON(run); err != nil {
					return err
				}
			} else {
				symbol, style := SymbolOK, StyleGood
				if failure != "" {
					symbol, style = SymbolFail, StyleBad
				}
				e.Out.Status(e.Out.S(style, symbol), run.Job.Name,
					fmt.Sprintf("%d from %s %s in %s", run.Status, run.Job.Method, run.URL, run.Duration))
				if run.Body != "" && (failure != "" || run.Status >= 300) {
					for _, line := range lastLines(run.Body, 8) {
						e.Out.Printf("      %s\n", e.Out.S(StyleDim, line))
					}
				}
			}
			if failure != "" {
				return aferrors.Coded(aferrors.AFRUN055, "service", run.Job.Name, "detail", failure)
			}
			return nil
		},
	}
	cmd.Flags().StringVar(&branch, "branch", "", "Branch to fire in, defaulting to the checked out one")
	cmd.Flags().IntVar(&expectStatus, "expect-status", 0, "Assert this exact status instead of any 2xx")
	cmd.Flags().DurationVar(&timeout, "timeout", 0,
		"How long to wait for the route to answer, defaulting to the cron's health_timeout, or 5 minutes")
	cmd.Flags().StringVar(&expectBody, "expect-body", "", "Assert that the start of the response contains this text")
	return cmd
}

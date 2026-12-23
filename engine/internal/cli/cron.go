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
		Short: "Call the routes your hosting platform runs on a schedule",
		Long: strings.TrimSpace(`
A scheduled route is a URL your hosting platform calls on a timer, such as the
crons in vercel.json. Nothing calls them on a timer in an environment, so use
these commands to call one yourself.

The call carries the bearer header your platform would send. The secret in it
is made for the environment. It is never your production secret.`),
	}
	cmd.AddCommand(newCronListCommand(e), newCronRunCommand(e))
	return cmd
}

func newCronListCommand(e *Env) *cobra.Command {
	var branch string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the scheduled routes and what each one calls",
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
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch to use (default: the current branch)")
	return cmd
}

func newCronRunCommand(e *Env) *cobra.Command {
	var branch, expectBody string
	var expectStatus int
	var timeout time.Duration
	cmd := &cobra.Command{
		Use:   "run <name>",
		Short: "Call one scheduled route now",
		Long: strings.TrimSpace(`
Calls the route on its web service, with the method and bearer header your
platform sends, and prints the response status.

Any 2xx response passes. Use --expect-status to require one exact status, and
--expect-body to require some text near the start of the response. Anything else
prints the end of the response and exits 8.`),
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
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose environment to call (default: the current branch)")
	cmd.Flags().IntVar(&expectStatus, "expect-status", 0, "Require this exact status. Without it, any 2xx passes")
	cmd.Flags().DurationVar(&timeout, "timeout", 0,
		"How long to wait for a response (default: the route's health_timeout, or 5 minutes)")
	cmd.Flags().StringVar(&expectBody, "expect-body", "", "Require this text near the start of the response")
	return cmd
}

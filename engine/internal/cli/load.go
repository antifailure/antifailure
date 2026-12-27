package cli

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/load"
)

// LoadJSON is the machine readable result of a load run.
type LoadJSON struct {
	Source     string             `json:"source,omitempty"`
	TargetRate float64            `json:"target_rate,omitempty"`
	Sent       int                `json:"sent"`
	Rate       float64            `json:"rate"`
	Duration   string             `json:"duration"`
	ErrorRate  float64            `json:"error_rate"`
	Overall    load.Latency       `json:"overall"`
	Routes     []load.RouteResult `json:"routes"`
	Errors     map[string]int     `json:"errors,omitempty"`
	Refused    []string           `json:"refused_as_unsafe,omitempty"`
	Breaches   []load.Breach      `json:"breaches,omitempty"`
	// Baselines says where the per route p95 comparisons came from when they
	// did not come from the traffic source itself, and says so when there are
	// none. A run whose every route arrives without a baseline prints no
	// breach, which reads exactly like a run that compared and found nothing
	// wrong.
	Baselines string `json:"baselines,omitempty"`
	// InertP95 says a p95_increase threshold was in force and no route
	// carried a baseline for it to be measured against, so it was listed and
	// evaluated nothing. A consumer that reported breaches as the whole
	// verdict would otherwise read that run as a clean p95.
	InertP95 bool `json:"inert_p95_increase,omitempty"`
	// Exercised is every distinct route that was sent. Read beside Source, it
	// says whether a default run checked more than the root.
	Exercised []string `json:"exercised,omitempty"`
	// Unsent is a route a covering run never reached, which only a cancelled
	// smoke can leave.
	Unsent []string `json:"unsent,omitempty"`
}

func newLoadCommand(e *Env) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "load",
		Short: "Send production-like traffic to the environment",
		Long: strings.TrimSpace(`
Sends a mix of requests in the proportions your production traffic has, so you
can see which routes slow down or fail.

A route from your traffic data is only sent when load.safe_routes in
antifailure.yaml lists it. Leave out routes that charge a card or send email.

Exits 8 when a limit you set is exceeded. Exits 3 when you set a p95 limit and
there was no production number to compare with.`),
	}
	cmd.AddCommand(newLoadRunCommand(e, false))
	cmd.AddCommand(newLoadRunCommand(e, true))
	cmd.AddCommand(newLoadScenarioCommand(e))
	cmd.AddCommand(newLoadSQLCommand(e))
	cmd.AddCommand(newLoadCompareCommand(e))
	return cmd
}

func newLoadRunCommand(e *Env, smoke bool) *cobra.Command {
	use, short, long := "run", "Send production-like traffic for a minute", ""
	defaultDuration := 60 * time.Second
	defaultScale := 1.0
	if smoke {
		use, short = "smoke", "Send a short burst of requests to check that every route answers"
		long = "Sends each route in load.safe_routes at least once, even when the burst is short."
		defaultDuration = 10 * time.Second
		defaultScale = 0.1
	}

	var branch string
	var duration time.Duration
	var scale float64
	var seed int64
	cmd := &cobra.Command{
		Use:   use,
		Short: short,
		Long:  long,
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// Load is sent AT an environment rather than creating one, so this
			// is defence in depth rather than the gate that matters. It is
			// here because an environment left up from before the policy
			// existed, or from a run on the base branch, is still an
			// environment a fork's pull request can point traffic at.
			if fork := forkGate(e); fork.Refused {
				return refuseFork(fork)
			}
			o, err := orchestrator(e, branch, false)
			if err != nil {
				return err
			}
			sayOlderCopy(cmd.Context(), e, o, branch)
			e.Out.Section("Generating load")

			opts := loadRate(cmd, duration, scale, defaultDuration, defaultScale, smoke)
			opts.Seed = seed
			// A smoke promises that every declared route was answered once, so it
			// covers the shape rather than sampling it.
			opts.Cover = smoke
			opts.Progress = func(p load.Progress) {
				e.Out.Printf("  %s  %d sent, %d errors, p95 %.0fms, %d in flight\n",
					p.Elapsed, p.Sent, p.Errors, p.P95Ms, p.Inflight)
			}
			res, refused, err := o.Load(cmd.Context(), opts)
			if err != nil {
				return err
			}

			p95Increase, errorRate := o.Thresholds()
			breaches := res.Breaches(p95Increase, errorRate)
			// A threshold that was in force and measured nothing. It is not a
			// breach, because nothing was exceeded; it is the absence of the
			// check the manifest asked for, which is why it is reported
			// separately and why it still exits non-zero.
			inert := res.InertP95(p95Increase)
			verdict := loadExit(res, breaches, p95Increase)

			if e.Out.Format == FormatJSON {
				doc := LoadJSON{
					Source: res.Source, TargetRate: res.TargetRate,
					Sent: res.Sent, Rate: res.Rate,
					Duration:  res.Duration.Round(time.Millisecond).String(),
					ErrorRate: res.ErrorRate, Overall: res.Overall,
					Routes: res.Routes, Errors: res.Errors, Breaches: breaches,
					InertP95: inert, Baselines: res.Baselines,
					Exercised: res.Exercised, Unsent: res.Unsent,
				}
				for _, r := range refused {
					doc.Refused = append(doc.Refused, r.String())
				}
				if err := e.Out.JSON(doc); err != nil {
					return err
				}
				if verdict != nil {
					return silent(verdict)
				}
				return nil
			}

			e.Out.Println("")
			if res.Source != "" {
				// Where the mix came from, and what rate it asked for against
				// what it got. A run that says nothing about its source
				// invites a default shape to be read as production's.
				e.Out.Printf("  Shape from %s, %.1f requests a second asked for.\n",
					res.Source, res.TargetRate)
			}
			if res.Baselines != "" {
				// Where the p95 comparison came from, or that there is none.
				// A threshold with nothing behind it prints no breach and
				// reads exactly like one that found no regression.
				e.Out.Printf("  %s.\n", e.Out.Wrap(res.Baselines, 2))
			}
			e.Out.Println(loadSummaryLine(res))
			printLoadSourceNotes(e.Out, res)
			e.Out.Printf("  Overall p50 %.0fms, p95 %.0fms, p99 %.0fms.\n\n",
				res.Overall.P50Ms, res.Overall.P95Ms, res.Overall.P99Ms)

			rows := make([][]string, 0, len(res.Routes))
			for _, r := range res.Routes {
				change := e.Out.S(StyleDim, "no baseline")
				if r.HasBaseline {
					change = fmt.Sprintf("%+.0f%%", r.P95Increase*100)
					if r.P95Increase > 0.25 {
						change = e.Out.S(StyleWarn, change)
					}
				}
				rows = append(rows, []string{
					r.Route, fmt.Sprint(r.Sent), fmt.Sprintf("%.0fms", r.Latency.P95Ms),
					change, fmt.Sprint(r.Errors),
				})
			}
			e.Out.Table([]Column{
				Flex("ROUTE"), Num("SENT"), Num("P95"), Num("VS BASELINE"), Num("ERRORS"),
			}, rows)

			if len(refused) > 0 {
				e.Out.Println("")
				e.Out.Printf("  %d routes were not sent because nothing named them safe: %s\n",
					len(refused), describeRoutes(refused, 4))
			}
			for reason, n := range res.Errors {
				e.Out.Printf("  %s %d responses: %s\n", e.Out.S(StyleWarn, SymbolWarn), n, reason)
			}

			if len(breaches) > 0 {
				e.Out.Println("")
				e.Out.Section("Thresholds exceeded")
				for _, b := range breaches {
					e.Out.Printf("  %s %s: %s\n", e.Out.S(StyleBad, SymbolFail), b.What, b.Detail)
				}
			}
			if inert {
				e.Out.Println("")
				e.Out.Section("A threshold measured nothing")
				e.Out.Printf("  %s p95_increase %.2f: %s\n",
					e.Out.S(StyleBad, SymbolFail), p95Increase, inertDetail(res))
			}
			if verdict != nil {
				return silent(verdict)
			}
			return nil
		},
	}
	cmd.Flags().DurationVar(&duration, "duration", defaultDuration, "How long to send traffic")
	cmd.Flags().Float64Var(&scale, "scale", defaultScale, "Multiplier on production's request rate")
	cmd.Flags().Int64Var(&seed, "seed", 1, "Use the same number to send the same requests again")
	cmd.Flags().StringVar(&branch, "branch", "", "Git branch whose environment to test (default: the current branch)")
	return cmd
}

// loadRate reads what the user actually typed, rather than what cobra left in
// the variable.
//
// A flag holds its default whether or not anybody set it, so reading the
// variable alone cannot tell a default from a choice. Passing the default down
// as if it were a choice is what made the manifest's load.scale and
// load.duration unreachable from this command: every run arrived at the engine
// carrying 60s and scale 1.0, which are not zero, so the fallback that would
// have read the manifest never fired. A repository that wrote `scale: 0.05`
// because it was aiming this at something fragile, and read the five percent
// back correctly out of `af explain`, got production's full arrival rate.
// Changed() is the only thing in cobra that knows the difference.
//
// The defaults travel on as defaults, so a manifest that says nothing still
// gets the command's own numbers and nothing about an unconfigured project
// changes.
func loadRate(
	cmd *cobra.Command,
	duration time.Duration, scale float64,
	defaultDuration time.Duration, defaultScale float64,
	ceiling bool,
) env.LoadOptions {
	opts := env.LoadOptions{
		DefaultDuration: defaultDuration, DefaultScale: defaultScale, Ceiling: ceiling,
	}
	if cmd.Flags().Changed("duration") {
		opts.Duration = duration
	}
	if cmd.Flags().Changed("scale") {
		opts.Scale = scale
	}
	return opts
}

// loadExit is the verdict a load run exits with.
//
// Two ways to fail, and the second one used to be silence. A breach is a
// threshold that was exceeded. An inert threshold is one that was in force and
// evaluated nothing, and it exits non-zero for the reason the scenario runner
// already does: a check that ran nothing and reported green is a check
// everybody believes is running. A breach is reported first, because a run
// with both has a measured regression and that is the more actionable half.
func loadExit(res *load.Result, breaches []load.Breach, p95Increase float64) error {
	if len(breaches) > 0 {
		return aferrors.Coded(aferrors.AFLOD011, "count", fmt.Sprint(len(breaches)))
	}
	if res.InertP95(p95Increase) {
		return aferrors.Coded(aferrors.AFLOD016, "detail", inertDetail(res))
	}
	return nil
}

// inertDetail says how much was measured against nothing, in the run's own
// numbers.
//
// The count rather than a sentence about sources, because the reader already
// knows which source they configured and does not know that every one of their
// routes came back without a baseline. A route arrives without one when the
// trace export saw it fewer than twenty times, so a thin export produces this
// for every route at once and reads as a broken threshold until the number
// says otherwise.
func inertDetail(res *load.Result) string {
	return fmt.Sprintf("no baseline for any of the %s the run sent, so nothing was compared",
		plural(len(res.Routes), "route", "routes"))
}

// loadSummaryLine says how much a run sent and how fast. The rate keeps one
// decimal place because a smoke runs at a fraction of a request a second, and a
// whole number prints 0.4 as "0", which reads as nothing having been sent.
func loadSummaryLine(res *load.Result) string {
	return fmt.Sprintf("  %d requests in %s at %.1f a second, %.1f percent failed.",
		res.Sent, res.Duration.Round(time.Second), res.Rate, res.ErrorRate*100)
}

// printLoadSourceNotes says what a run did not cover, in the run's own terms.
//
// A default shape is a guess that sends the root, and a report that said only
// "5 requests" would let a reader take that for a check of the application.
// The sentence names what was actually exercised, so it stays true when a
// cancelled run sent less than the default would have.
func printLoadSourceNotes(o *Output, res *load.Result) {
	if res.Source == "default" {
		o.Printf("  No safe_routes, load source or traffic profile is configured, so this only exercised %s. Add safe_routes to the manifest to cover more.\n",
			strings.Join(res.Exercised, ", "))
	}
	if len(res.Unsent) > 0 {
		o.Printf("  %s %s\n", o.S(StyleWarn, SymbolWarn), unsentLine(res.Unsent))
	}
}

// unsentLine says which routes a covering smoke ran out of time to send. At most
// three names, then a count of the rest, so a shape of hundreds of routes reads
// as one line rather than a wall.
func unsentLine(unsent []string) string {
	const shown = 3
	n := len(unsent)
	verb := "were"
	noun := "routes"
	if n == 1 {
		verb, noun = "was", "route"
	}
	names := unsent
	rest := ""
	if n > shown {
		names = unsent[:shown]
		rest = fmt.Sprintf(" and %d more", n-shown)
	} else if n > 1 {
		return fmt.Sprintf("%d %s %s not sent before the smoke ran out of time: %s%s",
			n, noun, verb, strings.Join(names[:n-1], ", ")+" and "+names[n-1], rest)
	}
	return fmt.Sprintf("%d %s %s not sent before the smoke ran out of time: %s%s",
		n, noun, verb, strings.Join(names, ", "), rest)
}

func describeRoutes(routes []load.Route, limit int) string {
	names := make([]string, 0, len(routes))
	for _, r := range routes {
		names = append(names, r.String())
	}
	if len(names) <= limit {
		return strings.Join(names, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(names[:limit], ", "), len(names)-limit)
}

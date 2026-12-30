package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/migratelive"
)

func newInsightsLiveCommand(e *Env) *cobra.Command {
	var opts env.LiveOptions
	cmd := &cobra.Command{
		Use:   "live",
		Short: "See what your users would notice while a migration runs",
		Long: strings.TrimSpace(`
Starts the release that runs today on a copy of your safe database copy, opens
its pages all the time, and runs your new migrations meanwhile. Then it says
which pages stood still or failed, for how long, and which tables were closed.

It opens the start pages of your workflows and the GET routes of your load block,
as a visitor who is not signed in. Name other pages with --route. Your app copy
has to be up: run af up first.

A page or a table that stops for longer than policy.migration_lock.fail_ms in
antifailure.yaml fails, which is 2 seconds unless you change it.

This is one run on one computer, and the times differ from run to run. On a copy
with fewer rows than production a migration is quicker than it will be there.

Exits 8 when people would wait too long or get errors, 5 when the migration
fails, and 7 when nobody can tell.
`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			for _, route := range opts.Routes {
				if _, why := migratelive.Usable(route); why != "" {
					return &usageError{err: fmt.Errorf("af insights live: --route %s cannot be used: %s", route, why)}
				}
			}
			o, _, err := orchestratorWithManifest(e, "")
			if err != nil {
				return err
			}
			r, err := o.RunInsightsLive(cmd.Context(), opts)
			if err != nil {
				return err
			}
			return showLive(e, r)
		},
	}
	cmd.Flags().StringArrayVar(&opts.Routes, "route", nil, "Page to open, such as /orders. Give it more than once for more pages")
	cmd.Flags().StringVar(&opts.Against, "against", "", "Commit of the release that runs today, overriding antifailure.yaml")
	return cmd
}

// liveDocument is the run for a program.
type liveDocument struct {
	migratelive.Result
	ExitCode int    `json:"exit_code"`
	Code     string `json:"code,omitempty"`
	NextStep string `json:"next_step,omitempty"`
}

// liveExit is the coded error of an answer, or nil when nothing is wrong.
func liveExit(r migratelive.Result) error {
	switch {
	case r.Migration != "":
		return aferrors.Coded(aferrors.AFDB030, "detail", r.Migration)
	case r.Status == migratelive.Failed && r.Removed:
		return aferrors.Coded(aferrors.AFDB032, "detail", r.Answer)
	case r.Status == migratelive.Failed && len(r.Failed) > 0:
		return aferrors.Coded(aferrors.AFDB056, "detail", r.Answer)
	case r.Status == migratelive.Failed:
		return aferrors.Coded(aferrors.AFDB054, "detail", r.Answer)
	case r.Status == migratelive.NoResult:
		return aferrors.Coded(aferrors.AFDB055, "detail", r.Answer)
	}
	return nil
}

// showLive prints the answer first, then what it rests on, and the answer again with the
// exit status, because the end of a long log is what most people read.
func showLive(e *Env, r migratelive.Result) error {
	doc := liveDocument{Result: r}
	exit := liveExit(r)
	var coded *aferrors.Error
	if aferrors.As(exit, &coded) {
		doc.ExitCode, doc.Code, doc.NextStep = int(coded.ExitCode()), string(coded.Code()), coded.NextStep()
	}
	if e.Out.Format == FormatJSON {
		if err := e.Out.JSON(doc); err != nil {
			return err
		}
	} else {
		e.Out.Raw(liveText(e.Out, doc))
	}
	if exit == nil {
		return nil
	}
	return silent(exit)
}

var liveWords = map[migratelive.Status]string{
	migratelive.Passed: "PASSED", migratelive.Failed: "FAILED",
	migratelive.NoResult: "NO RESULT", migratelive.Nothing: "NOTHING TO MEASURE",
}

func liveText(out *Output, r liveDocument) string {
	var b strings.Builder
	line := func(indent int, format string, args ...any) {
		// A path or a statement can hold what a terminal would obey.
		text := coverage.Flatten(fmt.Sprintf(format, args...))
		b.WriteString(strings.Repeat(" ", indent) + out.Wrap(text, indent+2) + "\n")
	}
	line(0, "%s: %s", liveWords[r.Status], r.Answer)

	if len(r.Reasons) > 1 || len(r.Reasons) == 1 && r.Status != migratelive.NoResult {
		b.WriteString("\nWhat nobody can tell:\n")
		for _, why := range r.Reasons {
			line(2, "%s", why)
		}
	}
	section := func(title string, pages []migratelive.Page, say func(migratelive.Page) string) {
		if len(pages) == 0 {
			return
		}
		const most = 12
		b.WriteString("\n" + title + ":\n")
		for i, p := range pages {
			if i == most {
				line(2, "and %d more", len(pages)-most)
				return
			}
			line(2, "%s  %s", p.Path, say(p))
		}
	}
	section("Pages that failed", r.Failed, func(p migratelive.Page) string { return p.Why })
	section("Pages that stood still", r.Stalled, func(p migratelive.Page) string {
		least := ""
		if p.AtLeast {
			least = "at least "
		}
		return fmt.Sprintf("for %s%s, in %d of %d requests. Usually it takes %s", least,
			migratelive.Long(p.HeldMS), p.Held, p.Asked, migratelive.Long(p.UsualMS))
	})
	section("Pages that took longer", r.Slower, func(p migratelive.Page) string { return p.Why })
	section("Pages that still answered", r.Kept, func(p migratelive.Page) string {
		return fmt.Sprintf("usually %s, at most %s during and after the migration", migratelive.Long(p.UsualMS), migratelive.Long(p.SlowestMS))
	})
	section("Pages nobody knows about", r.Unknown, func(p migratelive.Page) string { return p.Why })

	if len(r.Tables) > 0 {
		b.WriteString("\nTables that were closed:\n")
		for _, t := range r.Tables {
			line(2, "%s", t.Title)
			line(4, "%s", t.Detail)
			if t.Fix != "" {
				line(4, "Instead: %s", t.Fix)
			}
		}
	}
	if r.Requests > 0 {
		b.WriteString("\nHow this was measured:\n")
		line(2, "The release that ran is %s. It ran on a copy of its own, made from the database copy %s, and every request went there and not to production.", r.Release, r.Copy)
		line(2, "%d requests of a visitor who is not signed in, before, during and after the migration, which took %s.",
			r.Requests, migratelive.Long(r.MigrationMS))
		line(2, "This is one run on one computer. The times differ from run to run, and production can have more rows and more visitors.")
	}
	if r.NextStep != "" {
		b.WriteString("\n")
		line(0, "What to do: %s", r.NextStep)
	}
	b.WriteString("\n")
	line(0, "%s, exit status %d: %s", liveWords[r.Status], r.ExitCode, r.Answer)
	return b.String()
}

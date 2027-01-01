package insights

import (
	"fmt"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/coverage"
)

// Explain renders every check for a person.
//
// Worst first, and the worst thing is always a migration that did not apply,
// because that is a deploy that will fail. Then what a migration will do to a
// table this size, then the plans, then the query counts. Somebody who reads
// only the first section should have read the most important one.
func (f Full) Explain() string {
	f = f.Measured()
	var b strings.Builder

	if r := f.Rehearsal; r != nil {
		b.WriteString(r.Explain())
	}

	if f.Rehearsal != nil {
		b.WriteString(SlowText(f.Rehearsal.Slow))
		b.WriteString(WaitsText(f.Rehearsal.Waits))
	}

	for _, gap := range f.Skipped {
		fmt.Fprintln(&b, gap)
	}

	// Second, because a previous release that cannot talk to the new schema is
	// an outage during the deploy window rather than a slow deploy, and the
	// only thing above it is a migration that did not apply at all.
	b.WriteString(f.Rolling.Explain())

	if len(f.PlanFindings) > 0 {
		b.WriteString("Query plans that changed:\n")
		for _, p := range f.PlanFindings {
			fmt.Fprintf(&b, "  %s\n    %s\n    %s\n", planTitle(p.Kind), p.Detail, p.Statement)
		}
		b.WriteString("\n")
	}

	if d := f.Regression; d != nil && !d.Empty() {
		b.WriteString("What got worse against the baseline:\n")
		for _, c := range d.Busier {
			fmt.Fprintf(&b, "  %.0f times more often, %.0f then and %.0f now\n    %s\n",
				c.Factor, c.Before, c.After, c.Text)
		}
		for _, c := range d.Slower {
			fmt.Fprintf(&b, "  %.1f times slower, %.2fms then and %.2fms now\n    %s\n",
				c.Factor, c.Before, c.After, c.Text)
		}
		for _, q := range d.NewQueries {
			fmt.Fprintf(&b, "  new: %d calls, %.1fms total\n    %s\n", q.Calls, q.TotalMs, q.Text)
		}
		b.WriteString("\n")
	}

	b.WriteString(f.Stats.Explain())

	for _, o := range f.Off {
		fmt.Fprintf(&b, "Turned off in antifailure.yaml: %s\n", o)
	}
	for _, m := range f.Missing {
		if m == NoMigrationFiles {
			fmt.Fprintln(&b, "Normal limit.", m)
			continue
		}
		fmt.Fprintf(&b, "Not measured: %s\n", m)
	}
	return b.String()
}

// Explain renders the rehearsal on its own, which is what the pull request
// comment shows when nothing else found anything.
func (r Rehearsal) Explain() string {
	var sb strings.Builder
	b := &sb
	switch {
	case r.Interrupted != "":
		r.incomplete()
		fmt.Fprintf(b, "Could not tell whether the migration works. %s\n\n", r.Error)
	case r.Broke():
		fmt.Fprintf(b, "The migrations did not apply:\n  %s\n\n", coverage.Flatten(r.Error))
	case r.Failed:
		fmt.Fprintf(b, "The migrations were not checked:\n  %s\n\n", coverage.Flatten(r.Error))
	}

	if len(r.Pending) == 0 {
		if r.Tool == ToolCommand {
			if !r.Failed {
				fmt.Fprintf(b, "The migration command ran on the copy in %s.\n\n", duration(r.TotalMS))
			}
		} else if r.External {
			b.WriteString("The number of pending files was unknown.\n\n")
		} else if !r.Failed && r.Tool != "" && len(r.Records) == 0 {
			fmt.Fprintf(b, "Migrations: %s, nothing pending on this branch.\n\n", r.Tool)
		}
	} else if r.Interrupted == "" {
		fmt.Fprintf(b, "Migrations tested: %d pending, %s in total.\n",
			len(r.Pending), duration(r.TotalMS))
	}
	// After a failure the slow statements are shown even when nobody knows how
	// many files there were.
	if len(r.Pending) > 0 || r.Failed || r.Tool == ToolCommand {
		for _, s := range r.Slowest(5) {
			if s.MS < 1 && len(s.Rewrote) == 0 {
				continue
			}
			line := fmt.Sprintf("  %8s  %s", duration(s.MS), coverage.Flatten(s.SQL))
			if len(s.Rewrote) > 0 {
				line += "\n            rewrote " + coverage.Flatten(strings.Join(s.Rewrote, ", ")) +
					", which copies every row under a lock nothing can read through"
			}
			fmt.Fprintln(b, line)
		}
		b.WriteString("\n")
	}

	b.WriteString(r.RecordSummary())
	if lint := r.LintLeft(); len(lint) > 0 {
		b.WriteString("What these migrations do to a table this size:\n")
		for _, l := range lint {
			// The identifier leads, because it is the thing that does not move
			// and therefore the thing somebody writes down. A report that shows
			// only the title makes a reader go and find the identifier
			// elsewhere, which mostly means they match on the title instead.
			fmt.Fprintf(b, "  %s  %s\n", l.ID, l.Rule.Title())
			if l.Table != "" {
				fmt.Fprintf(b, "    on %s, about %d rows\n", coverage.Flatten(l.Table), l.Rows)
			}
			fmt.Fprintf(b, "    %s\n", coverage.Flatten(l.Detail))
			if l.Fix != "" {
				fmt.Fprintf(b, "    Instead: %s\n", coverage.Flatten(l.Fix))
			}
			fmt.Fprintf(b, "    %s\n", coverage.Flatten(l.Statement))
		}
		b.WriteString("\n")
	}

	if held := blockingLocks(r.Locks); len(held) > 0 {
		b.WriteString("Locks held while the migrations ran:\n")
		for _, l := range held {
			line := fmt.Sprintf("  %-28s for at least %s, the strongest was %s", coverage.Flatten(l.Table), duration(l.HeldMS), l.Mode)
			if l.HeldMS == 0 {
				line = fmt.Sprintf("  %-28s not seen long enough to time, the strongest was %s", coverage.Flatten(l.Table), l.Mode)
			}
			if l.Blocking {
				line += ", with another session waiting on it"
			}
			fmt.Fprintln(b, line)
		}
		b.WriteString("\nSampled every " + LockSampleInterval.String() +
			", so each figure is a lower bound rather than a measurement.\n\n")
	}

	// What those figures would be at production's row counts, said as
	// arithmetic rather than as a second measurement.
	//
	// It sits under the locks rather than beside them because the two are
	// different kinds of number and the section heading is what keeps them
	// apart. A lock timing is what happened; a line here is what would happen
	// if the cost grows with the row count, which is a claim about the
	// statement rather than an observation of it.
	if len(r.Extrapolations) > 0 {
		b.WriteString("At production's row counts, from the volume profile")
		if !r.ProfileCollectedAt.IsZero() {
			fmt.Fprintf(b, " collected on %s", r.ProfileCollectedAt.UTC().Format("2006-01-02"))
		}
		b.WriteString(":\n")
		for _, e := range r.Extrapolations {
			fmt.Fprintf(b, "  %s\n", coverage.Flatten(e.Sentence))
		}
		b.WriteString("\n")
	}
	return sb.String()
}

// blockingLocks drops the locks that cost nothing. Every statement takes a
// lock; the ones worth a line are the ones that stop other work.
func blockingLocks(all []LockHold) []LockHold {
	var out []LockHold
	for _, l := range all {
		if lockStrength[l.Mode] >= lockStrength["ShareLock"] || l.Blocking {
			out = append(out, l)
		}
	}
	return out
}

// planTitle is how one kind of plan regression is put to a person.
//
// A case per constant rather than a default, because a default is how a fourth
// kind of regression would silently render as the third: correct looking
// prose, describing something that did not happen. The empty string is the
// visible failure that a wrong sentence is not, and the test over PlanChanges
// catches it before anybody sees it.
func planTitle(k PlanChange) string {
	switch k {
	case PlanNewSeqScan:
		return "a table is now read end to end"
	case PlanLostIndex:
		return "an index is no longer used"
	case PlanCostUp:
		return "the planner's estimate grew"
	}
	return ""
}

// duration prints milliseconds the way somebody reads them: a migration that
// took 94000ms is a migration that took a minute and a half, and the second
// form is the one that makes somebody stop.
func duration(ms float64) string {
	switch {
	case ms < 1000:
		return fmt.Sprintf("%.0fms", ms)
	case ms < 60000:
		return fmt.Sprintf("%.1fs", ms/1000)
	default:
		return fmt.Sprintf("%dm%02ds", int(ms)/60000, (int(ms)%60000)/1000)
	}
}

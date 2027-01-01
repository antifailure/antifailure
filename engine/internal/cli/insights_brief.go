package cli

import (
	"fmt"
	"strings"

	"github.com/charmbracelet/x/ansi"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/insights"
)

// briefInsights is the report a person reads on a terminal: what ran, what it
// locked and for how long, and what to write instead, each in a line or two.
//
// The full report says the same things with the reasoning behind every one,
// which is what a pull request comment, a log and a file want and what a
// person watching a terminal scrolls past. So the full text is still what a
// pipe, a file, -o json and --verbose get, and this is only chosen where
// there is a terminal to read it on. Nothing the full report counts against
// the change is dropped here without a line saying it is in the full report.
func briefInsights(o *Output, full insights.Full) string {
	var b strings.Builder
	width := min(o.Width, 100)
	full = full.Measured()
	r := full.Rehearsal

	switch {
	case r != nil && r.Interrupted != "":
		fmt.Fprintf(&b, "  %s %s\n\n", o.S(StyleWarn, "Could not tell whether the migration works."), r.Error)
	case r.Broke():
		fmt.Fprintf(&b, "  %s\n    %s\n\n", o.S(StyleBad, "The migrations did not apply"), coverage.Flatten(r.Error))
	case r != nil && r.Failed:
		fmt.Fprintf(&b, "  %s\n    %s\n\n", o.S(StyleWarn, "The migrations were not checked"), coverage.Flatten(r.Error))
	}
	for _, gap := range full.Skipped {
		fmt.Fprintln(&b, o.S(StyleWarn, gap.String()))
	}
	if r != nil && r.Tool == insights.ToolCommand {
		for _, line := range wrapWords(insights.NoMigrationFiles, width-2) {
			fmt.Fprintln(&b, o.S(StyleDim, "  "+line))
		}
		if !r.Failed && r.Interrupted == "" {
			fmt.Fprintf(&b, "The migration command ran on the copy in %s.\n", briefDuration(r.TotalMS))
		}
	} else if r != nil && r.External {
		b.WriteString("The number of pending files was unknown.\n")
	}
	for _, why := range full.Blocked {
		fmt.Fprintln(&b, o.S(StyleWarn, coverage.Flatten(why)))
	}
	if r != nil && len(r.Pending) > 0 && r.Interrupted == "" {
		fmt.Fprintf(&b, "  %s rehearsed in %s\n\n",
			count(len(r.Pending), "migration"), o.S(StyleBold, briefDuration(r.TotalMS)))
	}
	if r != nil && (len(r.Pending) > 0 || r.Failed || r.Tool == insights.ToolCommand) {
		for _, s := range r.Slowest(3) {
			if s.MS < 1 && len(s.Rewrote) == 0 {
				continue
			}
			took := briefDuration(s.MS)
			sql := ansi.Truncate(coverage.Flatten(s.SQL), width-6-len(took), "…")
			fmt.Fprintf(&b, "  %s%s%s\n", o.S(StyleBold, sql),
				strings.Repeat(" ", max(2, width-2-cells(sql)-len(took))), o.S(StyleWarn, took))
			for _, t := range s.Rewrote {
				line := "rewrote " + t + ": every row copied under a lock nothing can read through"
				if n := r.BranchRows[t]; n > 0 {
					line = fmt.Sprintf("rewrote %s (%s rows): every row copied under a lock nothing can read through",
						t, briefCount(n))
				}
				fmt.Fprintf(&b, "  %s %s\n", o.S(StyleDim, "└"), coverage.Flatten(line))
			}
		}
		b.WriteString("\n")
	}

	if r != nil {
		b.WriteString(r.RecordSummary())
		if held := briefLocks(r.Locks); len(held) > 0 {
			fmt.Fprintf(&b, "  %s\n", o.S(StyleBold, "Locks held"))
			longest := 0.0
			name := 0
			for _, l := range held {
				longest = max(longest, l.HeldMS)
				name = max(name, len(l.Table))
			}
			const bar = 28
			for _, l := range held {
				n := 1
				if longest > 0 {
					n = max(1, int(l.HeldMS/longest*bar+0.5))
				}
				held := briefDuration(l.HeldMS)
				if l.HeldMS == 0 {
					held = "not seen long enough to time"
				}
				fmt.Fprintf(&b, "    %-*s  %s  %s%s  %s\n", name, coverage.Flatten(l.Table), o.S(StyleDim, l.Mode),
					o.S(StyleWarn, strings.Repeat("█", n)), strings.Repeat(" ", bar-n),
					o.S(StyleBold, held))
			}
			b.WriteString("\n")
		}
		if lint := r.LintLeft(); len(lint) > 0 {
			fmt.Fprintf(&b, "  %s\n", o.S(StyleBold, count(len(lint), "finding")))
			for _, l := range lint {
				fmt.Fprintf(&b, "    %s  %s\n", o.S(StyleBad, string(l.ID)), l.Rule.Title())
				if l.Fix == "" {
					continue
				}
				const lead = "              fix  "
				for i, line := range wrapWords(firstSentence(coverage.Flatten(l.Fix)), width-len(lead)) {
					prefix := strings.Repeat(" ", len(lead))
					if i == 0 {
						prefix = lead
					}
					b.WriteString(o.S(StyleGood, prefix+line) + "\n")
				}
			}
			b.WriteString("\n")
		}
	}

	if full.Rehearsal != nil {
		b.WriteString(insights.SlowText(full.Rehearsal.Slow))
		b.WriteString(insights.WaitsText(full.Rehearsal.Waits))
	}

	var more []string
	if r := full.Rolling; r != nil {
		if r.Trigger != "" {
			fmt.Fprintln(&b, "Rolling deploy check for", coverage.Flatten(r.Trigger))
		}
		if r.VisitorOnly && r.Gap != insights.GapSignIn {
			fmt.Fprintln(&b, insights.RollingVisitors)
		}
	}
	if full.Rolling != nil && full.Rolling.Verdict == insights.RollingBlocked {
		fmt.Fprintln(&b, o.S(StyleWarn, coverage.Flatten(full.Rolling.Reason)))
	} else if full.Rolling != nil {
		more = append(more, "rolling deploy compatibility")
	}
	if n := len(full.PlanFindings); n > 0 {
		more = append(more, count(n, "query plan")+" that changed")
	}
	if d := full.Regression; d != nil && !d.Empty() {
		more = append(more, "what got worse against the baseline")
	}
	if n := len(full.Stats.Queries); n > 0 {
		more = append(more, count(n, "query")+" by total time")
	}
	missing := 0
	for _, note := range full.Missing {
		if note != insights.NoMigrationFiles {
			missing++
		}
	}
	if missing > 0 {
		more = append(more, count(missing, "thing")+" that could not be measured")
	}
	tail := "The full report, with the reasoning for each finding: af insights --verbose"
	if len(more) > 0 {
		tail = "Also in the full report: " + strings.Join(more, ", ") + ". Run af insights --verbose"
	}
	for _, line := range wrapWords(tail, width-2) {
		b.WriteString(o.S(StyleDim, "  "+line) + "\n")
	}
	return b.String()
}

// briefLocks is the locks that stop other work, strongest hold first as the
// rehearsal reported them.
func briefLocks(all []insights.LockHold) []insights.LockHold {
	var out []insights.LockHold
	for _, l := range all {
		if l.Blocking || strings.Contains(l.Mode, "Exclusive") || l.Mode == "ShareLock" {
			out = append(out, l)
		}
	}
	return out
}

// firstSentence is a paragraph's first sentence, which is where a fix says
// what to write.
func firstSentence(s string) string {
	if i := strings.Index(s, ". "); i > 0 {
		return s[:i+1]
	}
	return s
}

func briefDuration(ms float64) string {
	switch {
	case ms < 1000:
		return fmt.Sprintf("%.0fms", ms)
	case ms < 60000:
		return fmt.Sprintf("%.1fs", ms/1000)
	}
	return fmt.Sprintf("%dm%02ds", int(ms)/60000, (int(ms)%60000)/1000)
}

// briefCount is a row count a person can read at a glance.
func briefCount(n int64) string {
	switch {
	case n >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(n)/1e6)
	case n >= 10_000:
		return fmt.Sprintf("%.0fk", float64(n)/1e3)
	}
	return fmt.Sprintf("%d", n)
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	if strings.HasSuffix(noun, "y") {
		return fmt.Sprintf("%d %sies", n, strings.TrimSuffix(noun, "y"))
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// wrapWords breaks a sentence at spaces into lines of at most width cells.
func wrapWords(s string, width int) []string {
	var lines []string
	line := ""
	for _, w := range strings.Fields(s) {
		if line != "" && cells(line)+1+cells(w) > width {
			lines = append(lines, line)
			line = ""
		}
		if line != "" {
			line += " "
		}
		line += w
	}
	return append(lines, line)
}

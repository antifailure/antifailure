package manifest

import (
	"fmt"
	"sort"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/textwrap"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// Explain renders the effective configuration: what the manifest says after
// every default has been applied.
//
// It exists because the most common configuration bug is a default the user
// did not know about. Printing the resolved value beside the one they wrote
// turns "why is it blocking that host" into a one line answer.
//
// width is how many columns the reader has. Most of what this prints is
// bounded by the schema, a provider name or a duration, and fits anywhere. A
// handful of values are not bounded by anything: a migrate command, a seed
// command, a list of environment variables, a rule's note, an invariant's
// description. Those are wrapped under their own column, because the one in
// examples/next-app is already ninety six characters and a reader on an eighty
// column terminal was getting it hard wrapped mid word by the terminal.
func Explain(m *schema.Manifest, width int) string {
	// Zero means the caller has no terminal to measure, as the support bundle
	// does not: it is read in an editor somewhere else, and a bundle whose
	// line lengths depend on the sender's window diffs against itself.
	if width <= 0 {
		width = textwrap.DefaultWidth
	}
	// A service's facts hang under a gutter as wide as the longest name it
	// leaves room for, which reads well at eighty columns and leaves nothing
	// at forty: twenty three columns of gutter against a forty column terminal
	// is a margin with a fragment in it. Narrow it rather than letting every
	// line overflow.
	gut := 20
	if width < 60 {
		gut = 2
	}
	return explainServices(m, width, gut) + explainDatabase(m, width) + explainSettings(m, width, gut)
}

func explainServices(m *schema.Manifest, width, gut int) string {
	var b strings.Builder

	fmt.Fprintf(&b, "Application  %s\n", m.Name)
	fmt.Fprintf(&b, "antifailure.yaml version %d\n", m.Version)
	b.WriteString("\n")

	b.WriteString("Services\n")
	if len(m.Services) == 0 {
		b.WriteString("  none\n")
	}
	for _, s := range m.Services {
		port := "no port"
		if s.Port != 0 {
			port = fmt.Sprintf("port %d", s.Port)
		}
		where := s.Path
		if where == "" {
			where = "."
		}
		// A name wider than the gutter goes on its own line, and the facts
		// hang under it in the columns they would have had.
		//
		// Without this a forty two character service name pushed its own kind,
		// port and path off the right of the terminal and left them aligned
		// with nothing, while the build and health lines beneath it still sat
		// at the gutter: a row misaligned against its own continuation. It is
		// the same answer Output.Table reaches when columns will not fit,
		// which is what makes the two read as one design rather than two.
		if textwrap.Cells(s.Name) > gut {
			fmt.Fprintf(&b, "  %s\n", s.Name)
			fmt.Fprintf(&b, "  %-*s %-7s %-12s %s\n", gut, "", s.Kind, port,
				value(where, gut+24, width))
		} else {
			fmt.Fprintf(&b, "  %-*s %-7s %-12s %s\n", gut, s.Name, s.Kind, port,
				value(where, gut+24, width))
		}
		fmt.Fprintf(&b, "  %-*s build %s", gut, "", s.Build.Strategy)
		if s.Build.Dockerfile != "" {
			fmt.Fprintf(&b, " (%s)", s.Build.Dockerfile)
		}
		b.WriteString("\n")
		if len(s.Args) > 0 {
			fmt.Fprintf(&b, "  %-*s args %s\n", gut, "", value(fmt.Sprintf("%q", s.Args), gut+8, width))
		}
		if s.Kind == schema.ServiceWeb {
			fmt.Fprintf(&b, "  %-*s health %s within %s\n", gut, "", s.HealthPath, s.HealthTimeout)
		}
		if s.Replicas > 1 {
			// Only above one, so the line appears where the environment is
			// not the shape a reader assumes. Printing "instances 1" against
			// every service in every manifest would train the eye to skip the
			// line on the one manifest where it says three.
			fmt.Fprintf(&b, "  %-*s instances %d\n", gut, "", s.Replicas)
		}
		if size := serviceSize(s); size != "" {
			// Only where a size was written, for the same reason the instance
			// count is only printed above one. Every service that named
			// nothing runs uncapped, and a line saying so on all of them
			// would train the eye past the one manifest where it says 2Gi.
			fmt.Fprintf(&b, "  %-*s size %s\n", gut, "", size)
		}
		if s.Schedule != "" {
			fmt.Fprintf(&b, "  %-*s schedule %s\n", gut, "", s.Schedule)
		}
		if s.CreateIfEmpty != "" {
			fmt.Fprintf(&b, "  %-*s create tables if empty %s\n", gut, "", value(s.CreateIfEmpty, gut+26, width))
		}
		if s.Migrate != "" {
			fmt.Fprintf(&b, "  %-*s migrate %s\n", gut, "", value(s.Migrate, gut+11, width))
		}
		if len(s.Env) > 0 {
			names := make([]string, 0, len(s.Env))
			for _, e := range s.Env {
				n := e.Name
				if e.PublicURL {
					n += " (this service's public URL)"
				}
				if e.Sandbox {
					n += " (sandbox)"
				}
				if e.Scope == schema.ScopeService {
					n += " (scoped)"
				}
				if !e.IsRequired() {
					n += " (optional)"
				}
				names = append(names, n)
			}
			fmt.Fprintf(&b, "  %-*s env %s\n", gut, "", value(strings.Join(names, ", "), gut+7, width))
		}
		if s.Optional {
			fmt.Fprintf(&b, "  %-*s optional: keep going if it cannot start\n", gut, "")
		}
		if len(s.DependsOn) > 0 {
			fmt.Fprintf(&b, "  %-*s after %s\n", gut, "",
				value(strings.Join(s.DependsOn, ", "), gut+9, width))
		}
	}
	b.WriteString("\n")

	return b.String()
}

func explainDatabase(m *schema.Manifest, width int) string {
	if !m.HasPostgres() {
		return "Database\n  No Postgres copy.\n\n"
	}
	var b strings.Builder
	d := m.Database
	b.WriteString("Database\n")
	fmt.Fprintf(&b, "  provider     %s, Postgres %d\n", d.Provider, d.Version)
	// Only when one is named. A line saying "the stock image" on every
	// manifest would be noise, and the reason this line exists at all is that
	// a named image decides what extensions the golden can carry, which is not
	// otherwise visible anywhere in this output.
	if d.Image != "" {
		fmt.Fprintf(&b, "  image        %s\n", value(d.Image+
			", so the database copy carries whatever that image carries rather than the contrib modules", 15, width))
	}
	if len(d.Extensions) > 0 {
		fmt.Fprintf(&b, "  extensions   %s\n", value(strings.Join(d.Extensions, ", ")+
			", created in the database copy before the source is copied into it", 15, width))
	}
	if len(d.PreloadLibraries) > 0 {
		fmt.Fprintf(&b, "  preloaded    %s\n", value(strings.Join(d.PreloadLibraries, ", ")+
			", added to pg_stat_statements in shared_preload_libraries and never replacing it", 15, width))
	}
	// Only when it is declared, and said in full when it is. This key changes
	// where the branch's data directory lives and what a disk_fill fault is
	// allowed to do, and neither is visible anywhere else in this output.
	if d.DataFilesystem != nil {
		fmt.Fprintf(&b, "  data on      %s\n", value(fmt.Sprintf(
			"a filesystem of its own, %s, held in memory, so a disk_fill fault fills "+
				"it rather than the machine's disk", humanBytes(d.DataFilesystem.SizeBytes)), 15, width))
	}
	fmt.Fprintf(&b, "  injected as  %s\n", value(d.URLEnv, 15, width))
	if d.SourceURLEnv != "" {
		fmt.Fprintf(&b, "  source from  %s\n", value(
			d.SourceURLEnv+" (read once while the database copy is refreshed, never stored)", 15, width))
	} else if d.Seed != "" {
		fmt.Fprintf(&b, "  seeded by    %s\n", value(d.Seed, 15, width))
	} else {
		fmt.Fprintf(&b, "  source       %s\n",
			value("none declared, so branches start from an empty database this "+
				"project makes for itself, never another project's database copy", 15, width))
	}
	// A default, filled in whether or not the file is there, and the engine reads
	// its built in rules when it is not. Naming the file alone read as though
	// this had looked.
	fmt.Fprintf(&b, "  masking      %s\n", value(d.MaskingRules+
		" if present, else the built in rules", 15, width))
	if d.Migrations != nil {
		ledger := "pending read from the migration tool's own table"
		if d.Migrations.Table != "" {
			ledger = "pending read from " + d.Migrations.Table
		}
		fmt.Fprintf(&b, "  migrations   %s\n", value(fmt.Sprintf(
			"%s, replayed as %s by the rehearsal, %s",
			d.Migrations.Dir, d.Migrations.Format, ledger), 15, width))
	} else {
		fmt.Fprintf(&b, "  migrations   %s\n", value(
			"not declared, so the migration test finds the tool from the files; "+
				"a project with its own runner should name database.migrations.dir", 15, width))
	}
	fmt.Fprintf(&b, "  golden       %s\n", value(fmt.Sprintf("refresh %s, keep %d, storage %s",
		orNone(d.Golden.Schedule, "on demand"), d.Golden.Retain, d.Golden.Storage), 15, width))
	if d.Subset.Enabled {
		fmt.Fprintf(&b, "  subset       %s\n", value(fmt.Sprintf(
			"from %s, up to %d rows per table, %d level(s) of dependents",
			d.Subset.SeedTable, d.Subset.MaxRows, *d.Subset.FollowDependents), 15, width))
	} else {
		fmt.Fprintf(&b, "  subset       %s\n",
			value("off, the whole database is masked", 15, width))
	}
	b.WriteString("\n")

	return b.String()
}

func explainSettings(m *schema.Manifest, width, gut int) string {
	var b strings.Builder
	b.WriteString("Egress\n")
	fmt.Fprintf(&b, "  default      %s\n", value(string(m.Egress.Default), 15, width))
	fmt.Fprintf(&b, "  IPv6         %s\n", value(enabledWord(m.Egress.AllowIPv6), 15, width))
	if len(m.Egress.Rules) == 0 {
		fmt.Fprintf(&b, "  %s\n",
			value("no rules, so every outbound request is refused", 2, width))
	}
	for _, r := range m.Egress.Rules {
		detail := ""
		switch {
		case len(r.Paths) > 0:
			detail = " paths " + strings.Join(r.Paths, ", ")
		case len(r.Methods) > 0:
			detail = " methods " + strings.Join(r.Methods, ", ")
		}
		if r.RateLimit != "" {
			detail += " at " + r.RateLimit
		}
		fmt.Fprintf(&b, "  %-30s %-8s%s\n", r.Host, r.Mode, detail)
		if r.Note != "" {
			fmt.Fprintf(&b, "  %-30s %s\n", "", value(r.Note, 33, width))
		}
	}
	b.WriteString("\n")

	if len(m.Personas) > 0 {
		b.WriteString("Personas\n")
		for _, p := range m.Personas {
			mfa := ""
			if p.MFA {
				mfa = " with MFA"
			}
			fmt.Fprintf(&b, "  %-*s %-28s %s%s\n", gut, p.Name, p.Email, p.Login, mfa)
		}
		if m.Auth != nil && m.Auth.Adapter != "" {
			how := string(m.Auth.Adapter)
			if m.Auth.Adapter == schema.AuthAuto {
				how = "auto (chosen from the dependencies and the schema)"
			}
			fmt.Fprintf(&b, "  %-*s %s\n", gut, "created by", how)
			if m.Auth.Adapter == schema.AuthSeed && m.Auth.Seed != "" {
				fmt.Fprintf(&b, "  %-*s %s\n", gut, "", value(m.Auth.Seed, gut+3, width))
			}
			if m.Auth.Sandbox {
				fmt.Fprintf(&b, "  %-*s %s\n", gut, "", "in a sandbox tenant")
			}
		}
		b.WriteString("\n")
	}

	if m.Desktop != nil {
		// Printed once, above the workflows, because it is declared once. A
		// reader deciding whether those workflows prove what their names say
		// needs to know what they were driven against, and repeating it on
		// every line would say it is per workflow when it is not.
		b.WriteString("Desktop application\n")
		invocation := strings.TrimSpace(m.Desktop.Application + " " + strings.Join(m.Desktop.Args, " "))
		fmt.Fprintf(&b, "  %-24s %s\n", m.Desktop.Kind, value(invocation, 27, width))
		if m.Desktop.Kind == schema.DesktopMacOS {
			// The name the runner will look the application up by after
			// opening its bundle, which is derived when the manifest leaves
			// it out. Shown rather than left implicit, because a launch that
			// finds no such process is reported as an application that never
			// drew a window, and the name it looked for is the first thing
			// somebody reading that needs.
			fmt.Fprintf(&b, "  %-24s %s\n", "found as", m.Desktop.Process)
		}
		b.WriteString("\n")
	}

	if m.Mobile != nil {
		// Printed once, above the workflows, for the reason the desktop
		// application is: it is declared once, and a reader needs to know
		// what the phone workflows were driven against.
		b.WriteString("Mobile application\n")
		fmt.Fprintf(&b, "  %-24s %s\n", "id", value(m.Mobile.ID, 27, width))
		if m.Mobile.App != "" {
			fmt.Fprintf(&b, "  %-24s %s\n", "installs", value(m.Mobile.App, 27, width))
		}
		if m.Mobile.Device != "" {
			fmt.Fprintf(&b, "  %-24s %s\n", "on", value(m.Mobile.Device, 27, width))
		}
		b.WriteString("\n")
	}

	if len(m.Workflows) > 0 {
		// Which surface they drive, said once in the heading rather than on
		// every line, because a manifest whose workflows name more than one
		// is refused at validation: the runner starts one driver for the
		// whole list. Only when it is not a browser, because every workflow
		// in every manifest written before surfaces existed is a browser one
		// and a heading that started saying so would be noise.
		if s := m.Workflows[0].Surface; s != "" && s != schema.SurfaceWeb {
			fmt.Fprintf(&b, "Tasks, on the %s\n", s)
		} else {
			b.WriteString("Workflows\n")
		}
		for _, w := range m.Workflows {
			mode := "serial"
			if w.Control != "" {
				mode = "discover control"
				if len(w.AlternativeControls) > 0 {
					mode = fmt.Sprintf("try %d choices separately", len(w.AlternativeControls)+1)
				}
			}
			if w.Independent {
				mode = "parallel"
			}
			as := w.Persona
			if len(w.Personas) > 1 {
				// Every session the browser holds, not just the one it acts
				// as. A reader of this output is deciding whether the
				// workflow proves what its name says, and "as owner" hides
				// the operator session that is the whole point of it.
				as = strings.Join(w.Personas, "+")
			}
			fmt.Fprintf(&b, "  %-24s as %-14s %s, up to %d steps and %s\n",
				w.Name, as, mode, w.Budget.Steps, formatUSD(w.Budget.USD))
		}
		b.WriteString("\n")
	}

	if len(m.TerminalWorkflows) > 0 {
		b.WriteString("Terminal tasks\n")
		for _, w := range m.TerminalWorkflows {
			// The screen, because it is the fact that decides how the program
			// is driven, and a reader deciding whether this workflow proves
			// what its name says needs to know whether it was given a terminal
			// or a pipe.
			how := "through a pipe"
			if w.Screen != nil {
				how = fmt.Sprintf("on a %d by %d screen", w.Screen.Rows, w.Screen.Cols)
				if w.Control != "" {
					how += ", discover menu choice"
					if w.NestedControls != nil {
						how += fmt.Sprintf(", try %d approved paths separately", len(w.AlternativeControls)+len(w.NestedControls.Controls))
					} else if len(w.AlternativeControls) > 0 {
						how += fmt.Sprintf(", try %d choices separately", 1+len(w.AlternativeControls))
					}
					if len(w.FollowControls) > 0 {
						how += fmt.Sprintf(", allow %d later labels", len(w.FollowControls))
					}
				}
			}
			invocation := strings.TrimSpace(w.Command + " " + strings.Join(w.Args, " "))
			fmt.Fprintf(&b, "  %-24s %s, %s, up to %s\n",
				w.Name, value(invocation, 27, width), how, w.Budget.Duration)
		}
		b.WriteString("\n")
	}

	if len(m.Checks) > 0 {
		b.WriteString("Checks\n")
		for _, c := range m.Checks {
			// The invocation, the timeout the check will be stopped at, and where
			// it runs, because a reader deciding whether a check proves what its
			// name says needs to know what ran and in which container.
			invocation := strings.TrimSpace(c.Command + " " + strings.Join(c.Args, " "))
			where := "on the host"
			if c.Service != "" {
				where = "in service " + c.Service
			} else if c.Image != "" {
				where = "in image " + c.Image
			}
			fmt.Fprintf(&b, "  %-24s %s, %s, up to %s\n",
				c.Name, value(invocation, 27, width), where, c.EffectiveTimeout())
		}
		b.WriteString("\n")
	}

	if len(m.Invariants) > 0 {
		b.WriteString("Invariants\n")
		for _, inv := range m.Invariants {
			switch {
			case inv.MustHappen:
				inv.Description = "must happen in a run: " + orNone(inv.Description, "no description")
			case inv.Always:
				inv.Description = "always: " + orNone(inv.Description, "no description")
			}
			fmt.Fprintf(&b, "  %-24s %s\n", inv.Name,
				value(orNone(inv.Description, "no description"), 27, width))
		}
		b.WriteString("\n")
	}

	if m.HasPostgres() {
		b.WriteString("Insights\n")
		fmt.Fprintf(&b, "  rehearsal    %s\n", value(enabledWord(deref(m.Insights.MigrationRehearsal)), 15, width))
		fmt.Fprintf(&b, "  regression   %s, above %.1fx and %.0f ms\n",
			enabledWord(deref(m.Insights.QueryRegression)), m.Insights.RegressionFactor, m.Insights.RegressionMinMS)
		fmt.Fprintf(&b, "  plan diff    %s\n", value(enabledWord(deref(m.Insights.PlanDiff)), 15, width))
		if r := m.Insights.RollingCompatibility; r != nil {
			fmt.Fprintf(&b, "  rolling      %s, against %s\n", r.When, r.Against)
		}
		b.WriteString("\n")
	}

	// Only the keys that stop a merge, and the lock thresholds. The full
	// block is ten lines of "warn" and this section exists so that somebody
	// can see what will block them without reading the schema.
	b.WriteString("Policy\n")
	fmt.Fprintf(&b, "  locks        %s\n", value(fmt.Sprintf("warn at %.0f ms, fail at %.0f ms",
		m.Policy.MigrationLock.WarnMS, m.Policy.MigrationLock.FailMS), 15, width))
	fmt.Fprintf(&b, "  coverage     %s\n", value(coverageWord(m.Policy.Coverage), 15, width))
	fmt.Fprintf(&b, "  fails on     %s\n", value(failingPolicies(m.Policy), 15, width))
	b.WriteString("\n")

	b.WriteString("Fidelity\n")
	fmt.Fprintf(&b, "  inventory    %s\n", value(enabledWord(deref(m.Fidelity.Enabled)), 15, width))
	// The list of required dimensions grows with the schema and is the one
	// value in this section nothing bounds, so it wraps under its own column
	// like every other unbounded value on the page.
	fmt.Fprintf(&b, "  required     %s\n",
		value(orNone(joinDimensions(m.Fidelity.Require), "nothing"), 15, width))
	b.WriteString("\n")

	b.WriteString("Runtime\n")
	fmt.Fprintf(&b, "  provider     %s\n", value(string(m.Runtime.Provider), 15, width))
	fmt.Fprintf(&b, "  hostnames    *.%s\n", m.Runtime.Domain)
	fmt.Fprintf(&b, "  lifetime     %s\n", value(fmt.Sprintf("%s, sleeping after %s idle",
		m.Runtime.TTL, m.Runtime.IdleSleep), 15, width))
	// The ceiling is printed next to the lifetime rather than left to the
	// manifest reference, because the two numbers only mean anything together:
	// the first is what an environment gets, the second is the most af env
	// extend can ever give it.
	fmt.Fprintf(&b, "  extend to    %s\n", value(fmt.Sprintf(
		"%s at the most, from when it was created", m.Runtime.MaxTTL), 15, width))
	// Placement, and only when there is any. Where an environment goes is the
	// question this section answers, and a manifest that declares targets has
	// a different answer to it than the provider line alone gives. Printing
	// which target was chosen rather than only the list, because a list is
	// what was written and the choice is what will happen, and this command
	// exists to show the second.
	if len(m.Runtime.Targets) > 0 {
		fmt.Fprintf(&b, "  requires     %s\n",
			value(orNone(joinRequirements(m.Runtime.Requires), "nothing, so any target"), 15, width))
		for _, t := range m.Runtime.Targets {
			chosen := ""
			if t.Name == chosenTarget(m.Runtime) {
				chosen = "  <- placed here"
			}
			fmt.Fprintf(&b, "  target       %s\n", value(fmt.Sprintf("%s, %s%s%s",
				t.Name, t.Provider, describeTags(t.TargetTags), chosen), 15, width))
		}
	}
	b.WriteString("\n")

	b.WriteString("GitHub\n")
	fmt.Fprintf(&b, "  mode         %s\n", value(string(m.GitHub.Mode), 15, width))
	fmt.Fprintf(&b, "  comment      %s\n", value(enabledWord(deref(m.GitHub.Comment)), 15, width))
	fmt.Fprintf(&b, "  forks        %s\n", value(forkWord(m.GitHub.ForkPolicy), 15, width))
	fmt.Fprintf(&b, "  teardown on  %s\n", value(teardownWord(m.GitHub.TeardownOn), 15, width))

	// Printed only when the block is there, for the same reason the oracle
	// below is, and with one addition of its own: every other section of this
	// page describes the COPY, and this one describes production. A line
	// saying "no infrastructure declared" under every manifest in the world
	// would read as a missing feature rather than as a choice, and the place
	// that has to say it is the fidelity report, where the absence is a
	// measurement and carries its reason.
	if in := m.Infrastructure; in != nil {
		b.WriteString("\nInfrastructure\n")
		for i, st := range in.Stacks {
			if i > 0 {
				// A blank line between stacks, because three facts repeated
				// with no break between them read as one six line block rather
				// than as two stacks.
				b.WriteString("\n")
			}
			fmt.Fprintf(&b, "  stack        %s\n",
				value(fmt.Sprintf("%s, declared by %s", st.Path, st.Source), 15, width))
			// The labels sit IN the gutter, the way every other section on
			// this page puts them, rather than being indented a second time
			// under the stack. The second indent was the first thing written
			// and it was wrong twice: it did not line up with anything else on
			// the page, and it pushed the value to column 25, where textwrap
			// refuses to wrap into the twenty columns left at a forty column
			// terminal and prints a line past the edge instead.
			//
			// Both are printed under every stack, and printed as "none" rather
			// than omitted when empty. Which workspace and which variable
			// files this stack is read through is the difference between
			// reading production's own numbers and reading the stack's
			// defaults, and a page that showed the second only when somebody
			// had already thought of it would hide exactly the case worth
			// catching.
			fmt.Fprintf(&b, "  workspace    %s\n",
				value(orNone(st.Workspace, "none, so the default workspace"), 15, width))
			fmt.Fprintf(&b, "  var files    %s\n",
				value(orNone(strings.Join(st.VarFiles, ", "), "none, so the stack's own defaults"), 15, width))
		}
	}

	// Printed only when the block is there, because the oracle is the one
	// subsystem that does not run unless a manifest asks for it. A section
	// saying "off" on every manifest in the world would be noise in the one
	// command whose job is to show what is actually in force.
	if o := m.Oracle; o != nil {
		b.WriteString("\nOracle\n")
		fmt.Fprintf(&b, "  comparison   %s\n", value(enabledWord(deref(o.Enabled)), 15, width))
		fmt.Fprintf(&b, "  baseline     %s\n", value(baselineWord(o), 15, width))
		fmt.Fprintf(&b, "  fails on     %s\n", value(string(o.FailOn), 15, width))
		fmt.Fprintf(&b, "  requests     %d %s\n", len(o.Probes), plural("probe", len(o.Probes)))
		for _, p := range o.Probes {
			fmt.Fprintf(&b, "    %-20s %s %s\n", p.Name, p.Method, p.Path)
		}
		fmt.Fprintf(&b, "  database     %s, up to %d rows a table\n",
			enabledWord(deref(o.Database.Enabled)), o.Database.MaxRows)
		fmt.Fprintf(&b, "  timestamps   %s\n", value(normalisedWord(o.CompareTimestamps), 15, width))
		fmt.Fprintf(&b, "  identifiers  %s\n", value(normalisedWord(o.CompareUUIDs), 15, width))
		if len(o.Ignore.Headers) > 0 {
			fmt.Fprintf(&b, "  also ignores %s\n",
				value(strings.Join(o.Ignore.Headers, ", "), 15, width))
		}
		if len(o.Ignore.Fields) > 0 {
			fmt.Fprintf(&b, "  ignores      %s\n",
				value(strings.Join(o.Ignore.Fields, ", "), 15, width))
		}
	}

	if m.Explore != nil && m.Explore.Enabled && len(m.Explore.Goals) > 0 {
		b.WriteString("\nExplore\n")
		for _, g := range m.Explore.Goals {
			fmt.Fprintf(&b, "  %-24s as %-14s seed %s, up to %d steps\n",
				g.Name, g.Persona, g.Seed, g.Budget.Steps)
		}
	}

	if ui := m.UI; ui != nil {
		b.WriteString("\nInterface\n")
		switch {
		case !deref(ui.Enabled):
			b.WriteString("  off\n")
		case ui.Duration != "":
			fmt.Fprintf(&b, "  limit        %s\n", ui.Duration)
		default:
			fmt.Fprintf(&b, "  time         %s\n", value(DefaultUIDuration+", up to "+DefaultUILimit+" to finish page checks", 15, width))
		}
	}

	if m.AutomaticLoad() {
		b.WriteString("\nLoad\n  Short traffic test after the database checks.\n")
	} else if m.Load.Enabled {
		b.WriteString("\nLoad\n")
		fmt.Fprintf(&b, "  source       %s at %.0f%% of production rate for %s\n",
			m.Load.Source, m.Load.Scale*100, m.Load.Duration)
		if m.Load.DuringAgents {
			fmt.Fprintf(&b, "  during_agents %s\n", value("on, the load phase runs beside the agents", 15, width))
		}
	}

	if m.Diversity != nil && m.Diversity.Enabled {
		b.WriteString("\nDiversity\n")
		agents := m.Diversity.AgentsPerWorkflow
		if agents < 1 {
			agents = 1
		}
		mix := m.Diversity.Mix
		if mix == "" {
			mix = schema.MixBalanced
		}
		variance := m.Diversity.Variance
		if variance == "" {
			variance = schema.VarianceMedium
		}
		fmt.Fprintf(&b, "  agents       %d per task, %s mix, %s variance\n", agents, mix, variance)
		fmt.Fprintf(&b, "  personalities %s\n",
			value(diversityPersonalities(m.Diversity.Personalities), 15, width))
		if m.Diversity.Seed != "" {
			fmt.Fprintf(&b, "  seed         %s\n", value(m.Diversity.Seed, 15, width))
		} else {
			b.WriteString("  seed         the run id, echoed into the report\n")
		}
	}

	if m.Chaos != nil && m.Chaos.Enabled {
		b.WriteString("\nChaos\n")
		for _, f := range m.Chaos.Faults {
			fmt.Fprintf(&b, "  %-24s %s on %s, after %s, held %s\n",
				f.Name, f.Kind, faultTarget(f), f.After, f.Hold)
			if f.Process != "" {
				fmt.Fprintf(&b, "  %-24s matching %s\n", "", value(f.Process, 27, width))
			}
		}
		if cr := m.Chaos.CrashRecovery; cr != nil && cr.Enabled != nil && *cr.Enabled {
			fmt.Fprintf(&b, "  %-24s %d writers, %d commits before a fault, %s to come back\n",
				"crash recovery", cr.Writers, cr.CommitsBeforeFault, cr.RecoveryTimeout)
			if cr.SynchronousCommit != "" {
				fmt.Fprintf(&b, "  %-24s synchronous_commit %s\n", "", cr.SynchronousCommit)
			}
		}
	}
	return b.String()
}

// faultTarget names the container a fault is aimed at, the way a report names
// it.
func faultTarget(f schema.Fault) string {
	if f.Target == schema.FaultTargetService {
		return "service " + f.Service
	}
	return string(f.Target)
}

// diversityPersonalities names the selected personalities, or the whole built
// in catalogue when none is named.
func diversityPersonalities(sel []schema.Personality) string {
	if len(sel) == 0 {
		return "all ten built in, at their default weights"
	}
	ids := make([]string, 0, len(sel))
	for _, p := range sel {
		ids = append(ids, p.ID)
	}
	return strings.Join(ids, ", ")
}

// value wraps an unbounded value under the column it starts in.
func value(s string, indent, width int) string {
	return textwrap.Wrap(s, indent, width)
}

// joinDimensions renders fidelity.require, which is a list of named
// dimensions rather than the single threshold a percentage would invite.
func joinDimensions(ds []schema.FidelityDimension) string {
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = string(d)
	}
	return strings.Join(out, ", ")
}

func orNone(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

func enabledWord(b bool) string {
	if b {
		return "on"
	}
	return "off"
}

func deref(b *bool) bool { return b != nil && *b }

func formatUSD(v float64) string {
	return fmt.Sprintf("$%.2f", v)
}

// teardownWord says what actually tears an environment down.
//
// It used to print the configured list, which read as a setting in force and
// was not one: nothing anywhere reads github.teardown_on. Teardown is
// unconditional in `actions` mode, because af ci tears down whatever the
// outcome and the runner goes away regardless, and it is unconditional in the
// control plane, which never reads your manifest and so cannot honour a
// choice made in it. The `ttl` outcome does happen, and it comes from
// runtime.max_ttl, which is a different key.
//
// The configured value is still shown, because somebody who wrote a line in
// their manifest is owed the sentence that says what it did, not silence.
func teardownWord(on []string) string {
	said := strings.Join(on, ", ")
	if said == "" {
		said = "nothing"
	}
	return "always, whatever the outcome. github.teardown_on (" + said +
		") is accepted and not read; the lifetime ceiling is runtime.max_ttl"
}

func forkWord(p schema.ForkPolicy) string {
	switch p {
	case schema.ForkNever:
		return "never, no app copy is started for a fork"
	case schema.ForkAlways:
		return "always, which lets a stranger's code run with this app copy's credentials"
	default:
		return "only when a maintainer adds the antifailure:allow label"
	}
}

// Summary returns a one line description, used in the dashboard header and in
// the pull request comment.
func Summary(m *schema.Manifest) string {
	kinds := map[schema.ServiceKind]int{}
	for _, s := range m.Services {
		kinds[s.Kind]++
	}
	var parts []string
	for _, k := range []schema.ServiceKind{schema.ServiceWeb, schema.ServiceWorker, schema.ServiceCron} {
		if n := kinds[k]; n > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", n, plural(string(k), n)))
		}
	}
	if len(parts) == 0 {
		parts = append(parts, "no services")
	}
	out := fmt.Sprintf("%s: %s", m.Name, strings.Join(parts, ", "))
	if m.HasPostgres() {
		out += fmt.Sprintf(", %s database", m.Database.Provider)
	} else {
		out += ", no Postgres copy"
	}
	if n := len(m.Workflows); n > 0 {
		out += fmt.Sprintf(", %d %s", n, plural("workflow", n))
	}
	if n := len(m.TerminalWorkflows); n > 0 {
		out += fmt.Sprintf(", %d terminal %s", n, plural("workflow", n))
	}
	return out
}

func plural(s string, n int) string {
	if n == 1 {
		return s
	}
	return s + "s"
}

// Hosts returns every host the manifest mentions, sorted, which the network
// policy view and af net explain both list.
func Hosts(m *schema.Manifest) []string {
	seen := map[string]bool{}
	for _, r := range m.Egress.Rules {
		seen[r.Host] = true
	}
	for _, s := range m.Services {
		if s.Build == nil {
			continue
		}
		for _, h := range s.Build.AllowHosts {
			seen[h] = true
		}
	}
	out := make([]string, 0, len(seen))
	for h := range seen {
		out = append(out, h)
	}
	sort.Strings(out)
	return out
}

// baselineWord says which revision the oracle compares against, in words.
func baselineWord(o *schema.Oracle) string {
	ref := o.BaseRef
	if ref == "" {
		ref = "origin/HEAD, or main, or master"
	}
	if o.Baseline == schema.BaselineRef {
		return "the ref " + ref
	}
	return "the merge base with " + ref
}

// normalisedWord reports whether a class of value is compared or absorbed.
func normalisedWord(compared bool) string {
	if compared {
		return "compared exactly"
	}
	return "two well formed values are equal"
}

// coverageWord says what the route coverage block does, in the same words
// the explain page uses for the other keys. Without a minimum nothing is ever
// raised, so the sentence says so rather than naming a level that would do
// nothing.
func coverageWord(c *schema.CoveragePolicy) string {
	if c == nil {
		return "warn, no minimum"
	}
	level := string(c.Level)
	if level == "" {
		level = string(schema.PolicyWarn)
	}
	if c.MinRatio <= 0 {
		return level + ", no minimum"
	}
	return fmt.Sprintf("%s below %.0f%%", level, c.MinRatio*100)
}

// failingPolicies names every class of finding that stops a merge.
//
// Named rather than counted, because "3 policies" tells a reader nothing and
// the whole point of the block is that the answer to "why did this fail" is a
// key they can go and read.
func failingPolicies(p *schema.Policy) string {
	pairs := []struct {
		name  string
		level schema.PolicyLevel
	}{
		{"migration_failed", p.MigrationFailed},
		{"migration_rewrite", p.MigrationRewrite},
		{"rolling_compatibility", p.RollingCompatibility},
		{"migration_lint", p.MigrationLint},
		{"plan_regression", p.PlanRegression},
		{"query_regression", p.QueryRegression},
		{"load_regression", p.LoadRegression},
		{"egress_surprise", p.EgressSurprise},
		{"workflows_unverified", p.WorkflowsUnverified},
		{"check_failed", p.CheckFailed},
		{"unevaluated", p.Unevaluated},
		{"must_happen", p.MustHappen},
		{"invariant_healed", p.InvariantHealed},
		{"masking", p.Masking},
		{"cleanup", p.Cleanup},
		{"review", p.Review},
		{"service_crash", p.ServiceCrash},
	}
	var names []string
	for _, pair := range pairs {
		if pair.level == schema.PolicyFail {
			names = append(names, pair.name)
		}
	}
	// Coverage fails only with a minimum to fall below, so it is named only when
	// both are set. Without a minimum it can never stop the check.
	if c := p.Coverage; c != nil && c.Level == schema.PolicyFail && c.MinRatio > 0 {
		names = append(names, "coverage")
	}
	if len(names) == 0 {
		return "nothing; every finding is a warning"
	}
	return strings.Join(names, ", ")
}

// serviceSize is the resources block as one line, and empty where the service
// named neither.
//
// Both halves are printed together because they are one decision: a service
// capped on memory and not on CPU is a different environment from one capped
// on both, and printing only the half that was set would make the two read
// alike.
func serviceSize(s schema.Service) string {
	if s.Resources == nil {
		return ""
	}
	switch {
	case s.Resources.CPU != "" && s.Resources.Memory != "":
		return fmt.Sprintf("%s CPU, %s memory, requested and capped", s.Resources.CPU, s.Resources.Memory)
	case s.Resources.CPU != "":
		return fmt.Sprintf("%s CPU, requested and capped; memory uncapped", s.Resources.CPU)
	case s.Resources.Memory != "":
		return fmt.Sprintf("%s memory, requested and capped; CPU uncapped", s.Resources.Memory)
	}
	return ""
}

// joinRequirements renders a placement requirement as a person writes it.
//
// Sorted, so that two runs of af check on one manifest print the same line.
func joinRequirements(requires map[string]string) string {
	if len(requires) == 0 {
		return ""
	}
	out := make([]string, 0, len(requires))
	for k, v := range requires {
		out = append(out, k+"="+v)
	}
	sort.Strings(out)
	return strings.Join(out, ", ")
}

// describeTags renders what a target offers.
func describeTags(tags map[string]string) string {
	if len(tags) == 0 {
		return ", no tags"
	}
	return ", " + joinRequirements(tags)
}

// chosenTarget is the target this manifest would be placed on.
//
// The same rule placement applies, which is the first target satisfying every
// requirement, because a page that showed the list and not the choice would
// leave the reader to apply the rule themselves and get it wrong. It is
// duplicated here rather than called because the engine's version needs a
// licence and a context and this command has neither: af check explains a
// manifest, and a manifest explains the same way in both editions.
//
// Empty when nothing satisfies the requirement, which validation has already
// refused by the time anything prints, so it appears only for a manifest built
// in memory.
func chosenTarget(r *schema.Runtime) string {
	for _, t := range r.Targets {
		satisfied := true
		for k, want := range r.Requires {
			if t.TargetTags[k] != want {
				satisfied = false
				break
			}
		}
		if satisfied {
			return t.Name
		}
	}
	return ""
}

package mcp

import (
	"context"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/dbsecurity"
	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// rehearseMigrations runs the migration rehearsal for one submitted run.
//
// It is a function value so that the tool can be built against a fake in
// tests. The real one is in command.go and calls Orchestrator.RunInsights,
// which is the same code path af insights and af ci take.
type rehearseMigrations func(ctx context.Context, runID string) (insights.Full, error)

// newRehearseMigrationTool builds rehearse_migration_safety.
func newRehearseMigrationTool(p *Project, eng *Engine, run rehearseMigrations) *Tool {
	return &Tool{
		Name:  "rehearse_migration_safety",
		Title: "Test your migrations on a copy of your data",
		Description: "Run this branch's pending migrations on a temporary database made from " +
			"your safe database copy, and report what they would do. A safe database copy " +
			"(golden) is a copy of production with personal details replaced, which " +
			"passed a scan for personal data. Call it when your change adds or edits a " +
			"migration. It returns which statements were slow, which tables Postgres " +
			"rewrote, which locks were held and for how long, and which queries of the " +
			"application got a slower plan, such as one that no longer uses an index. It " +
			"also returns lint warnings based on production's table sizes. If a migration " +
			"removes or narrows something, it runs your previous release on the migrated " +
			"database and reports the tasks (workflows in antifailure.yaml) that break. " +
			"It never touches a real database and uses no production credential. The " +
			"limits come from antifailure.yaml and cannot be set from here. It takes " +
			"minutes, so it returns a run_id at once. Poll it with get_rehearsal_run. " +
			"INCONCLUSIVE means the test did not finish, so it says nothing about the " +
			"migration.",
		Input: &Schema{
			Type:     "object",
			Required: []string{"project_id"},
			Properties: map[string]*Schema{
				"project_id":      projectIDSchema(),
				"idempotency_key": idempotencyKeySchema(),
				"repository_file": {
					Type: "string", MaxLength: 1024, MinLength: 1,
					Description: "Optional. The migration file this run is about. It must be a regular " +
						"file in this checkout. It is recorded with the hash of its contents. It " +
						"does not choose what runs: every pending migration is tested, in order.",
				},
				"hypothesis": {
					Type: "string", MaxLength: 2000,
					Description: "Optional. What you expect this migration to do, in your own words. It is " +
						"saved with the run. It does not change what is measured.",
				},
			},
		},
		Handler: func(_ context.Context, call *Call, args map[string]any) (any, *Fault) {
			if fault := p.checkAssertion(args); fault != nil {
				return nil, fault
			}

			// Resolved at submission rather than inside the experiment, so a
			// bad path is refused immediately with a useful message instead of
			// being reported minutes later as a failed run.
			var file *CheckedFile
			if raw, ok := args["repository_file"].(string); ok && raw != "" {
				var fault *Fault
				file, fault = resolveInRoot(p.Root, raw)
				if fault != nil {
					return nil, fault
				}
			}
			hypothesis, _ := args["hypothesis"].(string)

			return eng.Submit(call, "rehearse_migration_safety", args,
				func(ctx context.Context, runID string) (string, *ResultBody, *Fault) {
					return runMigrationRehearsal(ctx, p, eng, run, runID, file, hypothesis)
				})
		},
	}
}

func runMigrationRehearsal(
	ctx context.Context, p *Project, eng *Engine, run rehearseMigrations,
	runID string, file *CheckedFile, hypothesis string,
) (string, *ResultBody, *Fault) {
	if eng.Cancelled(ctx, runID) {
		return "", nil, faultf(FaultRunNotCancellable, "This run was cancelled before it started.")
	}
	eng.Phase(ctx, runID, "testing the migrations on a temporary database made from your safe "+
		"copy")

	at := checkedOut(ctx, p.Root)
	full, err := run(ctx, runID)
	at = at.through(checkedOut(ctx, p.Root))
	// Asked after the run, so a change while it was going counts too.
	old := p.settingsChanged()
	if err != nil {
		// The rehearsal could not be performed. That is not evidence about the
		// migration, so it is a failed run and its verdict is INCONCLUSIVE.
		// Reporting it as a pass because nothing was found would be the
		// monitoring failure this system exists to refuse.
		return "", nil, &Fault{
			Code: FaultSafetyUnavailable,
			Detail: "The migrations could not be tested, so this says nothing about them. The " +
				"test needs a running app copy, started with af up, and a safe database " +
				"copy to make the temporary database from.",
			Retryable: true,
			wrapped:   err,
		}
	}

	eng.Phase(ctx, runID, "checking what the test found")

	// The deterministic evaluator, with the project's own thresholds. This is
	// the same call af ci makes, so a verdict here and a verdict in CI cannot
	// disagree about the same migration.
	full = full.Measured()
	findings, migration := gate.MigrationFindings(full, p.Gate)
	page, withheld := safeFindings(findings, migration)

	body := &ResultBody{
		Findings: page,
		Metrics:  migrationMetrics(full, migration, p.Gate),
		Evidence: migrationEvidence(full, migration, file),
		Security: securityOfRehearsal(at.readFrom(ctx, p.Root, filesRead(p, full, old)), full, findings),
	}
	body.Security.Migrations, body.Security.Folders = migrationsRead(full)
	body.Security.OldSettings = old
	body.Security.Edited = body.Security.Edited || old
	if doc := safeMigration(migration); doc != nil {
		doc.PreviousRelease = describePreviousRelease(full.Rolling)
		body.Detail = doc
	}

	native := nativeVerdict(full, findings)
	body.Summary = migrationSummary(full, migration, findings, native, withheld, file, hypothesis)
	if old {
		// A fault that was found stays a fault. Nothing else is an answer, because
		// the settings say which migrations there are.
		if native != report.VerdictFail {
			native = report.VerdictUnverified
		}
		body.Summary = oldSettings + " " + body.Summary
	}
	return native, body, nil
}

// oldSettings is what an agent has to do when the server still has the settings it
// started with.
const oldSettings = "antifailure.yaml changed after this server started, so this run used the old " +
	"settings and may have read other migrations than the project has now. Restart the server, then " +
	"run the check again."

// filesRead are the files a rehearsal depends on, with what it read: the
// migrations, and the settings that say where they are. Old settings are reported
// by themselves, with something else to do about them.
func filesRead(p *Project, full insights.Full, old bool) map[string]string {
	files := migrationFiles(full)
	if p.ManifestPath != "" && !old {
		files[filepath.Base(p.ManifestPath)] = string(p.settings)
	}
	return files
}

// migrationsRead is how many migrations were read, and the folders they are in.
func migrationsRead(full insights.Full) (int, []string) {
	if full.Rehearsal == nil {
		return 0, nil
	}
	var folders []string
	for _, m := range full.Rehearsal.Pending {
		if folder := path.Dir(filepath.ToSlash(m.Path)); m.Path != "" && !slices.Contains(folders, folder) {
			folders = append(folders, folder)
		}
	}
	named, total := checkedFiles(folders)
	if len(named) != total {
		named = nil
	}
	return len(full.Rehearsal.Pending), named
}

// saysMigrationsRead tells an agent what was read, so that it can see when the
// migration it wrote is not among them.
func saysMigrationsRead(n int, folders []string) string {
	if n == 0 {
		return "Read no pending migration."
	}
	named, total := checkedFiles(folders)
	in := ""
	if i := slices.Index(named, "."); i >= 0 {
		named[i] = "the project's own folder"
	}
	if len(named) > 0 {
		in = " in " + strings.Join(named, ", ")
	}
	if more := total - len(named); more > 0 && in != "" {
		in += fmt.Sprintf(" and %d more %s", more, plural(more, "folder", "folders"))
	}
	return fmt.Sprintf("Read %d pending %s%s, and no other.", n, plural(n, "migration", "migrations"), in)
}

// migrationFiles are the files the rehearsal read, with what it read.
func migrationFiles(full insights.Full) map[string]string {
	files := map[string]string{}
	if full.Rehearsal != nil {
		for _, m := range full.Rehearsal.Pending {
			files[m.Path] = m.SQL
		}
	}
	return files
}

// securityOfRehearsal records what a rehearsal did for security. It reads the
// pending migrations for one family, db_security, and it looks at no other.
func securityOfRehearsal(at codeState, full insights.Full, findings []report.Finding) *securityRecord {
	why := ""
	switch r := full.Rehearsal; {
	case r == nil || full.IsBlocked() || r.Unseen || r.External:
		why = gapNotRead
	case len(r.Pending) == 0:
		why = gapNoMigration
	case slices.ContainsFunc(r.Pending, func(m insights.Migration) bool { return strings.TrimSpace(m.SQL) == "" }):
		// A tool whose files are not SQL. The rules read statements.
		why = gapNotRead
	}
	if why != "" {
		return newSecurityRecord(at, nil, []familyGap{{dbsecurity.Name, why}}, findings)
	}
	return newSecurityRecord(at, []string{dbsecurity.Name}, nil, findings)
}

// nativeVerdict maps the rehearsal onto the engine's own vocabulary.
//
// It does not call report.Run.Verdict, and that is deliberate rather than
// laziness. Verdict is written for a whole CI run and answers "blocked" when
// there are no workflows, which is correct there and wrong here: a rehearsal
// has no workflows by design. What is reused instead is Counts, which is the
// rule Verdict itself applies to findings, so the ranking is shared even
// though the shape of the run is not.
func nativeVerdict(full insights.Full, findings []report.Finding) string {
	if full.Rehearsal != nil && full.Rehearsal.Interrupted != "" {
		if (report.Run{Findings: findings}).Answer().MayMerge == report.MayMergeNo {
			return report.VerdictFail
		}
		return report.VerdictUnverified
	}
	if full.Rehearsal == nil || full.IsBlocked() {
		// Nothing was rehearsed. Every other field may be populated and none
		// of it is evidence about the migrations, so this is unverified
		// rather than a pass with no findings.
		//
		// IsBlocked catches the case a nil check cannot see: a rehearsal that
		// RAN against a repository where discovery found no migration tool.
		// It times nothing, lints nothing and produces no findings, so the
		// counts below are all zero and the verdict was pass. That is the same
		// defect the CLI's summary line had, reached through a different door,
		// and fixing one without the other would leave an agent being told
		// PASS about migrations nobody looked at.
		return report.VerdictUnverified
	}
	fail, warn := report.Run{Findings: findings}.Counts()
	switch {
	case fail > 0:
		return report.VerdictFail
	case slices.ContainsFunc(findings, func(f report.Finding) bool { return f.NotChecked }):
		// A warning alone is a PASS here, and this one says that nobody looked.
		return report.VerdictUnverified
	case warn > 0:
		return report.VerdictWarn
	default:
		return report.VerdictPass
	}
}

func migrationMetrics(full insights.Full, m *report.Migration, p report.Policy) []Metric {
	if m == nil {
		return nil
	}
	out := []Metric{
		{Name: "migration_total_ms", Value: m.TotalMS, Unit: "ms"},
	}
	if m.PendingCount() != nil {
		out = append(out, Metric{Name: "pending_migrations", Value: float64(m.Pending), Unit: "migrations"})
	}
	// The worst lock is the measurement the verdict most often turns on, so
	// it is reported against the manifest's own threshold rather than left
	// for a caller to compare by hand.
	_, worst := longestLock(full, m)
	unseen := full.Rehearsal != nil && full.Rehearsal.LocksNotObserved
	failMS := p.LockFailMS
	out = append(out, Metric{
		Name: "longest_lock_held_ms", Value: worst, Unit: "ms",
		Threshold: &failMS, Breached: worst >= p.LockFailMS,
		// A lock seen only before a COMMIT has no length, and 0 is not one.
		NotObserved: unseen || (worst == 0 && full.Rehearsal != nil && len(full.Rehearsal.Locks) > 0),
	})
	if full.Rehearsal != nil {
		out = append(out, Metric{
			Name: "lint_findings", Value: float64(len(full.Rehearsal.Lint)), Unit: "findings",
		})
		out = append(out, Metric{
			Name: "tables_locked", Value: float64(len(full.Rehearsal.Locks)), Unit: "tables",
			NotObserved: unseen,
		})
	}
	return out
}

// longestLock is the longest lock the rehearsal saw, and on which table.
//
// Every lock it saw, not the ones the report lists. The report leaves out a
// lock under the project's warn threshold that nothing waited on, which is
// right for a list of things to look at and wrong for a measurement.
func longestLock(full insights.Full, m *report.Migration) (string, float64) {
	var table string
	var worst float64
	consider := func(t string, ms float64) {
		if ms > worst {
			table, worst = t, ms
		}
	}
	if full.Rehearsal != nil {
		if full.Rehearsal.Waits != nil {
			// A lock that stops nobody is not one to measure here.
			for _, w := range full.Rehearsal.Waits {
				if w.Stops != insights.StopsRows {
					consider(w.Table, w.HeldMS)
				}
			}
			return table, worst
		}
		for _, l := range full.Rehearsal.Locks {
			consider(l.Table, l.HeldMS)
		}
	}
	for _, l := range m.Locks {
		consider(l.Table, l.HeldMS)
	}
	return table, worst
}

// migrationEvidence points at where the detail lives, and never carries it.
func migrationEvidence(full insights.Full, m *report.Migration, file *CheckedFile) []Evidence {
	var out []Evidence
	if file != nil && matching(migrationFile, file.Rel) != "" {
		out = append(out, Evidence{
			URI: "repo://" + file.Rel, Kind: "migration_file",
			Note: fmt.Sprintf(
				"The file this run was submitted about, sha256 %s. Its contents are not shown "+
					"in this result.", file.SHA256),
		})
	}
	out = append(out, Evidence{
		URI: "af://insights", Kind: "command",
		Note: "Run af insights for the full test, with the text of the statements, which this " +
			"result leaves out.",
	})
	if m != nil && len(m.Locks) > 0 {
		out = append(out, Evidence{
			URI: "af://insights#locks", Kind: "command",
			Note: fmt.Sprintf("%d tables were locked during the test.", len(m.Locks)),
		})
	}
	if full.Rehearsal != nil && len(full.Rehearsal.Statements) > 0 {
		out = append(out, Evidence{
			URI: "af://insights#statements", Kind: "command",
			Note: fmt.Sprintf("%d statements ran, and each one was timed.",
				len(full.Rehearsal.Statements)),
		})
	}
	return out
}

func migrationSummary(
	full insights.Full, m *report.Migration, findings []report.Finding,
	native string, withheld int, file *CheckedFile, hypothesis string,
) string {
	var b strings.Builder

	if m != nil && m.Skipped > 0 {
		fmt.Fprintf(&b, "%d migration %s not checked. ", m.Skipped, plural(m.Skipped, "file was", "files were"))
	}
	if full.Rehearsal == nil {
		b.WriteString("The migrations were not tested, so this says nothing about them. ")
		for _, note := range full.Missing {
			fmt.Fprintf(&b, "%s ", neutralize(note, 300))
		}
		if len(full.Off) > 0 {
			fmt.Fprintf(&b, "Turned off in antifailure.yaml: %s. ",
				neutralize(strings.Join(full.Off, ", "), 200))
		}
		return strings.TrimSpace(b.String())
	}

	if stop := full.Rehearsal.Interrupted; stop != "" {
		cause, fix := full.Rehearsal.InterruptionAdvice()
		if native == report.VerdictFail {
			b.WriteString("A measured problem stops the merge. ")
		} else {
			b.WriteString("Could not tell whether the migration works. ")
		}
		b.WriteString(cause + " " + fix + " ")
	} else if full.Rehearsal.External {
		b.WriteString("The number of pending files was unknown. ")
	} else {
		fmt.Fprintf(&b, "Tested %d pending %s on a temporary database made from your safe "+
			"database copy. They took %.0fms in total. ",
			m.Pending, plural(m.Pending, "migration", "migrations"), m.TotalMS)
	}
	if !full.Rehearsal.External {
		b.WriteString(saysMigrationsRead(migrationsRead(full)) + " ")
	}

	if worstTable, worst := longestLock(full, m); worstTable != "" {
		// Checked as a name, not only cleaned of control characters. The lock
		// sampler reads relation names out of the catalogue, where a quoted
		// name can be a sentence with spaces in it, and cleaning a sentence
		// leaves a sentence. The summary comes before the findings and the
		// locks list in a result, so a name repeated here would undo the
		// withholding both of them already do.
		table, _ := safeIdentifier(worstTable)
		fmt.Fprintf(&b, "The longest lock was held on %s for at least %.0fms. ", table, worst)
	} else if n := len(full.Rehearsal.Locks); n > 0 && full.Rehearsal.Waits != nil {
		fmt.Fprintf(&b, "%d %s locked, and no wait was long enough to measure. ", n, plural(n, "table was", "tables were"))
	} else if n > 0 {
		fmt.Fprintf(&b, "%d %s locked, but not seen long enough to measure. ", n, plural(n, "table was", "tables were"))
	} else if full.Rehearsal.LocksNotObserved {
		b.WriteString("No lock was seen. That does not mean that there was none, because " +
			"nothing could watch these migrations run. The notes say why. ")
	}

	if full.Rehearsal.Interrupted != "" {
		return strings.TrimSpace(b.String())
	}
	fail, warn := report.Run{Findings: findings}.Counts()
	switch {
	case fail > 0:
		fmt.Fprintf(&b, "%d %s stop a merge under this project's policy and %d %s reported only. ",
			fail, plural(fail, "finding", "findings"), warn, plural(warn, "is", "are"))
	case warn > 0:
		fmt.Fprintf(&b, "Nothing stops a merge. %d %s reported for attention. ",
			warn, plural(warn, "finding is", "findings are"))
	default:
		b.WriteString("Nothing that the project's policy counts as a problem. ")
	}

	for _, f := range findings {
		if f.Rule == gate.RuleMigrationNotChecked && f.Count == 1 {
			continue
		}
		if f.NotChecked {
			words, _ := wordsForMigration(f.Rule)
			fmt.Fprintf(&b, "%s Until somebody has, this is no pass. ", words.says)
		}
	}

	if withheld > 0 {
		fmt.Fprintf(&b,
			"The details of %d %s are left out, because they can quote text from the branch, "+
				"and that text is not trusted. Read them with af insights. ",
			withheld, plural(withheld, "finding", "findings"))
	}
	if file != nil && matching(migrationFile, file.Rel) != "" {
		fmt.Fprintf(&b, "This run is about %s at sha256 %s. ", file.Rel, short(file.SHA256))
	}
	if hypothesis != "" {
		// Echoed back neutralised, and labelled as the caller's own words so
		// that nothing in it reads as a finding this server made.
		fmt.Fprintf(&b, "What you said you expected, which nothing checked: %q.",
			neutralize(hypothesis, 500))
	}
	return strings.TrimSpace(b.String())
}

// plural picks the noun.
func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// short abbreviates a hash for prose. The full one is in the evidence.
func short(sum string) string {
	if len(sum) > 12 {
		return sum[:12]
	}
	return sum
}

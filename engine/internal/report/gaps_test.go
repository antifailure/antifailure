package report

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/runnerpath"
)

func good() Run { return Run{Workflows: []Workflow{{Name: "a", Verdict: VerdictPass}}} }

func TestVisitorsOnlyIsALimitUntilATaskNeedsAUser(t *testing.T) {
	r := good()
	r.AccessNotTested = &AccessNotTested{Block: "security:"}
	r.VisitorsOnly()
	r.VisitorsOnly()
	require.Equal(t, ready, r.readiness())
	require.Contains(t, r.Answer().Because, "visitors only")
	above, below, _ := strings.Cut(r.Markdown(), "**Normal limits of this run**")
	require.NotContains(t, above, "AF-DB-022")
	require.Contains(t, below, "auth.table")
	require.Contains(t, below, "login: none")
	require.NotContains(t, below, "security:")
	require.Equal(t, 1, strings.Count(below, "AF-DB-022"))

	for _, name := range []string{"orders", "settings"} {
		r.Workflows = append(r.Workflows, Workflow{Name: name, Verdict: VerdictBlocked, Detail: NoUsersTable})
	}
	require.Equal(t, couldNotTell, r.readiness())
	above, _, _ = strings.Cut(r.Markdown(), "<details>")
	require.Contains(t, above, "Nothing behind sign-in was checked")
	require.Equal(t, 1, strings.Count(r.Markdown(), "AF-DB-022"))
}

func with(change func(*Run)) Run {
	r := good()
	change(&r)
	return r
}

// One row for each kind of gap, and what it does to the first line. The answer
// and the counts are read from the same list, so each row checks both.
func TestEveryGapHasARow(t *testing.T) {
	t.Parallel()
	rows := []struct {
		kind    gapKind
		answer  readiness
		run     Run
		counted string
	}{
		{gapSkipped, couldNotTell, with(func(r *Run) { r.Skipped = "a fork" }), "everything, because this run was refused before it started"},
		{gapStopped, couldNotTell, with(func(r *Run) { r.Stopped = "boom" }), "everything that needs your app running"},
		{gapUnfinished, couldNotTell, with(func(r *Run) {
			r.Unfinished = []Unfinished{{Check: "Every page at phone width", Reason: "time ran out"}}
		}), "1 check that did not finish"},
		{gapNotCompared, couldNotTell, with(func(r *Run) {
			r.Unfinished = []Unfinished{{Check: ComparisonNotMade, Reason: "the change touches the manifest"}}
		}), "the comparison with the target branch"},
		{gapNeverRan, couldNotTell, with(func(r *Run) { r.Declared = 3 }), "2 tasks that never ran"},
		{gapNoWorkflow, couldNotTell, Run{}, "your app, because no task ran"},
		{gapWorkflow, couldNotTell, with(func(r *Run) { r.Workflows = append(r.Workflows, Workflow{Name: "b", Verdict: "blocked"}) }), "1 task that did not reach an answer"},
		{gapFlaky, couldNotTell, Run{Workflows: []Workflow{{Name: "b", Verdict: "flaky"}}}, "whether any task passes every time"},
		{gapFlaky, couldNotTell, with(func(r *Run) { r.Workflows = append(r.Workflows, Workflow{Name: "b", Verdict: "flaky"}) }), "whether 1 task passes every time"},
		{gapCheck, couldNotTell, with(func(r *Run) { r.Checks = []Check{{Name: "types", Verdict: "blocked"}} }), "1 check that could not be run"},
		{gapInvariant, couldNotTell, with(func(r *Run) { r.Invariants = []Invariant{{Name: "i", Error: "refused"}} }), "1 data rule that could not be checked"},
		{gapLoad, couldNotTell, with(func(r *Run) { r.Load = &Load{Sent: 4, Unavailable: "interrupted"} }), "how your app behaves under load"},
		{gapExploration, couldNotTell, with(func(r *Run) { r.Exploration = &Exploration{Declared: []string{"g"}} }), "all of the exploration"},
		{gapMasking, couldNotTell, with(func(r *Run) { r.Verification = &Verification{Unavailable: "no branch"} }), "whether personal data was replaced"},
		{gapChaos, couldNotTell, with(func(r *Run) { r.Chaos = &Chaos{Skipped: "no docker"} }), "recovery from a fault"},
		{gapFault, couldNotTell, with(func(r *Run) { r.Chaos = &Chaos{Faults: []ChaosFault{{Name: "f", Error: "refused"}}} }), "1 fault that did not finish"},
		{gapFinding, couldNotTell, with(func(r *Run) {
			r.Findings = []Finding{{Rule: "security.secret_exposure.not_checked", Level: LevelWarn, Title: "Some files were not checked."}}
		}), "1 finding that says something could not be checked"},
		{gapNote, couldNotTell, with(func(r *Run) { r.Notes = []string{"the security access probe could not run"} }), "1 other check that did not run"},
		{gapOldRunner, couldNotTell, with(func(r *Run) { r.Notes = []string{runnerpath.OldNote + ". It is old."} }), "the browser checks of this af, because another runner was used"},

		{gapExpectedNote, ready, with(func(r *Run) { r.Notes = []string{"no baseline, so query counts are not compared. Save one"} }), "**Normal limits:** 1, listed below"},
		{gapExpectedChecks, ready, with(func(r *Run) {
			r.Findings = []Finding{{Rule: "chaos.integrity.checksums_off", Level: LevelWarn, Title: "Checksums are off."}}
		}), "1 warning"},
		{gapRoutes, ready, with(func(r *Run) { r.Coverage = &coverage.Report{Total: 5, Exercised: 2} }), "**Normal limits:** 3 of 5 routes were not opened"},
		{gapAccess, ready, with(func(r *Run) {
			r.AccessNotTested = &AccessNotTested{Block: "security:\n  access:\n"}
		}), "**Normal limits:** access between users was not tested"},
	}
	covered := map[gapKind]bool{}
	for _, row := range rows {
		covered[row.kind] = true
		got := row.run.gaps()
		require.Len(t, got, 1, "%s: a row has to hold its own gap and no other", row.kind)
		require.Equal(t, row.kind, got[0].kind)
		require.Equal(t, row.answer, row.run.readiness(), "%s", row.kind)
		require.Equal(t, row.answer == ready, gapRules[row.kind].expected, "%s", row.kind)
		require.NotEmpty(t, gapRules[row.kind].why, "%s has no reason written down", row.kind)
		tally := row.run.tally()
		require.Contains(t, tally, row.counted+".", "%s", row.kind)
		require.Equal(t, row.answer == couldNotTell, strings.Contains(tally, "**Not checked:** "+row.counted+"."), "%s", row.kind)
		require.Equal(t, row.answer == ready, strings.Contains(tally, "Every check that was meant to run has an answer."), "%s", row.kind)
		if g := got[0]; g.line != "" {
			above, under, _ := strings.Cut(row.run.Markdown(), "<details>")
			require.Equal(t, row.answer == couldNotTell, strings.Contains(above, g.line), "%s above the fold", row.kind)
			require.Equal(t, row.answer == ready, strings.Contains(under, "- "+g.line), "%s under the fold", row.kind)
		} else if g.finding != nil {
			above, under, _ := strings.Cut(row.run.Markdown(), "<details>")
			require.Equal(t, row.answer == couldNotTell, strings.Contains(above, g.finding.Title), "%s above the fold", row.kind)
			require.Equal(t, row.answer == ready, strings.Contains(under, g.finding.Title), "%s under the fold", row.kind)
		}
	}
	for kind := range gapRules {
		require.True(t, covered[kind], "%s has a rule and no row here", kind)
	}
	src, err := os.ReadFile("gaps.go")
	require.NoError(t, err)
	kinds := regexp.MustCompile(`(?m)^\tgap\w+\s+gapKind = "`).FindAll(src, -1)
	require.Len(t, kinds, len(gapRules), "a kind of gap has no rule")
}

// A gap somebody adds without deciding must not let the report say ready.
func TestAGapNobodySortedIsNotExpected(t *testing.T) {
	t.Parallel()
	require.False(t, gap{kind: "something new"}.expected())
	require.False(t, gap{}.expected())
}

// Each expected note is matched by words the engine writes somewhere, or the
// entry excuses nothing and every run of that kind says could not tell.
func TestEveryExpectedNoteIsOneTheEngineWrites(t *testing.T) {
	t.Parallel()
	require.Greater(t, len(expectedNotes), 20)
	samples := []struct{ note, file, words string }{
		{"read by the code review with the 40 lines around each added line, because the file is large: a.go", "../review/review.go", "read by the code review with the %d lines around each added line, because the file is large: %s"},
		{"no baseline, so query counts are not compared. Save one on the base branch", "../cli/ci.go", "no baseline, so query counts are not compared."},
		{"both versions ran with the settings of this change, so the query counts do not show what a new setting adds: x", "../cli/ciqueries.go", "both versions ran with the settings of this change, so the query counts do not show what a "},
		{"1 statement this run shows could not be compared: the baseline", "../insights/run.go", "%s this run shows could not be compared: "},
		{"2 statements reported as new may have run before and cost more now", "../insights/run.go", "%s reported as new may have run before"},
		{"the base and this change are the same commit, so there was no difference in side effects", "../cli/security.go", "the base and this change are the same commit"},
		{"every lock timing here was measured against this branch's own row counts, and", "../insights/volume.go", "every lock timing here was measured against this branch's own row counts"},
		{"the locks held on public.orders for 3.1s could not be put against production's row count, because", "../insights/volume.go", "the locks held on %s for %s could not be put against production's "},
		{"27 old migrations were left out: the base branch", "../insights/shipped.go", "%d old %s left out: "},
		{"every migration counts as new on this empty copy, because the base branch could not be read: git", "../insights/shipped.go", "every migration counts as new on this empty copy, because the base branch could not be read: "},
		{"no ledger table was found on the branch under a or b, so", "../insights/rehearsal.go", "no ledger table was found on the branch under "},
		{"what undoes a migration was not run, because a deploy does not run it either", "../insights/plaindir.go", "what undoes a migration was not run, because a deploy does not run it either"},
		{"pg_locks was not read for up to 420ms at a time, so a lock may have been held", "../insights/rehearsal.go", "pg_locks was not read for up to "},
		{"production stops a statement after 15s, and only schema changes could be timed one by one. The migration command spent 40.0s on", "../insights/productionlimit.go", "production stops a statement after %s, and only schema changes could be timed one by one. "},
		{"no lock was seen in 7 reads of pg_locks while these migrations ran", "../insights/rehearsal.go", "no lock was seen in %d %s of pg_locks while "},
		{"The number of pending files was unknown.", "../gate/migration.go", "The number of pending files was unknown."},
		{"Without SQL migration files, we could not count pending files, check for edits to applied files or check the SQL before it ran.", "../insights/migrations.go", "Without SQL migration files, we could not count pending files"},
		{"the previous release was not run on the migrated database: this change adds nothing that could break the previous release", "../env/insights.go", "this change adds nothing that could break the previous release"},
		{"Rails migrations are Ruby and only", "../insights/migrations.go", "Rails migrations are Ruby"},
		{"Django migrations are Python and only", "../insights/migrations.go", "Django migrations are Python"},
		{"Alembic revisions are Python, so", "../insights/migrations.go", "Alembic revisions are Python"},
		{"Knex migrations are JavaScript, so", "../insights/migrations.go", "Knex migrations are JavaScript"},
		{"the previous release was not run on the migrated database: these migrations only add things", "../env/insights.go", "these migrations only add things"},
		{"the previous release was not run on the migrated database: the previous release already has every migration", "../gate/migration.go", "the previous release was not run on the migrated database: "},
		{"the previous release works on the migrated database, and these workflows gave no answer there: pay", "../gate/migration.go", "the previous release works on the migrated database, and these workflows gave no answer there: "},
		{"The previous release passed the rolling deploy check.", "../gate/migration.go", "The previous release passed the rolling deploy check."},
		{"Only pages without sign-in were checked on the previous release.", "../insights/rolling.go", "Only pages without sign-in were checked on the previous release."},
		{"turned off in the manifest: the plan diff", "../gate/migration.go", "turned off in the manifest: "},
		{"the database checks did not run, because insights.enabled is false", "../cli/ci.go", "the database checks did not run, because insights.enabled is false"},
		{"the plan diff had nothing to compare: migration rehearsal is off, so", "../insights/run.go", "the plan diff had nothing to compare: migration rehearsal is off"},
		{"No migrations were found and this change touches none, so the migration checks had nothing to test.", "../insights/paths.go", "No migrations were found and this change touches none, "},
		{"the migrations were not rehearsed, because --no-rehearsal was given", "../env/insights.go", "the migrations were not rehearsed, because --no-rehearsal was given"},
		{"not read by the code review, because the name says test: a_test.go", "../env/leftout.go", "not read by the code review, because the name says test"},
		{"not read by the code review, because the change is large and source in a folder of tests or documents comes last: test/a.go", "../review/review.go", "not read by the code review, because the change is large and source in a folder of tests or documents comes last"},
		{"not read by the code review; the project accepts that for this file: gen/a.go", "../review/review.go", "not read by the code review; the project accepts that for this file: "},
		{"the code review asked the model in 3 parts, each a call of its own, because the change is large", "../review/review.go", "the code review asked the model in %d parts, each a call of its own, because the change is large"},
		{"not read, because change.rules on the base branch accepts it as it comes: vendor/x", "../env/leftout.go", "not read, because change.rules on the base branch accepts it as it comes"},
		{"of a very large changed file at most the new lines were searched for secrets, so one that it has: a.go", "../review/review.go", "of a very large changed file at most the new lines were searched for secrets, "},
		{"links to files that the checks read when they change: bin/run.sh to server/app.py", "../env/leftout.go", "links to files that the checks read when they change"},
		{"code review skipped: no model key configured. Set one", "../cli/review.go", "code review skipped: no model key configured"},
		{"the code reviewer's model returned findings that were left out: 2 sat on a line the change did not add", "../review/review.go", "the code reviewer's model returned findings that were left out: "},
		{`the authz security family was not run: this edition does not license "x".`, "../cli/security.go", "the %s security family was not run: this edition does not license "},
		{"Interface: 20 screens, 108 flows", "../uiinspect/uiinspect.go", "%s: %d screens, "},
		{"Interface of my-site: 20 screens, 108 flows", "../uiinspect/uiinspect.go", `"Interface of " + r.Service`},
		{"Interface: still loading after 30 seconds, so not measured: /rules in the dark.", "../uiinspect/surface.go", "till loading after 30 seconds, so not measured: "},
		{"Interface of my-site: still loading after 30 seconds, so not measured: /rules in the dark.", "../uiinspect/surface.go", "till loading after 30 seconds, so not measured: "},
		{"The pages of site were not opened: the change does not reach it.", "../uiinspect/apps.go", `"the change does not reach it"`},
		{"The pages of site were not opened: every changed file belongs elsewhere or is in no image.", "../uiinspect/apps.go", `"every changed file belongs elsewhere or is in no image"`},
		{"The pages of site were not opened: no page of it could be listed, and its address answers with data.", "../uiinspect/apps.go", `"no page of it could be listed, and its address answers with data"`},
		{"The pages of site were not opened: no page of it was found in the code.", "../env/ui_apps.go", "The pages of %s were not opened: %s."},
		{"Interface: / answers with application/json rather than a page, so there is no interface to inspect.", "../../../runner/src/ui/start.ts", "rather than a page, so there is no interface to inspect."},
		{"personalities: 4 built in used across the run", "../env/test.go", "personalities: %d built in used"},
		{"The pages were not compared with the version before this change. This change and the base branch are the same commit.", "../cli/cisamepages.go", `"This change and the base branch are the same commit."`},
		{"The pages were not compared with the version before this change. The version before this change would have run with other settings: x.", "../cli/cisamepages.go", `"The version before this change would have run with other settings: "`},
		{"Pages compared with the version before this change, over the same data: 4.", "../cli/cisamepages.go", "Pages compared with the version before this change, over the same data: "},
		{"Pages not measured, because no safe read-only page was available.", "../cli/pagecompare.go", "Pages not measured, because "},
		{"Pages not measured, because this run includes faults, which only hit the new copy.", "../cli/phasechoices.go", "this run includes faults, which only hit the new copy"},
		{"Pages not measured, because too little time was left (89 seconds, 90 needed).", "../cli/pagecompare.go", "too little time was left (%d seconds, %d needed)"},
		{"load ran at the same time as the agents, so speed", "../cli/ciload.go", "load ran at the same time as the agents, "},
		{"a model invented 2 responses outside any workflow's run, for x", "../env/test.go", "a model invented %d responses outside any workflow's run"},
		{"the run's recordings stayed on this machine: this organization", "../env/evidence.go", "the run's recordings stayed on this machine"},
		{"the trace for sign-in was not uploaded: refused", "../env/evidence.go", "the %s for %s was not uploaded: "},
		{"the remaining recordings were not sent, because", "../env/evidence.go", "the remaining recordings were not sent, "},
		{"these services run a published image, and nothing here says that this repository makes it: mail (axllent/mailpit:1)", "../env/notbuilt.go", "these services run a published image, and nothing here says that this repository makes it: "},
		{"uploaded 57 recording(s) for 19 workflow(s), 41 MB, to the control plane", "../env/evidence.go", "uploaded %d recording(s) for %d workflow(s), "},
		{"the storage for recordings is full, so 6 of 6 stayed on the machine that ran this: This organization keeps at most 256 MiB of artifacts", "../env/evidence.go", "the storage for recordings is full"},
		{"there is no more room for recordings of workflows that passed, so 6 of 9 stayed on the machine that ran this: Recordings", "../env/evidence.go", "there is no more room for recordings of workflows that passed"},
		{"the run's recordings stayed on this machine, because this pull request comes from a fork", "../env/evidence.go", "the run's recordings stayed on this machine, because this pull request comes from a fork"},
		{"the run's recordings stayed on this machine, because the pull request's event could not be read: x", "../env/evidence.go", "the run's recordings stayed on this machine, because the pull request's event "},
		{"the run's recordings were not uploaded: its artifacts directory could not be read", "../env/evidence.go", "the run's recordings were not uploaded: "},
		{"1 value that looks like a secret was hidden from the code reviewer's model, at a.go:4. It", "../review/hide.go", " hidden from the code reviewer's model, at "},
		{"2 values that look like secrets were hidden from the code reviewer's model, at a.go:4, b.go:1. It", "../review/hide.go", "%d values that look like secrets were"},
		{"3 lines of a_test.go from line 7 were hidden as a key and were not reviewed", "../review/hide.go", "%s %s hidden as a key and %s not reviewed"},
		{"the value of DB_URL could not be looked up, so it was not known when secrets were hidden from the code reviewer's model", "../env/change.go", " could not be looked up, so it was not known when secrets "},
		{"the value of PIN is too short to be looked for, so it may not have been hidden from the code reviewer's model", "../env/change.go", " is too short to be looked for, so it may not have been hidden "},
		{"files made to hold secrets are not shown to the code reviewer's model, so these were not reviewed: .env", "../review/hide.go", "files made to hold secrets are not shown to the code reviewer's model, "},
		{"the names in src/gen.ts were hidden from the model that made up answers, because", "../env/synthnames.go", " were hidden from the model that made up answers, because"},
		{"Not looked at, which policy.unevaluated accepts. The log", "../servicehealth/findings.go", "Not looked at, which policy.unevaluated accepts. "},
		{"Nothing watched the services for crashes after the security checks, because", "../cli/ciservices.go", "Nothing watched the services for crashes after the security checks"},
		{"The worker service ended with exit code 0 after 3s. It ended on the base", "../servicehealth/findings.go", "The %s service ended with exit code 0 after %s. "},
		{"the drafted manifest assumed db: postgres", "../cli/draft.go", "the drafted manifest assumed "},
		{"drafted checks, no environment will be brought up: the", "../cli/draft.go", "drafted checks, no environment will be brought up"},
		{"Known vulnerabilities: 1 accepted in antifailure-advisories.yaml.", "../advisories/advisories.go", "Known vulnerabilities: "},
		{"Cloud setup files that could not be read: main.bicep. Helm", "../cloudchange/cloudchange.go", "Cloud setup files that could not be read: "},
		{"Antifailure has no supply chain rules for these files yet: go.mod changed", "../supply/files.go", "Antifailure has no supply chain rules for these files yet: "},
		{"Keys marked as made up for a test: 2, at a.ts:1", "../credentials/credentials.go", "Keys marked as made up for a test: "},
		{"Git LFS pointers read: 3. The files", "../credentials/credentials.go", "Git LFS pointers read: "},
		{"the database af-db-shop was started by an older af, with a password that is public. Other", "../db/docker/password.go", " was started by an older af, "},
		{"the MySQL server af-mysql was started by an older af, with a password that is public. Other", "../datastore/access.go", "the %s server %s was started by an older af, "},
		{"the ClickHouse server af-clickhouse was started by an older af, with a password that is public. Other", "../datastore/access.go", "the %s server %s was started by an older af, "},
		{"the ClickHouse server af-clickhouse was started by an older af, without a limit on the kinds of table. An", "../datastore/access.go", "the ClickHouse server %s was started by an older af, without a limit on the kinds of table. "},
		{"access between users was not tested without setup: No", "../cli/ciothers.go", "access between users was not tested without setup: "},
		{"2 kinds of address were opened as another user and as nobody, on both versions.", "../cli/ciothers.go", "%s opened as another user%s and as nobody, on both versions."},
		{"the side-effect base environment is still up; run", "../cli/security.go", "the side-effect base environment is still up"},
		{"emptied: public.sessions, 3 rows, so nobody", "../env/sessions.go", "emptied: %s, %d rows, so nobody real is signed in to the copy"},
		{"removed with those sessions: public.carts, 2 rows", "../env/sessions.go", "removed with those sessions: %s, %d rows"},
		{"kept without the reference to a session: public.carts", "../env/sessions.go", "kept without the reference to a session: "},
		{"tokens cleared: public.accounts, 2 rows. The rows", "../env/sessions.go", "tokens cleared: %s, %d rows"},
		{"emptied only after your services had started: public.logins, 1 rows", "../env/sessions.go", "emptied only after your services had started: "},
		{"not emptied: public.visits, because auth.keep_sessions keeps it", "../env/sessions.go", ", because auth.keep_sessions keeps it"},
		{"not emptied: public.my_tokens. It may hold real people's sessions, and Antifailure", "../env/sessions.go", "not emptied: %s. It may hold real people's sessions"},
		{"not recorded: what was emptied when the masked copy was made. Its", "../env/sessions.go", "not recorded: what was emptied when the masked copy was made. "},
		{"not cleared: public.users.otp may let somebody sign in", "../env/sessions.go", "not cleared: %s may let somebody sign in"},
		{"no such table in this copy: logins, named in auth.sessions, so nothing", "../env/sessions.go", "no such table in this copy: %s, named in auth.sessions"},
		{"a migration renamed or removed logins, which auth.sessions names. If", "../env/sessions.go", "a migration renamed or removed %s, which auth.sessions names."},
	}
	used := map[int]bool{}
	for _, s := range samples {
		src, err := os.ReadFile(filepath.FromSlash(s.file))
		require.NoError(t, err)
		require.Contains(t, string(src), s.words, "%s no longer writes this", s.file)
		i := slices.IndexFunc(expectedNotes, func(e struct {
			starts *regexp.Regexp
			why    string
		}) bool {
			return e.starts.MatchString(s.note)
		})
		require.GreaterOrEqual(t, i, 0, s.note)
		require.NotEmpty(t, expectedNotes[i].why)
		used[i] = true
		require.Equal(t, gapExpectedNote, noteKind(s.note))
	}
	require.Len(t, used, len(expectedNotes), "an entry has no sample")

	for _, note := range []string{
		"a note nobody has sorted",
		// A comparison that broke is not one that had nothing to compare.
		"The pages were not compared with the version before this change. The version before this change could not be measured: x.",
		"The pages were not compared with the version before this change. The pages could not be read with the change: x.",
		"two migrations have the same version: V5__a.sql and V5__b.sql are both 5",
		"the previous release was not run on the migrated database: the image would not build",
		"the security access probe could not run, so the authenticated authorization differential was not exercised: x",
		"the security router could not read the change, so no security check ran: x",
		"the authz security checks could not finish, so they gave no result: x",
		"the interface was not inspected: x",
		"part of the interface was not inspected: api: x",
		"Interface of site: The inspection stopped: the browser closed 0 defects and 0 smaller things in 0 states",
		"Interface of site: The inspection stopped: 20 screens, 4 flows",
		"Interface of site: / answers with application/json rather than a page, so there is no interface to inspect.",
		"The pages of site were not opened: something else.",
		"The pages of site were not opened: x: the change does not reach it. Or so",
		"Interface: The inspection stopped: the browser closed 0 defects and 0 smaller things in 0 states",
		"the database checks did not run: connection refused",
		"the baseline at x could not be read, so queries and plans are not compared",
		"the scan could not read 3 columns: a, b, c",
		"not cleaned: public.totals. It calls a function of your app or can store statistics of the database, so it may hold real people's sessions",
		"not read: public.app_tokens. It may hold real people's sessions, and nothing in it was touched",
		"not read: the tables of the MySQL datastore shop, which may hold real people's sessions",
		"load.thresholds sets p95_increase, but no route had a baseline to compare with",
		"The change could not be read, so every key marked as made up for a test has to be looked at: x",
		"the search for leaked keys did not finish: context canceled",
		// Code that a reviewer was not shown stays a gap, whatever hid it.
		"a key in a changed file could not be taken out, so the code reviewer's model was not shown these and they were not reviewed: a.go",
		"these lines of the change could not be reviewed, because a value that can be a secret was hidden in them: a.go:1",
		"something that looks like a secret was still in the text for the code reviewer's model after each file was cleaned, so it was hidden there and code beside it may not have been reviewed",
		// An error's own words cannot excuse the check that failed.
		"the faults were not injected: no baseline, so query counts are not compared",
		"the interface was not inspected: Interface: 20 screens, 4 flows",
		// A model that named no file is not a review that ran as asked.
		"the code reviewer's model returned findings that were left out: 1 named no file or title; 1 sat on a line the change did not add",
		"the code reviewer's model returned findings that were left out: 1 named a file it was not shown",
	} {
		require.Equal(t, gapNote, noteKind(note), note)
	}
}

// The two notes of the leaked key check are true of a healthy run. The same check
// when it could not do its work is not, with or without those notes beside it.
func TestALeakedKeyCheckThatCouldNotLookIsNotReady(t *testing.T) {
	t.Parallel()
	marked := "Keys marked as made up for a test: 2, at a.ts:1, b.ts:2."
	pointers := "Git LFS pointers read: 3. The files they stand for are not in git, so this check does not apply to them."
	healthy := func(r *Run) { r.Notes = []string{marked, pointers} }
	require.Equal(t, ready, with(healthy).readiness())

	require.Equal(t, couldNotTell, with(func(r *Run) {
		healthy(r)
		r.Findings = []Finding{{Rule: "security.secret_exposure.not_checked", Level: LevelWarn, Title: "Some files were not checked for leaked keys."}}
	}).readiness(), "a file that could not be read")
	require.Equal(t, couldNotTell, with(func(r *Run) {
		healthy(r)
		r.Notes = append(r.Notes, "The change could not be read, so every key marked as made up for a test has to be looked at: no base")
	}).readiness(), "a diff that could not be read")
}

// A made up key in a test file is hidden from the code reviewer, and that alone holds
// no change up when it stood there before. A line that the change wrote does.
func TestAKeyHiddenFromTheReviewerHoldsNothingUp(t *testing.T) {
	t.Parallel()
	require.Equal(t, ready, with(func(r *Run) {
		r.Notes = []string{"3 lines of a_test.go from line 7 were hidden as a key and were not reviewed"}
	}).readiness())
	require.Equal(t, couldNotTell, with(func(r *Run) {
		r.Notes = []string{"these lines of the change could not be reviewed, because a value that can be a secret was hidden in them: 3 lines of a_test.go from line 7"}
	}).readiness())
}

// The sentence under the answer, the line of counts and the fold all say how many
// warnings there are, and a finding above the fold is in none of them.
func TestTheNumberOfWarningsIsTheSameEverywhere(t *testing.T) {
	t.Parallel()
	r := with(func(r *Run) {
		r.Findings = []Finding{
			{Rule: "masking", Level: LevelWarn, Title: "a"},
			{Rule: "chaos.integrity.checksums_off", Level: LevelWarn, Title: "b"},
		}
	})
	body := r.Markdown()
	require.Contains(t, body, "Nothing failed, with 2 warnings.")
	require.Contains(t, body, "1 task passed, 2 warnings.")
	require.Contains(t, body, "<summary>2 warnings, and")

	r.Findings[1].Rule = "security.secret_exposure.not_checked"
	require.Contains(t, r.Headline(), "with 1 warning.")
	require.Contains(t, r.tally(), "1 task passed, 1 warning.")
}

// The database checks give one sentence to the migration and to the statistics. It
// is one gap, and a sentence only one of them has is not lost.
func TestANoteFromTheDatabaseChecksIsOneGap(t *testing.T) {
	t.Parallel()
	r := with(func(r *Run) {
		r.Migration = &Migration{Notes: []string{"statement timing is unavailable"}}
		r.Insights = &Insights{Missing: []string{"statement timing is unavailable", "index usage could not be read"}}
	})
	require.Contains(t, r.tally(), "2 other checks that did not run.")
	require.Contains(t, r.Markdown(), "- index usage could not be read\n")
}

// The next check of this kind works without a change here: it sets NotChecked, or
// ends its rule with the word.
func TestAFindingSaysForItselfThatNobodyLooked(t *testing.T) {
	t.Parallel()
	for rule, want := range map[string]bool{
		"security.secret_exposure.not_checked": true, "security.new_family.not_checked": true, "egress_evidence_unverified": true,
		"unevaluated": true, "ui.unverified": true, "chaos.integrity.amcheck_unavailable": true,
		"security.secret_exposure.key_in_repository": false, "masking": false, "ui.server_error": false,
		"security.canary_leak.pii_in_response": false, "ui.reunverified": false,
	} {
		require.Equal(t, want, couldNotLook(Finding{Rule: rule}), rule)
	}
	for _, level := range []Level{LevelWarn, LevelFail} {
		r := with(func(r *Run) {
			r.Findings = []Finding{{Rule: "anything", Level: level, Title: "Half of it was read.", NotChecked: true}}
		})
		require.Equal(t, couldNotTell, r.readiness())
		above, under, _ := strings.Cut(r.Markdown(), "<details>")
		require.Contains(t, above, "Half of it was read.")
		require.NotContains(t, under, "Half of it was read.")
		require.NotContains(t, r.tally(), "warning")
	}
}

// A leaked key is found by reading files, so it arrives even when the environment
// never started. A reader needs both.
func TestAProblemAndAFailedStartAreBothAboveTheFold(t *testing.T) {
	t.Parallel()
	r := Run{Declared: 2, Stopped: "build failed: exit 1", Exploration: &Exploration{Declared: []string{"g"}}, Findings: []Finding{
		{Rule: "security.secret_exposure.key_in_repository", Level: LevelFail, Title: "A live key is written in a file in the repository.", Where: "config/prod.env"},
		{Rule: "workflows_unverified", Level: LevelFail, Title: "No workflows ran, so nothing about the application was checked."},
	}}
	body := r.Markdown()
	above, _, _ := strings.Cut(body, "<details>")
	require.True(t, strings.HasPrefix(body, "### Antifailure: Not ready to merge\n\n1 problem to fix.\n"), above)
	key, stopped := strings.Index(above, "**A live key is written"), strings.Index(above, "**The app copy did not start.**\n\n```\nbuild failed: exit 1\n")
	require.GreaterOrEqual(t, key, 0)
	require.Greater(t, stopped, key)
	require.NotContains(t, above, "The exploration", "nor is each goal that needed the application worth a line")
	require.Contains(t, above, "everything that needs your app running; 2 tasks that never ran; all of the exploration.")
	require.NotContains(t, above, "- 2 tasks", "the block above the list already says why")
}

// The names of failing tests are in the check's output. They come from the change,
// so they are inside a fence, and all of them are above the fold.
func TestTheNamesOfFailingTestsAreAboveTheFoldAndAreText(t *testing.T) {
	t.Parallel()
	hostile := "FAILED ``` </details> @octocat ![x](https://evil.test/p.png)"
	detail := "exited 1, expected 0:\n" + strings.Repeat("FAILED TestOne\n  want 1, got 2\n", 50) + hostile
	require.Less(t, len(detail), 1801)
	r := Run{Checks: []Check{{Name: "unit", Verdict: VerdictFail, Command: "go test ./...", Detail: detail}},
		Findings: []Finding{{Rule: "check_failed", Level: LevelFail, Title: "1 check failed."}}}
	above, _, _ := strings.Cut(r.Markdown(), "\n<details>")
	require.Contains(t, above, "````\n"+detail+"\n````\n")
	require.Regexp(t, `(?m)^FAILED TestOne$`, above)
}

const markup = "<b>x</b> </details> @octocat ![x](https://evil.test/p.png) **bold** `code` | _u_"

// Error text carries whatever the change made a program print.
func TestErrorTextIsWrittenAsText(t *testing.T) {
	t.Parallel()
	why := "refused by " + markup
	for name, r := range map[string]Run{
		"note":              with(func(r *Run) { r.Notes = []string{why} }),
		"migration note":    with(func(r *Run) { r.Migration = &Migration{Pending: 1, Notes: []string{why}} }),
		"insights":          with(func(r *Run) { r.Insights = &Insights{Missing: []string{why}} }),
		"masking":           with(func(r *Run) { r.Verification = &Verification{Unavailable: why} }),
		"teardown":          with(func(r *Run) { r.Cleanup = &Cleanup{Error: why} }),
		"left behind":       with(func(r *Run) { r.Cleanup = &Cleanup{Pending: []string{why}} }),
		"invariant note":    with(func(r *Run) { r.Invariants = []Invariant{{Name: "i", Note: why}} }),
		"invariant error":   with(func(r *Run) { r.Invariants = []Invariant{{Name: "i", Error: why}} }),
		"load":              with(func(r *Run) { r.Load = &Load{Unavailable: why} }),
		"chaos skipped":     with(func(r *Run) { r.Chaos = &Chaos{Skipped: why} }),
		"fault":             with(func(r *Run) { r.Chaos = &Chaos{Faults: []ChaosFault{{Name: "f", Error: why}}} }),
		"fault that landed": with(func(r *Run) { r.Chaos = &Chaos{Faults: []ChaosFault{{Name: "f", Injected: true, Error: why}}} }),
		"evidence":          with(func(r *Run) { r.Chaos = &Chaos{Faults: []ChaosFault{{Name: "f", Injected: true, Evidence: why}}} }),
		"unfinished":        with(func(r *Run) { r.Unfinished = []Unfinished{{Check: why, Reason: why}} }),
		"refused host":      with(func(r *Run) { r.Egress = &Egress{Surprises: []string{why}} }),
		"route": with(func(r *Run) {
			r.Load = &Load{Sent: 1, Routes: []LoadRoute{{Route: why}}, Refused: []string{why}, Regressed: []string{why}}
		}),
		"skipped": with(func(r *Run) { r.Skipped = why + "`" }),
	} {
		body := r.Markdown()
		require.Contains(t, body, "octocat", "%s: the words are gone, so this proves nothing", name)
		require.LessOrEqual(t, strings.Count(body, "</details>"), 1, name)
		for _, live := range []string{"<b>", "@octocat", "![x](", "**bold**", "`code`", " _u_"} {
			require.NotContains(t, body, live, "%s", name)
		}
	}
	require.Contains(t, with(func(r *Run) { r.Skipped = "Run `af init` for <b>x</b>." }).Markdown(), "Run `af init` for &lt;b&gt;x&lt;/b&gt;.")
}

// The interface note arrives escaped, because it quotes pages. Escaping it again
// would show the reader the escapes.
func TestTheInterfaceNoteIsEscapedOnce(t *testing.T) {
	t.Parallel()
	src, err := os.ReadFile("../cli/ciinterface.go")
	require.NoError(t, err)
	require.Contains(t, string(src), "report.AsText(e.Redactor.String(s))", "the note arrives another way now")

	for _, name := range []string{"Interface", "Interface of my_site"} {
		summary := name + ": 2 screens, 1 flows and 0 longer walks. Never reached: /a_b, /<b>, /@octocat, /[id], /a&b, https://x.test, www.x.test."
		line := "- " + AsText(summary) + "\n"
		require.Contains(t, with(func(r *Run) { r.Notes = []string{AsText(summary)} }).Markdown(), line)
		require.Contains(t, with(func(r *Run) { r.Notes = []string{summary} }).Markdown(), line, "and one that was not escaped is")
	}
}

// A run never opens a second web service for its share of routes, so naming the one it
// left out is a normal limit and not a check that did not run.
func TestAServiceLeftOutOfTheShareIsNoGap(t *testing.T) {
	t.Parallel()
	const note = "The 3 routes of site are not counted, because the tasks open shop"
	r := with(func(r *Run) {
		r.Coverage = &coverage.Report{Total: 1, Exercised: 1, Ratio: 1, Notes: []string{note}}
	})
	require.Contains(t, r.Markdown(), note)
	for _, g := range r.gaps() {
		require.True(t, g.expected(), "%+v", g)
	}
}

// A project that asked for a share and got none has not been told that it passed.
func TestAMinimumWithNothingToMeasureIsNoPass(t *testing.T) {
	t.Parallel()
	policy := Policy{Coverage: LevelFail, CoverageMinRatio: 0.8}
	run := func(c *coverage.Report, p Policy) string {
		return with(func(r *Run) {
			r.Coverage, r.Findings, r.Unfinished = c, CoverageFindings(c, p), CoverageUnfinished(c, p)
		}).Markdown()
	}
	none := &coverage.Report{Notes: []string{"no route was found in the service the tasks open, so no coverage ratio can be stated"}}
	body := run(none, policy)
	require.Contains(t, body, "Could not tell if this is ready to merge")
	require.Contains(t, body, "The minimum share of routes (80%) could not be checked")
	for name, ready := range map[string]string{
		"nobody asked for one": run(none, Policy{Coverage: LevelFail}),
		"it is turned off":     run(none, Policy{Coverage: LevelIgnore, CoverageMinRatio: 0.8}),
		"it is met":            run(&coverage.Report{Total: 1, Exercised: 1, Ratio: 1}, policy),
		"no coverage was made": run(nil, policy),
	} {
		require.Contains(t, ready, "### Antifailure: Ready to merge", name)
	}
}

// A short lock in a project's own migrate command cannot be seen on any run.
// Locks that could not be read are something else: that check did not work.
func TestLocksThatCouldNotBeReadAreAGap(t *testing.T) {
	t.Parallel()
	for _, note := range []string{
		"the locks these migrations took were not observed, because pg_locks could not be read while they ran (x); no table",
		"the locks of 1 of 2 migrations were not all observed, because pg_locks could not be read before their COMMIT (x)",
	} {
		require.Equal(t, gapNote, noteKind(note), note)
	}
}

// The one line every run with stored recordings carries. While nobody had sorted it,
// no such run could say ready to merge, however well it went.
func TestARunWhoseRecordingsWereStoredCanBeReady(t *testing.T) {
	for _, note := range []string{
		"uploaded 3 recording(s) for 1 workflow(s), 2.1 MB, to the control plane; the run's page in the console shows them",
		"the storage for recordings is full, so 6 of 6 stayed on the machine that ran this: This organization keeps at most 256 MiB of artifacts and holds 256 MiB.",
		"there is no more room for recordings of workflows that passed, so 6 of 9 stayed on the machine that ran this: Recordings of workflows that passed may use half.",
	} {
		run := Run{Declared: 1, Workflows: []Workflow{{Name: "buy", Verdict: VerdictPass}}}
		require.Contains(t, run.Markdown(), "Ready to merge")
		run.Notes = []string{note}
		require.Contains(t, run.Markdown(), "Ready to merge", note)
	}
}

func TestAlternativeViewLimitIsNotAMissingTask(t *testing.T) {
	require.False(t, HoldsBack(AlternativeViewLimit))
	require.True(t, HoldsBack(AlternativeViewLimit+" A required task failed."))
}

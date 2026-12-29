package env

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The check must not run, or stay open, because of a column that was dropped a
// year ago. Only what the previous release did not ship counts.
func TestRolling_OnlyAMigrationThePreviousReleaseDidNotShipCounts(t *testing.T) {
	t.Parallel()
	dir := filepath.Join(t.TempDir(), "app")
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "migrations"), 0o755))
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", filepath.Dir(dir), "-c", "user.name=t",
			"-c", "user.email=t@example.test"}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	pending := func(files ...string) *insights.Rehearsal {
		r := &insights.Rehearsal{}
		for i := 0; i < len(files); i += 2 {
			require.NoError(t, os.WriteFile(filepath.Join(dir, "migrations", files[i]), []byte(files[i+1]+"\n"), 0o600))
			r.Pending = append(r.Pending, insights.Migration{
				Name: files[i], Path: "migrations/" + files[i], SQL: files[i+1] + "\n",
			})
		}
		return r
	}
	const drop = "ALTER TABLE users DROP COLUMN fax;"
	old := pending("0001_drop.sql", drop)
	git("init", "-q", "-b", "main")
	git("add", "-A")
	git("commit", "-qm", "base")

	o := &Orchestrator{opts: Options{Root: dir, Getenv: func(string) string { return "" }}}
	narrow := func(r *insights.Rehearsal) bool { return insights.Narrowing(o.newStatements("", r)) }
	require.False(t, narrow(old), "on the base branch nothing is new")

	git("checkout", "-qb", "feature")
	require.False(t, narrow(pending("0001_drop.sql", drop, "0002_add.sql", "ALTER TABLE users ADD COLUMN nick text;")))
	require.True(t, narrow(pending("0001_drop.sql", drop, "0002_drop.sql", "ALTER TABLE users DROP COLUMN nick;")))
	require.True(t, narrow(pending("0001_drop.sql", "ALTER TABLE users DROP COLUMN email;")), "the file was rewritten")

	// Nothing to compare with: everything counts, and the check says why it could not run.
	lost := &Orchestrator{opts: Options{Root: t.TempDir(), Getenv: func(string) string { return "" }}}
	require.True(t, insights.Narrowing(lost.newStatements("", old)))
	require.True(t, insights.Narrowing(o.newStatements("no-such-tag", old)))

	// A tool whose migrations are not SQL is judged by what it ran.
	ran := &insights.Rehearsal{
		Pending:    []insights.Migration{{Name: "1_drop.rb", Path: "db/1_drop.rb"}},
		Statements: []insights.StatementTiming{{SQL: drop}},
	}
	require.True(t, narrow(ran))

	// And rolling itself says so, before it asks for a database.
	got, off := o.rolling(context.Background(), nil, insights.Configure(nil), insights.Full{
		Rehearsal: pending("0001_drop.sql", drop),
	}, InsightsOptions{})
	require.Equal(t, insights.RollingOff, got.Verdict)
	require.Contains(t, got.Reason, "the previous release already has every migration here")
	require.Empty(t, off)
}

func TestRollingCommandOnlyCountsNewStatements(t *testing.T) {
	c := checkout{t: t, root: t.TempDir()}
	c.git("init", "-q", "-b", "main")
	c.write("app/internal/database/migrations.go", `package database
func migrate() {
	tx.Exec("Alter   table feeds DROP COLUMN title;")
	tx.Exec("ALTER TABLE users ADD CHECK (age > 18 AND state <> 'can''t')")
	tx.Exec("ALTER TABLE users ADD CHECK (score > 1)")
	tx.Exec("ALTER TABLE users ADD CHECK (score > 2)")
	tx.Exec("ALTER TABLE credentials ADD CHECK (name <> '')")
	tx.Exec("ALTER TABLE users ADD CHECK (height > 1)")
	// The way back: ALTER TABLE users DROP COLUMN theme;
}`)
	c.write("app/other.bin", "\x00DROP TABLE feeds;")
	c.write("other.sql", "DROP TABLE feeds;")
	c.commit()
	c.git("checkout", "-qb", "feature")
	c.write("app/internal/database/migrations.go", `DROP TABLE feeds; ALTER TABLE users ADD CHECK (age > 18 AND state <> 'can''t');
		ALTER TABLE credentials ADD CHECK (name <> ''); ALTER TABLE users ADD CHECK (height > 1); ALTER TABLE users ADD CHECK (height > 2);
		Alter table feeds DROP COLUMN title; ALTER TABLE users DROP COLUMN theme; ALTER TABLE users DROP COLUMN theme;`)
	c.commit()
	c.root = filepath.Join(c.root, "app")
	o := c.orchestrator()
	s := &session{dbProv: newFakeDB("acmedb")}
	roll := func(sql, against string) *insights.Rolling {
		r := &insights.Rehearsal{Tool: insights.ToolCommand, External: true,
			Statements: []insights.StatementTiming{{SQL: sql}}}
		got, _ := o.rolling(t.Context(), s, insights.Configure(nil), insights.Full{Rehearsal: r}, InsightsOptions{Against: against})
		return got
	}
	const old = "ALTER TABLE feeds\nDROP COLUMN title; ALTER TABLE users ADD CHECK (age > $1 AND state <> $2);" +
		" ALTER TABLE credentials ADD CHECK (name <> '" + redact.Marker + "');"
	got := roll(old+" CREATE TABLE notes (id int)", "")
	require.Equal(t, insights.RollingOff, got.Verdict, got.Reason)
	require.Contains(t, got.Reason, "this change adds nothing")
	for _, sql := range []string{
		"DROP TABLE feeds",
		"ALTER TABLE feeds DROP COLUMN tit",
		"ALTER TABLE users ADD CHECK (score > $1)",
		"ALTER TABLE users ADD CHECK (height > $1)",
		"ALTER TABLE users DROP COLUMN theme",
	} {
		got = roll(old+" "+sql, "")
		require.Equal(t, insights.RollingBlocked, got.Verdict, sql)
		require.Equal(t, insights.GapNoGolden, got.Gap)
		require.Contains(t, got.Explain(), sql)
	}
	require.Equal(t, insights.RollingBlocked, roll(old, "missing-tag").Verdict)

	// An empty copy replays every old migration. A copy of production has them already, so
	// there the same statement is still to come.
	const added = "ALTER TABLE users DROP COLUMN theme"
	warned := func(source, against string, statements ...insights.StatementTiming) string {
		o.opts.Manifest.Database = &schema.Database{SourceURLEnv: source}
		r := &insights.Rehearsal{Tool: insights.ToolCommand, External: true, Statements: statements}
		o.markReplayed(r, insights.Configure(nil).Rolling, InsightsOptions{Against: against})
		findings, _ := gate.MigrationFindings(insights.Full{Rehearsal: r}, report.Configure(nil))
		for _, f := range findings {
			if f.Rule == gate.RuleMigrationRewrite {
				return f.Where
			}
		}
		return ""
	}
	first := insights.StatementTiming{SQL: old, Rewrote: []string{"feeds"}}
	second := insights.StatementTiming{SQL: added, Rewrote: []string{"users"}}
	require.Equal(t, "users", warned("", "", first, second))
	require.Equal(t, "feeds, users", warned("PRODUCTION", "", first, second))
	require.Equal(t, "feeds, users", warned("", "missing-tag", first, second))
	first.RewriteUncertain = true
	require.Empty(t, warned("", "", first))
	first.RewriteGuessed = true
	require.Equal(t, "feeds", warned("", "", first))
	o.opts.Manifest.Database = nil

	c.write("huge.sql", "DROP TABLE large;"+strings.Repeat(" ", 8<<20))
	c.commit()
	c.write("new.sql", "DROP TABLE smaller;")
	c.commit()
	got = roll("DROP TABLE large", "previous-commit")
	require.Equal(t, insights.GapUnseen, got.Gap)
	require.Contains(t, got.Reason, "DROP TABLE large")
}

func TestRollingVisitorsSeeOnlyPublicPages(t *testing.T) {
	c := checkout{t: t, root: t.TempDir()}
	c.git("init", "-q", "-b", "main")
	c.write("app/a.go", "\nSELECT theme\nFROM users\nSELECT theme FROM users")
	c.write("app/b.go", "UPDATE users SET theme = $1")
	c.write("app/c.go", "SELECT THEME FROM USERS")
	c.write("app/d.go", "SELECT theme FROM users")
	c.write("app/README.md", strings.Repeat("The theme of users\n", 5))
	c.write("app/a_test.go", strings.Repeat("SELECT theme FROM users\n", 5))
	c.write("app/z.go", strings.Repeat("SELECT theme FROM users\n", 3))
	c.write("app/e.go", "SELECT timezone_id FROM users")
	c.write("app/f.go", "SELECT timezone FROM users_archive")
	c.write("other.go", "SELECT timezone FROM users")
	c.commit()
	c.write("app/a.go", "SELECT timezone FROM users")
	c.commit()
	c.root = filepath.Join(c.root, "app")
	o := c.orchestrator()
	check := func(sql string) *insights.Rolling {
		r := insights.GradeRolling([]insights.RunnerOutcome{{Name: "home", Verdict: "pass"}}, nil,
			insights.NarrowingChanges(insights.Split("", sql)), nil, "")
		r.Against = c.gitOut("rev-parse", "HEAD^")
		r.Trigger = sql
		o.visitorCoverage(t.Context(), &r)
		return &r
	}
	full := insights.Full{Rehearsal: &insights.Rehearsal{Tool: insights.ToolCommand, External: true}}
	full.Rolling = check("ALTER TABLE users DROP COLUMN timezone")
	require.Equal(t, insights.RollingPass, full.Rolling.Verdict)
	findings, m := gate.MigrationFindings(full, report.Configure(nil))
	require.Empty(t, findings)
	require.Contains(t, strings.Join(m.Notes, " "), "Only pages without sign-in")
	for _, note := range m.Notes {
		require.False(t, report.HoldsBack(note), note)
	}
	require.Contains(t, full.Rolling.Explain(), full.Rolling.Trigger)
	for _, sql := range []string{"ALTER TABLE notes ALTER COLUMN body SET NOT NULL", "ALTER TABLE notes ALTER COLUMN body TYPE int"} {
		r := check(sql)
		require.Equal(t, insights.RollingBlocked, r.Verdict, sql)
		require.Contains(t, r.Reason, "can still write to notes")
	}
	logged := insights.GradeRolling([]insights.RunnerOutcome{{Name: "home", Verdict: "pass"}}, nil, nil, nil, "")
	logged.Findings = []insights.Incompatibility{{}}
	o.visitorCoverage(t.Context(), &logged)
	require.Equal(t, insights.RollingBlocked, logged.Verdict)
	for _, sql := range []string{"ALTER TABLE users DROP COLUMN theme", "ALTER TABLE users RENAME COLUMN theme TO style"} {
		full.Rolling = check(sql)
		require.Equal(t, insights.GapSignIn, full.Rolling.WhyUnknown())
		findings, m = gate.MigrationFindings(full, report.Configure(nil))
		require.Len(t, findings, 1)
		require.True(t, findings[0].NotChecked)
		body := report.Run{Migration: m, Findings: findings,
			Workflows: []report.Workflow{{Name: "home", Verdict: report.VerdictPass}}}.Markdown()
		require.Contains(t, body, "Could not tell if this is ready to merge")
		for _, text := range []string{sql, "users.theme", "in app/z.go:1, app/a.go:2, app/b.go:1. We"} {
			require.Contains(t, findings[0].Detail, text)
		}
	}
}

func TestRolling_WhatReachesTheReportHoldsNoSecret(t *testing.T) {
	t.Parallel()
	red := redact.New()
	red.Register("s3cr3t-value")
	got := scrubRolling(&insights.Rolling{
		Reason: "dial with s3cr3t-value", Missing: []string{"control: s3cr3t-value"},
	}, red)
	require.NotContains(t, got.Reason+got.Missing[0], "s3cr3t")
	require.Contains(t, got.Reason, "dial with")
}

// The agent tool shows the kind and holds the sentence back, so the kind has to
// survive the way out of the decision.
func TestRolling_AnAnswerNobodyHasCarriesItsKind(t *testing.T) {
	t.Parallel()
	o := &Orchestrator{opts: Options{Root: t.TempDir(), Getenv: func(string) string { return "" }}}
	for kind, r := range map[insights.RollingGap]*insights.Rehearsal{
		insights.GapNotRehearsed: nil,
		insights.GapNotApplied:   {Failed: true},
	} {
		got, _ := o.rolling(context.Background(), nil, insights.Configure(nil), insights.Full{Rehearsal: r}, InsightsOptions{})
		require.Equal(t, insights.RollingBlocked, got.Verdict)
		require.Equal(t, kind, got.WhyUnknown())
	}
	graded := insights.GradeRolling(nil, nil, nil, nil, "")
	require.Equal(t, insights.GapNoWorkflow, graded.WhyUnknown())
}

// The rehearsal may leave a migration out only when the base really has it, and
// only when no production database is set.
func TestBaseMigrations_ComeFromTheBaseAndOnlyWithoutProduction(t *testing.T) {
	t.Parallel()
	top := t.TempDir()
	dir := filepath.Join(top, "app")
	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", top, "-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
	}
	write := func(name, body string) {
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "migrations"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "migrations", name), []byte(body), 0o600))
	}
	write("0001_a.sql", "SELECT 1;\n")
	write("0002 ü.sql", "SELECT 2;\n")
	write("notes.md", "x")
	git("init", "-q", "-b", "main")
	git("add", "-A")
	git("commit", "-qm", "base")
	git("checkout", "-qb", "feature")
	write("0001_a.sql", "SELECT 3;\n")
	write("0003_c.sql", "SELECT 4;\n")
	git("add", "-A")
	git("commit", "-qm", "change")

	at := func(root string, env map[string]string) *Orchestrator {
		return &Orchestrator{opts: Options{Root: root, Redactor: redact.New(),
			Manifest: &schema.Manifest{Database: &schema.Database{SourceURLEnv: "PROD_URL"}},
			Getenv:   func(k string) string { return env[k] }}}
	}
	set := insights.Discover(os.DirFS(dir))
	require.Len(t, set.Migrations, 3)
	ctx := context.Background()

	require.Equal(t, &insights.Base{SQL: map[string]string{
		"migrations/0001_a.sql": "SELECT 1;", "migrations/0002 ü.sql": "SELECT 2;",
	}}, at(dir, nil).baseMigrations(ctx, set))

	require.True(t, at(dir, map[string]string{"PROD_URL": "postgres://u:p@prod.example/db"}).baseMigrations(ctx, set).Production,
		"what is pending on a copy of production has not run there")

	lost := t.TempDir()
	require.Contains(t, at(lost, nil).baseMigrations(ctx, set).Unreadable, "fetch-depth: 0")
}

func TestCountOpened(t *testing.T) {
	got := []insights.RunnerOutcome{
		{Verdict: "unverified", Detail: "The page opened. It still needs an inspection and a comparison with the version before this change."},
		{Verdict: "unverified", Detail: "The page opened and shows an error."},
		{Verdict: "fail", Detail: "The page opened. "},
	}
	countOpened(got)
	require.Equal(t, []string{"pass", "unverified", "fail"}, []string{got[0].Verdict, got[1].Verdict, got[2].Verdict})
}

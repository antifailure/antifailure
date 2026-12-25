package env

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/redact"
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

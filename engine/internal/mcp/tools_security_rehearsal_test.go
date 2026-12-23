package mcp

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// The migration rehearsal is the run that does a security check today, so this
// goes the whole way: the tool is called, the engine stores the run, and
// read_security_findings answers from it.
func TestReadSecurityFindings_AnswersFromAMigrationRehearsal(t *testing.T) {
	sql := []insights.Migration{{Name: "1.sql", Path: "app.txt", SQL: "one"}}
	grant := []insights.LintFinding{{Rule: insights.RuleBroadGrant, Table: "public.orders"}}
	for name, tc := range map[string]struct {
		full    insights.Full
		verdict Verdict
		says    string
	}{
		"a finding": {insights.Full{Rehearsal: &insights.Rehearsal{Pending: sql, Lint: grant}},
			VerdictFail, "NOT CHECKED: authz"},
		"no finding": {insights.Full{Rehearsal: &insights.Rehearsal{Pending: sql}},
			VerdictInconclusive, "NOT CHECKED: authz"},
		"no migration": {insights.Full{Rehearsal: &insights.Rehearsal{}},
			VerdictNotChecked, "could look"},
		"files that are not SQL": {insights.Full{Rehearsal: &insights.Rehearsal{Pending: []insights.Migration{{Name: "1.py"}}}},
			VerdictNotChecked, "could look"},
		"blocked": {insights.Full{Rehearsal: &insights.Rehearsal{Pending: sql}, Blocked: []string{"x"}},
			VerdictNotChecked, "could look"},
		"no rehearsal": {insights.Full{}, VerdictNotChecked, "could look"},
	} {
		t.Run(name, func(t *testing.T) {
			b := newSecurityBench(t)
			p := &Project{ID: "repo", Root: b.root, Gate: report.Configure(nil)}
			eng := NewEngine(context.Background(), p, b.store, nil)
			tool := newRehearseMigrationTool(p, eng,
				func(context.Context, string) (insights.Full, error) { return tc.full, nil })
			_, fault := tool.Handler(context.Background(), &Call{Caller: "cli", Project: "repo"}, args("project_id", "repo"))
			require.Nil(t, fault)
			eng.Wait()
			b.removal()

			doc := b.ask()
			require.Equal(t, string(tc.verdict), doc["verdict"])
			require.Contains(t, doc["summary"], tc.says)
		})
	}
}

// Which code a rehearsal read is not known when the code changed under it.
func TestReadSecurityFindings_CodeThatChangedDuringTheRunWasNotAllChecked(t *testing.T) {
	for name, change := range map[string]func(b *securityBench){
		"nothing":            func(*securityBench) {},
		"an edit":            func(b *securityBench) { b.edit("during") },
		"a commit":           func(b *securityBench) { b.commit("during") },
		"an edit before too": func(b *securityBench) { b.git("checkout", "-q", "--", ".") },
	} {
		t.Run(name, func(t *testing.T) {
			b := newSecurityBench(t)
			began := b.git("rev-parse", "HEAD")
			if name == "an edit before too" {
				b.edit("before")
			}
			p := &Project{ID: "repo", Root: b.root, Gate: report.Configure(nil)}
			eng := NewEngine(context.Background(), p, b.store, nil)
			tool := newRehearseMigrationTool(p, eng, func(context.Context, string) (insights.Full, error) {
				change(b)
				return insights.Full{Rehearsal: &insights.Rehearsal{
					Pending: []insights.Migration{{Name: "1.sql", Path: "app.txt", SQL: "one"}}}}, nil
			})
			_, fault := tool.Handler(context.Background(), &Call{Caller: "cli", Project: "repo"}, args("project_id", "repo"))
			require.Nil(t, fault)
			eng.Wait()

			// Back to the code the run began with, so that only what the run
			// recorded can tell.
			b.git("reset", "-q", "--hard", began)
			doc := b.ask("family", "db_security")
			if name == "nothing" {
				require.Equal(t, "PASS", doc["verdict"])
				return
			}
			require.Equal(t, "INCONCLUSIVE", doc["verdict"])
			require.Equal(t, true, doc["files_differ_from_commit"])
		})
	}
}

// rehearsed runs one rehearsal and asks about it.
func rehearsed(t *testing.T, b *securityBench, gate report.Policy, r insights.Rehearsal) map[string]any {
	t.Helper()
	p := &Project{ID: "repo", Root: b.root, Gate: gate}
	eng := NewEngine(context.Background(), p, b.store, nil)
	tool := newRehearseMigrationTool(p, eng,
		func(context.Context, string) (insights.Full, error) { return insights.Full{Rehearsal: &r}, nil })
	_, fault := tool.Handler(context.Background(), &Call{Caller: "cli", Project: "repo"}, args("project_id", "repo"))
	require.Nil(t, fault)
	eng.Wait()
	return b.ask("family", "db_security")
}

// git status says nothing about any of these, and the rehearsal read each one.
func TestReadSecurityFindings_AMigrationThatIsNotInTheCommitWasNotChecked(t *testing.T) {
	for name, hide := range map[string]func(b *securityBench){
		"in the commit": func(*securityBench) {},
		"ignored": func(b *securityBench) {
			b.git("rm", "-q", "--cached", "app.txt")
			require.NoError(t, os.WriteFile(filepath.Join(b.root, ".gitignore"), []byte("app.txt\n"), 0o600))
			b.git("add", ".gitignore")
			b.git("commit", "-q", "-m", "ignored")
		},
		"assume-unchanged": func(b *securityBench) {
			b.git("update-index", "--assume-unchanged", "app.txt")
			b.edit("other")
		},
		"skip-worktree": func(b *securityBench) {
			b.git("update-index", "--skip-worktree", "app.txt")
			b.edit("other")
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newSecurityBench(t)
			hide(b)
			require.False(t, checkedOut(context.Background(), b.root).Edited, "git status shows no difference")
			body, err := os.ReadFile(filepath.Join(b.root, "app.txt"))
			require.NoError(t, err)

			doc := rehearsed(t, b, report.Configure(nil), insights.Rehearsal{
				Pending: []insights.Migration{{Name: "1.sql", Path: "app.txt", SQL: string(body)}}})
			want := map[bool]string{true: "PASS", false: "INCONCLUSIVE"}[name == "in the commit"]
			require.Equal(t, want, doc["verdict"])
		})
	}
}

func TestReadSecurityFindings_ARuleTurnedOffForARehearsalIsSaid(t *testing.T) {
	gate := report.Configure(nil)
	gate.Security = map[report.PolicyKey]report.Level{"security.db_security.broad_grant": report.LevelIgnore}
	doc := rehearsed(t, newSecurityBench(t), gate, insights.Rehearsal{
		Pending: []insights.Migration{{Name: "1.sql", Path: "app.txt", SQL: "one"}},
		Lint:    []insights.LintFinding{{Rule: insights.RuleBroadGrant, Table: "public.orders"}}})
	require.Equal(t, "PASS", doc["verdict"])
	require.Contains(t, doc["summary"], "1 finding was turned off in antifailure.yaml: security.db_security.broad_grant.")
}

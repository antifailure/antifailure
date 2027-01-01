package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/cli/cilive"
	"github.com/antifailure/antifailure/engine/internal/clock"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/extension"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/secret"
)

// standInDB hands out one real Postgres database under every name. There is one of
// somebody else for every app copy when found is set.
type standInDB struct {
	mu       sync.Mutex
	url      string
	found    bool
	goldens  []provider.GoldenVersion
	branches map[string]provider.Branch
	deleted  []string
}

func (d *standInDB) Name() string { return "standin" }
func (d *standInDB) Open(context.Context, extension.DatabaseConfig) (provider.Database, error) {
	return d, nil
}
func (d *standInDB) Capabilities() provider.Caps { return provider.Caps{Branching: true} }
func (d *standInDB) RefreshGolden(_ context.Context, spec provider.GoldenSpec) (provider.GoldenVersion, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	g := provider.GoldenVersion{ID: fmt.Sprintf("gv_%d", len(d.goldens)+1), CreatedAt: time.Now(),
		RulesHash: spec.RulesHash, Provenance: spec.Provenance, Verified: true}
	d.goldens = append(d.goldens, g)
	return g, nil
}
func (d *standInDB) ListGoldens(context.Context) ([]provider.GoldenVersion, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]provider.GoldenVersion(nil), d.goldens...), nil
}
func (d *standInDB) DestroyGolden(context.Context, string) error { return nil }
func (d *standInDB) Branch(_ context.Context, version, envID string) (provider.Branch, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if b, there := d.branches[envID]; there {
		return b, nil
	}
	b := provider.Branch{EnvID: envID, From: version, ProviderRef: "copy-of-" + envID, CreatedAt: time.Now()}
	if d.found {
		b.CreatedAt = b.CreatedAt.Add(-time.Hour)
	}
	d.branches[envID] = b
	b.New = !d.found
	return b, nil
}
func (d *standInDB) Reset(context.Context, provider.Branch) error { return provider.ErrUnsupported }
func (d *standInDB) Destroy(_ context.Context, b provider.Branch) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if _, there := d.branches[b.EnvID]; there {
		d.deleted = append(d.deleted, b.EnvID)
	}
	delete(d.branches, b.EnvID)
	return nil
}
func (d *standInDB) ConnString(context.Context, provider.Branch, provider.ConnMode) (secret.Value, error) {
	return secret.New(d.url), nil
}
func (d *standInDB) BranchByRef(_ context.Context, b provider.Branch, _ string) (provider.BranchState, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	held, there := d.branches[b.EnvID]
	return provider.BranchState{There: there && held.ProviderRef == b.ProviderRef}, nil
}
func (d *standInDB) Inventory(context.Context) ([]provider.Resource, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []provider.Resource
	for _, b := range d.branches {
		out = append(out, provider.Resource{Kind: "branch", ID: b.ProviderRef, EnvID: b.EnvID, CreatedAt: b.CreatedAt})
	}
	return out, nil
}
func (d *standInDB) Health(context.Context, provider.Branch) (provider.Health, error) {
	return provider.Health{Reachable: true}, nil
}
func (d *standInDB) Close() error { return nil }

// standInRuntime is a runtime on which nothing may be started.
type standInRuntime struct{ ups []string }

func (r *standInRuntime) Name() string { return "standinrt" }
func (r *standInRuntime) Open(context.Context, extension.RuntimeConfig) (provider.Runtime, error) {
	return r, nil
}
func (r *standInRuntime) Capabilities() provider.RuntimeCaps { return provider.RuntimeCaps{} }
func (r *standInRuntime) Up(_ context.Context, spec provider.EnvSpec) (provider.Env, error) {
	r.ups = append(r.ups, spec.EnvID)
	return provider.Env{EnvID: spec.EnvID}, nil
}
func (r *standInRuntime) Down(context.Context, string) (provider.Teardown, error) {
	return provider.Teardown{}, nil
}
func (r *standInRuntime) Status(_ context.Context, envID string) (provider.Env, error) {
	return provider.Env{EnvID: envID}, nil
}
func (r *standInRuntime) Inventory(context.Context) ([]provider.Resource, error) { return nil, nil }
func (r *standInRuntime) Close() error                                           { return nil }

// af ci from the command to the report that it writes, on a database whose login may not
// empty the sessions. When the database is not this run's own, it stays, and the report
// names it and fails the change. When it is, it goes, and nothing is left to say.
func TestCI_ADatabaseThatKeepsRealSessionsIsInTheReport(t *testing.T) {
	conn, _, url, done := requireGateDatabase(t, "sessions_kept", 1)
	defer done()
	const login = "af_sessions_kept"
	for _, sql := range []string{
		"DROP ROLE IF EXISTS " + login, "CREATE ROLE " + login + " LOGIN PASSWORD 'pw'",
		"CREATE TABLE logins (token text)", "INSERT INTO logins VALUES ('a-real-token')",
		"GRANT SELECT ON logins TO " + login,
	} {
		_, err := conn.Exec(t.Context(), sql)
		require.NoError(t, err)
	}
	defer func() {
		_, err := conn.Exec(context.Background(), "DROP OWNED BY "+login+"; DROP ROLE "+login)
		require.NoError(t, err)
	}()
	at := strings.Index(url.Reveal(), "@")
	limited := "postgres://" + login + ":pw" + url.Reveal()[at:]

	for _, stays := range []bool{true, false} {
		t.Run(fmt.Sprintf("stays %v", stays), func(t *testing.T) {
			db := &standInDB{url: limited, found: stays, branches: map[string]provider.Branch{}}
			rt := &standInRuntime{}
			was := extension.Default
			t.Cleanup(func() { extension.Default = was })
			extension.Default = extension.NewRegistry()
			extension.Default.AddDatabaseProvider(db)
			extension.Default.AddRuntimeProvider(rt)

			home, dir := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("XDG_CONFIG_HOME", home)
			git := func(args ...string) {
				cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.test"}, args...)...)
				out, err := cmd.CombinedOutput()
				require.NoError(t, err, string(out))
			}
			write := func(name, body string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600))
			}
			git("init", "-q", "-b", "main")
			write("antifailure.yaml", `version: 1
name: kept
services:
  - name: web
    kind: web
    command: node server.js
    port: 3000
    build: {strategy: image, image: registry.invalid/web:1}
database: {provider: standin, version: 17}
runtime: {provider: standinrt}
auth: {sessions: [logins]}
`)
			write("server.js", "// one\n")
			git("add", "-A")
			git("commit", "-qm", "base")
			git("checkout", "-qb", "feature")
			write("server.js", "// two\n")
			git("commit", "-qam", "change")

			var out cilive.Buffer
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Minute)
			defer cancel()
			md, js := filepath.Join(home, "report.md"), filepath.Join(home, "report.json")
			code := Execute(ctx, []string{"ci", "--report", md, "--report-json", js}, Options{
				Stdout: &out, Stderr: &out, Stdin: strings.NewReader(""), Clock: clock.New(), WorkDir: dir,
				Getenv: func(name string) string {
					if strings.HasPrefix(name, "GITHUB_") || name == "CI" {
						return ""
					}
					return os.Getenv(name)
				},
			})
			text, err := os.ReadFile(md)
			require.NoError(t, err, out.String())
			raw, err := os.ReadFile(js)
			require.NoError(t, err)
			var doc struct {
				Findings []struct{ Rule, Level, Detail string }
			}
			require.NoError(t, json.Unmarshal(raw, &doc))
			require.Equal(t, int(aferrors.Lookup(aferrors.AFDB053).ExitCode), code, out.String())
			require.Empty(t, rt.ups, "nothing was started on it")
			require.Contains(t, string(text), "AF-DB-053")
			require.NotContains(t, string(text)+string(raw)+out.String(), "a-real-token")

			var cleanup []string
			for _, f := range doc.Findings {
				if f.Rule == ruleCleanup {
					require.Equal(t, string(report.LevelFail), f.Level)
					cleanup = append(cleanup, f.Detail)
				}
			}
			const says = " was not deleted, and it can still hold real people's sessions."
			if !stays {
				require.Empty(t, cleanup)
				require.NotContains(t, string(text)+out.String(), says)
				require.NotEmpty(t, db.deleted)
				require.Empty(t, db.branches)
				return
			}
			require.Contains(t, string(text), "Not ready to merge")
			require.Empty(t, db.deleted)
			require.Len(t, db.branches, 1)
			require.Len(t, cleanup, 1)
			for _, b := range db.branches {
				// Why it did not start says it too, and not only what the cleanup left.
				start := regexp.MustCompile(`(?m)^AF-DB-053: .*$`).FindString(string(text))
				for _, said := range []string{start, cleanup[0], strings.Join(strings.Fields(out.String()), " ")} {
					require.Contains(t, said, "The database "+b.ProviderRef+says)
					require.Contains(t, said, "Delete it where your databases are hosted")
				}
			}
			require.NotContains(t, string(text), "This does not count against the change.")
		})
	}
}

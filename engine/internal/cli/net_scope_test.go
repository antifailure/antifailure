package cli_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/cli"
)

const (
	cliProdRef     = "prodprodprodprodprod"
	cliProdURL     = "https://" + cliProdRef + ".supabase.co/rest/v1/profiles"
	cliSiblingURL  = "https://siblingsiblingsiblin.supabase.co/auth/v1/token"
	cliSiblingHost = "siblingsiblingsiblin.supabase.co"
)

// supabaseManifest is what af init wrote for an application on Supabase before
// this change, and what repositories already hold: the database is Supabase
// and the SDK's rule allows every Supabase project there is.
func supabaseManifest(provider string) string {
	project := ""
	if provider == "supabase" {
		project = "\n  project: " + cliProdRef
	}
	return `version: 1
name: shop
services:
  - name: web
    kind: web
    command: node server.js
    port: 3000
database:
  provider: ` + provider + project + `
egress:
  default: block
  rules:
    - host: '*.supabase.co'
      mode: allow
    - host: api.stripe.com
      mode: block
`
}

// The defect, on the surface a person asks: af net explain compiled the rules
// alone, so it printed ALLOW for production's project while the sidecar
// refused it. An explanation that disagrees with the enforcement is worse than
// none.
func TestNetExplain_AnotherSupabaseProjectIsRefusedAndTheReasonSaysWhy(t *testing.T) {
	t.Parallel()
	dir := withManifest(t, supabaseManifest("supabase"))

	r := runCLI(t, dir, nil, "net", "explain", "GET", cliProdURL)
	require.Zero(t, r.code, r.stderr)
	said := prose(r.stdout)
	require.Contains(t, said, "BLOCK")
	require.NotContains(t, said, "ALLOW")
	require.Contains(t, said, cliProdRef+".supabase.co is the Supabase project this environment was branched from")
	require.Contains(t, said, "production")
	require.Contains(t, said, "The rule for *.supabase.co would have decided allow")
	// The wildcard matched and is listed, and it is not marked as the rule
	// that decided, because it did not.
	require.Contains(t, said, "1 rule matched this request and did not decide it")
	require.NotContains(t, r.stdout, "->")
	require.NotContains(t, said, "names no host")

	// Some other project: refused, and the sentence says what a manifest
	// cannot know.
	r = runCLI(t, dir, nil, "net", "explain", "POST", cliSiblingURL)
	require.Zero(t, r.code, r.stderr)
	said = prose(r.stdout)
	require.Contains(t, said, "BLOCK")
	require.Contains(t, said, "an environment reaches only its own Supabase project")
	require.Contains(t, said, "Write a rule naming "+cliSiblingHost+" exactly")

	// A host that is not the platform's is explained exactly as before.
	r = runCLI(t, dir, nil, "net", "explain", "GET", "https://api.stripe.com/v1/charges")
	require.Zero(t, r.code, r.stderr)
	require.Contains(t, prose(r.stdout), "The rule for api.stripe.com decided block because the host matches exactly")
}

func TestNetExplain_TheJSONDoesNotCallTheOverruledRuleTheWinner(t *testing.T) {
	t.Parallel()
	r := runCLI(t, withManifest(t, supabaseManifest("supabase")), nil,
		"--output", "json", "net", "explain", "GET", cliProdURL)
	require.Zero(t, r.code, r.stderr)
	var doc cli.ExplainJSON
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &doc))
	require.False(t, doc.Allowed)
	require.Equal(t, "block", doc.Mode)
	require.Equal(t, "*.supabase.co", doc.Rule)
	require.Contains(t, doc.Reason, "production")
	require.Empty(t, doc.Caution)
	require.Len(t, doc.Matched, 1)
	require.False(t, doc.Matched[0].Winner, "a script reading winner: true beside allowed: false has two answers")
}

func TestNetPolicy_SaysWhatConfinesTheEnvironmentAndOutranksTheRules(t *testing.T) {
	t.Parallel()
	dir := withManifest(t, supabaseManifest("supabase"))

	r := runCLI(t, dir, nil, "net", "policy")
	require.Zero(t, r.code, r.stderr)
	said := prose(r.stdout)
	require.Contains(t, said, "An environment reaches its own Supabase project")
	require.Contains(t, said, "no other host under *.supabase.co or *.supabase.in")
	// Named by its main address. The scope holds several hosts for the
	// project, and listing them sorted once printed the Edge Functions one.
	require.Contains(t, said, " "+cliProdRef+".supabase.co is the project environments are branched from")
	// The wildcard's caution says a request to any host under the domain
	// reaches it. Under the scope that is false, so it is not printed.
	require.NotContains(t, said, "names no host")

	r = runCLI(t, dir, nil, "--output", "json", "net", "policy")
	require.Zero(t, r.code, r.stderr)
	var doc cli.PolicyJSON
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &doc))
	require.Len(t, doc.Scopes, 1)
	require.Equal(t, "Supabase", doc.Scopes[0].Platform)
	require.Equal(t, []string{".supabase.co", ".supabase.in"}, doc.Scopes[0].Domains)
	require.Contains(t, doc.Scopes[0].Refused, cliProdRef+".supabase.co")
	for _, rule := range doc.Rules {
		require.Empty(t, rule.Caution, rule.Host)
	}
}

// The same manifest with the database somewhere else. Supabase is then only a
// service the application calls, the project is one this product did not
// create, and every surface says what it said before.
func TestNet_AnotherDatabaseProviderIsExplainedAsBefore(t *testing.T) {
	t.Parallel()
	dir := withManifest(t, supabaseManifest("docker"))

	r := runCLI(t, dir, nil, "net", "explain", "GET", cliProdURL)
	require.Zero(t, r.code, r.stderr)
	said := prose(r.stdout)
	require.Contains(t, said, "ALLOW")
	require.Contains(t, said, "The rule for *.supabase.co decided allow because the host ends in .supabase.co")
	require.Contains(t, said, "names no host")
	require.Contains(t, said, "No other rule matches this request")

	r = runCLI(t, dir, nil, "--output", "json", "net", "explain", "GET", cliProdURL)
	require.Zero(t, r.code, r.stderr)
	var explained cli.ExplainJSON
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &explained))
	require.True(t, explained.Allowed)
	require.True(t, explained.Matched[0].Winner)

	r = runCLI(t, dir, nil, "--output", "json", "net", "policy")
	require.Zero(t, r.code, r.stderr)
	require.NotContains(t, r.stdout, `"scopes"`)
	var doc cli.PolicyJSON
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &doc))
	require.Empty(t, doc.Scopes)
	require.Contains(t, r.stdout, "names no host")

	r = runCLI(t, dir, nil, "net", "policy")
	require.Zero(t, r.code, r.stderr)
	require.NotContains(t, prose(r.stdout), "its own Supabase project")
}

// ---------------------------------------------------------------------------
// af init
// ---------------------------------------------------------------------------

func supabaseRepository(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	base := map[string]string{
		"package.json": `{
  "name": "shop",
  "scripts": {"start": "next start"},
  "dependencies": {"next": "15.1.0", "@supabase/supabase-js": "2.45.0", "stripe": "17.5.0"}
}`,
		".env.example": "DATABASE_URL=\nNEXT_PUBLIC_SUPABASE_URL=\nSTRIPE_SECRET_KEY=\n",
	}
	for name, body := range files {
		base[name] = body
	}
	for name, body := range base {
		full := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(full), 0o755))
		require.NoError(t, os.WriteFile(full, []byte(body), 0o600))
	}
	return dir
}

const scopeSentence = "Each environment's own Supabase project is allowed automatically and no other " +
	"Supabase project is reachable, so no rule for Supabase is written."

// af init wrote `*.supabase.co allow` for any repository using the SDK. With
// the database on Supabase that rule is the one that let an environment
// reach production, so it is not written, the reader is told why there is no
// Supabase rule, and database.project is filled in from the repository.
func TestInit_ASupabaseDatabaseGetsNoWildcardAndItsProjectReference(t *testing.T) {
	t.Parallel()
	dir := supabaseRepository(t, map[string]string{
		"supabase/config.toml":         "project_id = \"shop\"\n\n[api]\nport = 54321\n",
		"supabase/.temp/project-ref":   cliProdRef + "\n",
		"supabase/migrations/0001.sql": "create table t (id int);\n",
	})

	// The answer is to a question this repository's shape always raised and
	// that has nothing to do with the network: which service runs the
	// migrations.
	got := runCLI(t, dir, nil, "init", "--non-interactive", "--answer", "migration.supabase.service=shop")
	require.Zero(t, got.code, got.stderr)
	body, err := os.ReadFile(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)
	written := string(body)

	require.Contains(t, written, "provider: supabase")
	require.Contains(t, written, "\n  project: "+cliProdRef+"\n")
	require.NotContains(t, written, "supabase.co", "a rule for the platform's domain was written")
	require.NotContains(t, written, "supabase.in")
	// The rule for something that is not Supabase is still drafted.
	require.Contains(t, written, "api.stripe.com")

	said := prose(got.stdout)
	require.Contains(t, said, scopeSentence)
	require.NotContains(t, said, "names no host")

	// And the file it wrote is one the rest of the product accepts.
	explained := runCLI(t, dir, nil, "explain")
	require.Zero(t, explained.code, explained.stderr)
	blocked := runCLI(t, dir, nil, "net", "explain", "GET", cliProdURL)
	require.Zero(t, blocked.code, blocked.stderr)
	require.Contains(t, prose(blocked.stdout), "BLOCK")
}

// An application whose only outside service is Supabase. Leaving the wildcard
// out leaves no rule at all, and a draft with no rules used to print no
// network section: the reader would see an application that calls Supabase
// and a policy that does not mention it.
func TestInit_ASupabaseDatabaseWithNoOtherServiceStillSaysWhyThereIsNoRule(t *testing.T) {
	t.Parallel()
	dir := supabaseRepository(t, map[string]string{
		"package.json": `{"name":"shop","scripts":{"start":"next start"},
  "dependencies":{"next":"15.1.0","@supabase/supabase-js":"2.45.0"}}`,
		".env.example":              "DATABASE_URL=\n",
		"supabase/config.toml":      "project_id = \"" + cliProdRef + "\"\n",
		"supabase/migrations/1.sql": "create table t (id int);\n",
	})
	got := runCLI(t, dir, nil, "init", "--non-interactive", "--answer", "migration.supabase.service=shop")
	require.Zero(t, got.code, got.stderr)
	body, err := os.ReadFile(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)
	require.NotContains(t, string(body), "- host:", "the fixture drafted a rule, so this checks the wrong branch")
	require.Contains(t, string(body), "\n  project: "+cliProdRef+"\n")

	said := prose(got.stdout)
	require.Contains(t, said, "Network policy")
	require.Contains(t, said, scopeSentence)
}

// Supabase as an SDK beside a docker database: no allow rule that would reach
// production's project. Storage is answered by the in-sidecar emulator and the
// rest of the host falls to the default block.
func TestInit_SupabaseAsOnlyAnSDKGetsTheStorageEmulatorNotAnAllow(t *testing.T) {
	t.Parallel()
	dir := supabaseRepository(t, nil)

	got := runCLI(t, dir, nil, "init", "--non-interactive")
	require.Zero(t, got.code, got.stderr)
	body, err := os.ReadFile(filepath.Join(dir, "antifailure.yaml"))
	require.NoError(t, err)
	written := string(body)

	require.NotContains(t, written, "provider: supabase")
	require.NotContains(t, written, "\n  project:")
	require.Contains(t, written, "'*.supabase.co'")
	require.Contains(t, written, "emulator: supabase-storage")
	require.NotContains(t, written, "mode: allow")
	require.NotContains(t, written, "supabase.in")

	said := prose(got.stdout)
	require.NotContains(t, said, "names no host")
	require.NotContains(t, said, "is allowed automatically")
}

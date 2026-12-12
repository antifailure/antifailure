package cli_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/cli"
)

// An exact Supabase host allowed beside a database that is not a Supabase
// branch is accepted, and af policy says what it sends out. The same host beside
// a Supabase branch is confined by the scope, so there is nothing to say.
func exactSupabaseManifest(provider string) string {
	db := ""
	if provider != "" {
		db = "database:\n  provider: " + provider + "\n"
	}
	return `version: 1
name: shop
services:
  - name: web
    kind: web
    command: node server.js
    port: 3000
` + db + `egress:
  default: block
  rules:
    - host: abcdefghijklmnopqrst.supabase.co
      mode: allow
`
}

func TestNetPolicy_NamesAnExactSupabaseHostBesideANonSupabaseDatabase(t *testing.T) {
	t.Parallel()
	dir := withManifest(t, exactSupabaseManifest("docker"))

	r := runCLI(t, dir, nil, "net", "policy")
	require.Zero(t, r.code, r.stderr)
	said := prose(r.stdout)
	require.Contains(t, said, "Egress allows abcdefghijklmnopqrst.supabase.co, a Supabase project, "+
		"and this environment's database is not a Supabase branch, so the application's own key for that "+
		"project is sent to the real service.")

	r = runCLI(t, dir, nil, "--output", "json", "net", "policy")
	require.Zero(t, r.code, r.stderr)
	var doc cli.PolicyJSON
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &doc))
	require.Len(t, doc.Rules, 1)
	require.Contains(t, doc.Rules[0].Notice, "Egress allows abcdefghijklmnopqrst.supabase.co, a Supabase project")
}

func TestNetPolicy_SaysNothingForTheSameHostBesideASupabaseBranch(t *testing.T) {
	t.Parallel()
	dir := withManifest(t, exactSupabaseManifest("supabase"))

	r := runCLI(t, dir, nil, "--output", "json", "net", "policy")
	require.Zero(t, r.code, r.stderr)
	var doc cli.PolicyJSON
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &doc))
	require.Len(t, doc.Rules, 1)
	require.Empty(t, doc.Rules[0].Notice)

	r = runCLI(t, dir, nil, "net", "policy")
	require.Zero(t, r.code, r.stderr)
	require.NotContains(t, prose(r.stdout), "Egress allows")
}

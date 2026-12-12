package detect_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/pkg/schema"
)

const linkedRef = "abcdefghijklmnopqrst"

func supabaseTree(extra map[string]string) map[string]string {
	files := map[string]string{
		"package.json": `{"name":"shop","scripts":{"start":"next start"},
			"dependencies":{"next":"15.1.0","@supabase/supabase-js":"2.45.0"}}`,
		"supabase/config.toml": "[api]\nport = 54321\n",
	}
	for name, body := range extra {
		files[name] = body
	}
	return files
}

// database.project is required by the Supabase provider and af init left it
// out, so the first af up after an init failed on a key the repository could
// have answered. It is taken from the two places the Supabase CLI writes it,
// and only when it has the shape of a reference: the value becomes part of a
// host name an environment is refused by, so a wrong one is a wrong project.
func TestSupabase_TheProjectReferenceIsReadFromTheRepository(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		files map[string]string
		want  string
	}{
		"the file supabase link writes": {
			files: map[string]string{"supabase/.temp/project-ref": linkedRef + "\n"},
			want:  linkedRef,
		},
		"project_id in config.toml": {
			files: map[string]string{"supabase/config.toml": "project_id = \"" + linkedRef + "\"\n[api]\nport = 1\n"},
			want:  linkedRef,
		},
		"project_id with single quotes, spacing and a comment": {
			files: map[string]string{"supabase/config.toml": "  project_id='" + linkedRef + "'   # linked\n"},
			want:  linkedRef,
		},
		"the linked reference wins over a config.toml that names another": {
			files: map[string]string{
				"supabase/.temp/project-ref": linkedRef,
				"supabase/config.toml":       "project_id = \"zzzzzzzzzzzzzzzzzzzz\"\n",
			},
			want: linkedRef,
		},
		"a linked file that is not a reference falls through to config.toml": {
			files: map[string]string{
				"supabase/.temp/project-ref": "not a ref",
				"supabase/config.toml":       "project_id = \"" + linkedRef + "\"\n",
			},
			want: linkedRef,
		},

		// Everything below is something that is not a reference, and is
		// refused rather than written into the manifest.
		"a project name from supabase init":        {files: map[string]string{"supabase/config.toml": "project_id = \"my-shop\"\n"}},
		"twenty characters with a digit":           {files: map[string]string{"supabase/config.toml": "project_id = \"abcdefghijklmnopqrs1\"\n"}},
		"twenty characters with an upper case one": {files: map[string]string{"supabase/config.toml": "project_id = \"Abcdefghijklmnopqrst\"\n"}},
		"nineteen letters":                         {files: map[string]string{"supabase/.temp/project-ref": linkedRef[:19]}},
		"twenty one letters":                       {files: map[string]string{"supabase/.temp/project-ref": linkedRef + "u"}},
		"a longer key that begins the same way": {
			files: map[string]string{"supabase/config.toml": "project_id_alias = \"" + linkedRef + "\"\n"}},
		"a key of the same name under a table": {
			files: map[string]string{"supabase/config.toml": "[remotes.staging]\nproject_id = \"" + linkedRef + "\"\n"}},
		"a host name in place of a reference": {
			files: map[string]string{"supabase/.temp/project-ref": "evil.example/aaaaaaa"}},
		"nothing at all": {},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			db := run(t, "shop", supabaseTree(tc.files)).Draft.Database
			require.Equal(t, schema.DBSupabase, db.Provider)
			require.Equal(t, tc.want, db.Project)
		})
	}
}

func TestSupabase_ADatabaseOnThePlatformGetsNoWildcardRule(t *testing.T) {
	t.Parallel()
	files := supabaseTree(map[string]string{
		"supabase/.temp/project-ref": linkedRef,
		// Never read, whatever it holds: a manifest is no place for a key.
		"supabase/.temp/service-role-key": "eyJhbGciOiJIUzI1NiJ9.secret.sig",
		".env":                            "SUPABASE_SERVICE_ROLE_KEY=eyJhbGciOiJIUzI1NiJ9.secret.sig\n",
	})
	draft := run(t, "shop", files).Draft
	require.Equal(t, schema.DBSupabase, draft.Database.Provider)
	for _, rule := range draft.Egress.Rules {
		require.NotContains(t, rule.Host, "supabase", "a rule for the platform was drafted: %+v", rule)
	}
	require.Equal(t, linkedRef, draft.Database.Project)
	requireDraftValidates(t, draft, files)
}

// The same application with its database somewhere else. Supabase is then a
// service it calls, and the rule and its mode are the ones drafted before.
func TestSupabase_AsOnlyAnSDKTheWildcardRulesAreStillDrafted(t *testing.T) {
	t.Parallel()
	files := supabaseTree(nil)
	delete(files, "supabase/config.toml")
	draft := run(t, "shop", files).Draft
	require.NotEqual(t, schema.DBSupabase, draft.Database.Provider)
	require.Empty(t, draft.Database.Project)

	hosts := map[string]schema.Mode{}
	for _, rule := range draft.Egress.Rules {
		hosts[rule.Host] = rule.Mode
	}
	// The docker provider no longer drafts an allow rule for Supabase, because
	// an allow would send the environment's keys to production. Storage is
	// answered by the in-sidecar emulator, and .in is left to the default.
	require.Equal(t, schema.ModeEmulate, hosts["*.supabase.co"])
	require.NotContains(t, hosts, "*.supabase.in")
}

// With a docker database, the Storage host is answered by the in-sidecar
// emulator and only /storage/v1 is routed to it. Nothing else on Supabase is
// allowed through, because an allow would carry production keys to production.
func TestSupabase_WithADockerDatabaseStorageIsEmulatedOnlyUnderItsPath(t *testing.T) {
	t.Parallel()
	files := supabaseTree(nil)
	delete(files, "supabase/config.toml")
	draft := run(t, "shop", files).Draft
	require.Equal(t, schema.DBDocker, draft.Database.Provider)

	var storage []schema.EgressRule
	for _, rule := range draft.Egress.Rules {
		require.NotEqual(t, "*.supabase.in", rule.Host,
			"the .in host must fall to the default block with a docker database")
		if strings.Contains(rule.Host, "supabase") {
			require.Equal(t, schema.ModeEmulate, rule.Mode,
				"no Supabase host may be allowed through to production: %+v", rule)
			storage = append(storage, rule)
		}
	}
	require.Len(t, storage, 1)
	require.Equal(t, "*.supabase.co", storage[0].Host)
	require.Equal(t, "supabase-storage", storage[0].Emulator)
	require.Equal(t, []string{"/storage/v1"}, storage[0].Paths)
	require.NotEmpty(t, storage[0].Note)
	requireDraftValidates(t, draft, files)
}

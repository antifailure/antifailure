package env

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	supabasedb "github.com/antifailure/antifailure/engine/internal/db/supabase"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The sixth Posthouse proof refused every Supabase golden because a branch's own
// platform tables hold rows from the first minute, and a security review found
// the replacement comparison in one caller's closure only: the seed ran after
// it, and the seeded golden path never saw it. The decision lives in
// maskDatabase now, which every path goes through, and each path is run here.

const supabaseShapedCandidate = `
CREATE SCHEMA auth; CREATE SCHEMA storage;
CREATE TABLE auth.users (id uuid PRIMARY KEY, email text);
CREATE TABLE auth.identities (id uuid PRIMARY KEY, provider text);
CREATE TABLE auth.schema_migrations (version text PRIMARY KEY);
INSERT INTO auth.schema_migrations VALUES ('20171026211738'), ('20171026211808');
CREATE TABLE storage.buckets (id text PRIMARY KEY);
INSERT INTO storage.buckets VALUES ('avatars');
CREATE TABLE auth.refresh_tokens (id bigint PRIMARY KEY, token text UNIQUE);
INSERT INTO auth.refresh_tokens VALUES (1, 'branch-own-token-1');
`

func supabaseRules(t *testing.T) *masking.RuleSet {
	t.Helper()
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	return rs.WithCarriedTables(supabasedb.CarriedPlatformTables())
}

func tokens(t *testing.T, url secrets.Value) []string {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url.Reveal())
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	rows, err := conn.Query(t.Context(), `SELECT token FROM auth.refresh_tokens ORDER BY id`)
	require.NoError(t, err)
	defer rows.Close()
	var out []string
	for rows.Next() {
		var v string
		require.NoError(t, rows.Scan(&v))
		out = append(out, v)
	}
	return out
}

func write(t *testing.T, url secrets.Value, sql string) {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url.Reveal())
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	_, err = conn.Exec(t.Context(), sql)
	require.NoError(t, err)
}

// path is one way of running the mask step on a candidate: given what the
// provider reported before anything was written (nil for none), mask it.
type path struct {
	name string
	run  func(t *testing.T, o *Orchestrator, url secrets.Value, baseline map[string]string) error
}

// keepsTokens leaves the table to the masking, which is what these tests look at. It
// would be emptied first.
var keepsTokens = &schema.Auth{KeepSessions: []string{"auth.refresh_tokens"}}

func maskPaths() []path {
	key := func(t *testing.T) *masking.Key { return maskEventsKey(t) }
	return []path{
		{"maskDatabase directly", func(t *testing.T, o *Orchestrator, url secrets.Value, b map[string]string) error {
			o.opts.Manifest = &schema.Manifest{Name: "app", Auth: keepsTokens}
			_, _, err := o.maskDatabase(t.Context(), maskPolicySession(t, o), url, key(t), supabaseRules(t), "h", b)
			return err
		}},
		{"the refresh path's Mask hook", func(t *testing.T, o *Orchestrator, url secrets.Value, b map[string]string) error {
			o.opts.Manifest = &schema.Manifest{Name: "app", Auth: keepsTokens}
			spec := o.refreshGoldenSpec(maskPolicySession(t, o), key(t), supabaseRules(t), "h", provenance{}, url, &GoldenResult{})
			if b != nil {
				spec.Baseline(b)
			}
			return spec.Mask(t.Context(), url)
		}},
		{"the seeded golden path's Mask hook", func(t *testing.T, o *Orchestrator, url secrets.Value, b map[string]string) error {
			o.opts.Manifest = &schema.Manifest{Name: "app", Auth: keepsTokens}
			spec := o.seedGoldenSpec(maskPolicySession(t, o), "", key(t), supabaseRules(t), "h", "digest")
			if b != nil {
				spec.Baseline(b)
			}
			return spec.Mask(t.Context(), url)
		}},
	}
}

func TestMasking_EveryPathComparesThePlatformTablesBeforeLeavingThemAlone(t *testing.T) {
	for _, p := range maskPaths() {
		t.Run(p.name, func(t *testing.T) {
			t.Run("the branch's own rows, untouched, are left alone", func(t *testing.T) {
				url := maskEventsDatabase(t, supabaseShapedCandidate)
				o := maskEventsOrchestrator(t)
				baseline, err := supabasedb.PlatformFingerprints(t.Context(), url)
				require.NoError(t, err)
				require.NoError(t, p.run(t, o, url, baseline))
				require.Equal(t, []string{"branch-own-token-1"}, tokens(t, url), "nothing wrote to the table, so it is the branch's own")
			})
			t.Run("a table written after the baseline is masked by its rules (the copy, or a seed)", func(t *testing.T) {
				url := maskEventsDatabase(t, supabaseShapedCandidate)
				o := maskEventsOrchestrator(t)
				baseline, err := supabasedb.PlatformFingerprints(t.Context(), url)
				require.NoError(t, err)
				write(t, url, `INSERT INTO auth.refresh_tokens VALUES (2, 'production-token-2')`)
				require.NoError(t, p.run(t, o, url, baseline))
				for _, v := range tokens(t, url) {
					require.NotContains(t, v, "token", "a token that reached a table the copy was meant to leave alone is masked: %s", v)
				}
			})
			t.Run("rows replaced one for one are a change", func(t *testing.T) {
				url := maskEventsDatabase(t, supabaseShapedCandidate)
				o := maskEventsOrchestrator(t)
				baseline, err := supabasedb.PlatformFingerprints(t.Context(), url)
				require.NoError(t, err)
				write(t, url, `DELETE FROM auth.refresh_tokens; INSERT INTO auth.refresh_tokens VALUES (1, 'production-token-1')`)
				require.NoError(t, p.run(t, o, url, baseline))
				require.NotContains(t, tokens(t, url)[0], "token")
			})
			t.Run("with no baseline nothing is exempt", func(t *testing.T) {
				url := maskEventsDatabase(t, supabaseShapedCandidate)
				o := maskEventsOrchestrator(t)
				require.NoError(t, p.run(t, o, url, nil))
				require.NotEqual(t, []string{"branch-own-token-1"}, tokens(t, url), "no comparison was made, so its rules apply")
			})
		})
	}
}

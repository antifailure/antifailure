package masking_test

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/masking"
)

// setupFixtureDDL is a synthetic schema with the column shapes and constraints
// of the Posthouse schema that `af mask init` used to ask about one column at a
// time. Every name and value in it is invented; nothing came from a real
// database, and no real person's value is in it.
const setupFixtureDDL = `
CREATE TABLE brands (
  id uuid PRIMARY KEY,
  name text NOT NULL,
  accent text NOT NULL CHECK (accent ~ '^#[0-9a-fA-F]{6}$'),
  owner_email text NOT NULL
);
CREATE TABLE posts (
  id uuid PRIMARY KEY,
  brand_id uuid NOT NULL REFERENCES brands(id),
  lease_token uuid,
  slot_key text NOT NULL CHECK (slot_key ~ '^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$'),
  caption text
);
CREATE TABLE ai_conversations (
  id uuid PRIMARY KEY,
  run_token uuid,
  body text
);
CREATE TABLE analytics_events (
  id bigint PRIMARY KEY,
  name text NOT NULL CHECK (name ~ '^\$?[a-z][a-z0-9_.:-]{0,79}$'),
  props jsonb NOT NULL DEFAULT '{}'
);
CREATE TABLE analytics_recording_chunks (
  id bigint PRIMARY KEY,
  path text NOT NULL UNIQUE CHECK (path ~ '^\d{4}-\d{2}-\d{2}/[0-9a-f-]{36}/[0-9]{1,16}-[0-9a-f]{16,64}\.json\.gz$')
);
CREATE TABLE spend_snapshots (
  id bigint PRIMARY KEY,
  source text NOT NULL CHECK (source = 'azure'::text),
  amount_cents integer NOT NULL
);
CREATE TABLE maker_accounts (
  id text PRIMARY KEY,
  provider text NOT NULL,
  CONSTRAINT maker_accounts_provider_check CHECK (provider = ANY (ARRAY['claude'::text, 'codex'::text, 'cursor'::text])),
  CONSTRAINT maker_accounts_id_check CHECK (id ~ '^(claude|codex|cursor)-(3|[0-9a-f]{8})$' AND split_part(id, '-', 1) = provider)
);
CREATE TABLE mcp_oauth_codes (
  hash text PRIMARY KEY,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE TABLE mcp_oauth_tokens (
  id bigint PRIMARY KEY,
  code_hash text REFERENCES mcp_oauth_codes(hash)
);`

// setupFixtureSeedSQL puts five invented rows in every table (three for
// maker_accounts, one per provider). Hashes are 64 hex digits built from
// to_hex, so they satisfy nothing but are shaped like the real ones.
const setupFixtureSeedSQL = `
INSERT INTO brands (id, name, accent, owner_email) VALUES
  ('10000000-0000-4000-8000-000000000001', 'Fixture Brand One', '#a1b2c3', 'owner1@example.com'),
  ('10000000-0000-4000-8000-000000000002', 'Fixture Brand Two', '#d4e5f6', 'owner2@example.com'),
  ('10000000-0000-4000-8000-000000000003', 'Fixture Brand Three', '#0a0b0c', 'owner3@example.test'),
  ('10000000-0000-4000-8000-000000000004', 'Fixture Brand Four', '#ffeedd', 'owner4@example.invalid'),
  ('10000000-0000-4000-8000-000000000005', 'Fixture Brand Five', '#123abc', 'owner5@example.com');
INSERT INTO posts (id, brand_id, lease_token, slot_key, caption) VALUES
  ('20000000-0000-4000-8000-000000000001', '10000000-0000-4000-8000-000000000001', '30000000-0000-4000-8000-000000000001', '2026-03-04T05:06', 'Invented caption one'),
  ('20000000-0000-4000-8000-000000000002', '10000000-0000-4000-8000-000000000002', '30000000-0000-4000-8000-000000000002', '2026-03-04T05:07', 'Invented caption two'),
  ('20000000-0000-4000-8000-000000000003', '10000000-0000-4000-8000-000000000003', '30000000-0000-4000-8000-000000000003', '2026-03-05T09:00', 'Invented caption three'),
  ('20000000-0000-4000-8000-000000000004', '10000000-0000-4000-8000-000000000004', '30000000-0000-4000-8000-000000000004', '2026-03-06T12:30', 'Invented caption four'),
  ('20000000-0000-4000-8000-000000000005', '10000000-0000-4000-8000-000000000005', '30000000-0000-4000-8000-000000000005', '2026-03-07T18:45', 'Invented caption five');
INSERT INTO ai_conversations (id, run_token, body) VALUES
  ('40000000-0000-4000-8000-000000000001', '50000000-0000-4000-8000-000000000001', 'Invented body one'),
  ('40000000-0000-4000-8000-000000000002', '50000000-0000-4000-8000-000000000002', 'Invented body two'),
  ('40000000-0000-4000-8000-000000000003', '50000000-0000-4000-8000-000000000003', 'Invented body three'),
  ('40000000-0000-4000-8000-000000000004', '50000000-0000-4000-8000-000000000004', 'Invented body four'),
  ('40000000-0000-4000-8000-000000000005', '50000000-0000-4000-8000-000000000005', 'Invented body five');
INSERT INTO analytics_events (id, name, props) VALUES
  (1, 'page_view', '{"plan": "invented"}'),
  (2, 'signup_done', '{}'),
  (3, '$pageview', '{}'),
  (4, 'checkout_started', '{}'),
  (5, 'button_click', '{}');
INSERT INTO analytics_recording_chunks (id, path) VALUES
  (1, '2026-01-02/123e4567-e89b-12d3-a456-426614174000/17-0123456789abcdef0123456789abcdef.json.gz'),
  (2, '2026-01-02/123e4567-e89b-12d3-a456-426614174001/18-0123456789abcdef0123456789abcdef.json.gz'),
  (3, '2026-01-03/123e4567-e89b-12d3-a456-426614174002/19-0123456789abcdef0123456789abcdef.json.gz'),
  (4, '2026-01-04/123e4567-e89b-12d3-a456-426614174003/20-0123456789abcdef0123456789abcdef.json.gz'),
  (5, '2026-01-05/123e4567-e89b-12d3-a456-426614174004/21-0123456789abcdef0123456789abcdef.json.gz');
INSERT INTO spend_snapshots (id, source, amount_cents) VALUES
  (1, 'azure', 1200), (2, 'azure', 3400), (3, 'azure', 5600), (4, 'azure', 7800), (5, 'azure', 9900);
INSERT INTO maker_accounts (id, provider) VALUES
  ('claude-3', 'claude'), ('codex-3a1b2c3d', 'codex'), ('cursor-9f8e7d6c', 'cursor');
INSERT INTO mcp_oauth_codes (hash) SELECT lpad(to_hex(n * 7919), 64, 'c') FROM generate_series(1, 5) AS n;
INSERT INTO mcp_oauth_tokens (id, code_hash) SELECT n, lpad(to_hex(n * 7919), 64, 'c') FROM generate_series(1, 5) AS n;`

// fixtureChecks are the CHECK expressions the fixture's masked columns must
// still satisfy after a run. The database enforces them on every UPDATE, so a
// violation would fail the run; these queries say it again from the outside.
var fixtureChecks = []string{
	`SELECT count(*) FROM brands WHERE NOT (accent ~ '^#[0-9a-fA-F]{6}$')`,
	`SELECT count(*) FROM posts WHERE NOT (slot_key ~ '^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$')`,
	`SELECT count(*) FROM analytics_events WHERE NOT (name ~ '^\$?[a-z][a-z0-9_.:-]{0,79}$')`,
	`SELECT count(*) FROM analytics_recording_chunks WHERE NOT (path ~ '^\d{4}-\d{2}-\d{2}/[0-9a-f-]{36}/[0-9]{1,16}-[0-9a-f]{16,64}\.json\.gz$')`,
	`SELECT count(*) FROM spend_snapshots WHERE NOT (source = 'azure'::text)`,
}

// fixtureMaskedColumns are the columns the drafted rules must mask, keyed by
// schema qualified table and column, the way DraftRules writes them. Each one
// has a value that must change in a run.
var fixtureMaskedColumns = []string{
	"public.brands.accent",
	"public.posts.slot_key",
	"public.posts.lease_token",
	"public.ai_conversations.run_token",
	"public.analytics_events.name",
	"public.analytics_recording_chunks.path",
}

// seedFixture runs the seed rows into a database made from setupFixtureDDL.
func seedFixture(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	_, err := conn.Exec(context.Background(), setupFixtureSeedSQL)
	require.NoError(t, err, "seed the setup fixture")
}

// fixtureDraft is what the steps of `af mask init` produce: the catalog, the
// assignments the built in rules and the database's probes decide, and the
// draft rules written from them.
type fixtureDraft struct {
	tables      []masking.Table
	assignments []masking.Assignment
	// refused are drafted rules the plan will refuse, as DraftRefusals finds them.
	refused []masking.Assignment
	rules   []masking.Rule
}

// draftFixture does what Orchestrator.MaskDraft does, with the built in rules
// alone and the Postgres prober, then checks the drafted file against the plan
// the same way MaskDraft does. The configure step only returns its argument,
// because the fixture has no provider facts to add.
func draftFixture(t *testing.T, conn *pgx.Conn) fixtureDraft {
	t.Helper()
	ctx := context.Background()
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.WithDeferredKeys().Probing(masking.NewPostgresProber(conn)).Assign(tables)
	refused, err := masking.DraftRefusals(tables, assignments, func(rs *masking.RuleSet) (*masking.RuleSet, error) {
		return rs, nil
	}, masking.NewPostgresProber(conn))
	require.NoError(t, err)
	return fixtureDraft{
		tables:      tables,
		assignments: assignments,
		refused:     refused,
		rules:       masking.DraftRules(tables, assignments),
	}
}

// rulesFileDocument is the shape the engine's own loader reads masking.yaml
// into (env.Orchestrator.rules). That loader is unexported, so this decodes
// the same way with the same library.
type rulesFileDocument struct {
	Rules []masking.Rule `yaml:"rules"`
}

// writeAndLoadRules writes rules as the masking.yaml `af mask init` writes,
// then reads that file back the way the engine reads it.
func writeAndLoadRules(t *testing.T, tables []masking.Table, rules []masking.Rule) []masking.Rule {
	t.Helper()
	columns := 0
	for _, tb := range tables {
		columns += len(tb.Columns)
	}
	path := filepath.Join(t.TempDir(), "masking.yaml")
	body := masking.RulesFile(rules, "the setup fixture", len(tables), columns)
	require.NoError(t, os.WriteFile(path, []byte(body), 0o600))
	read, err := os.ReadFile(path)
	require.NoError(t, err)
	var file rulesFileDocument
	require.NoError(t, yaml.Unmarshal(read, &file), "the written masking.yaml must load")
	return file.Rules
}

// assignWith decides every column with the given user rules, probing the
// database the way `af mask plan` does.
func assignWith(t *testing.T, conn *pgx.Conn, tables []masking.Table, rules []masking.Rule) []masking.Assignment {
	t.Helper()
	rs, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	return rs.WithDeferredKeys().Probing(masking.NewPostgresProber(conn)).Assign(tables)
}

// columnKey names a column the way the plan and DraftRules do.
func columnKey(a masking.Assignment) string {
	return a.Table.String() + "." + a.Column.Name
}

// transformFor returns the transform the drafted rules give one column, and
// fails if no rule names it.
func transformFor(t *testing.T, rules []masking.Rule, qualified string) string {
	t.Helper()
	for _, r := range rules {
		if r.Table+"."+r.Column == qualified {
			return r.Transform
		}
	}
	require.Failf(t, "no drafted rule", "%s has no rule in the draft", qualified)
	return ""
}

// snapshotColumn reads a column keyed by key, as text, so the before and after
// values of every row can be compared. mcp_oauth_codes has no id, so its key
// is its hash.
func snapshotColumn(t *testing.T, conn *pgx.Conn, table, key, column string) map[string]string {
	t.Helper()
	sql := "SELECT " + pgx.Identifier{key}.Sanitize() + "::text, " + pgx.Identifier{column}.Sanitize() +
		"::text FROM " + pgx.Identifier{table}.Sanitize() + " ORDER BY " + pgx.Identifier{key}.Sanitize()
	rows, err := conn.Query(context.Background(), sql)
	require.NoError(t, err)
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, value string
		require.NoError(t, rows.Scan(&id, &value))
		out[id] = value
	}
	require.NoError(t, rows.Err())
	require.NotEmpty(t, out, table)
	return out
}

// queryCount runs a query that returns one integer.
func queryCount(t *testing.T, conn *pgx.Conn, sql string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, conn.QueryRow(context.Background(), sql).Scan(&n), sql)
	return n
}

// withRule returns rules with every rule for the same table and column as one
// of replacements removed, and the replacements appended, which is what a
// person editing masking.yaml does.
func withRule(rules []masking.Rule, replacements ...masking.Rule) []masking.Rule {
	var out []masking.Rule
	for _, r := range rules {
		replaced := false
		for _, n := range replacements {
			if r.Table == n.Table && r.Column == n.Column {
				replaced = true
			}
		}
		if !replaced {
			out = append(out, r)
		}
	}
	return append(out, replacements...)
}

// refusedNames lists the columns DraftRefusals returns, qualified.
func refusedNames(refused []masking.Assignment) []string {
	var names []string
	for _, a := range refused {
		names = append(names, columnKey(a))
	}
	return names
}

// undecidedNames lists the columns Undecided returns, qualified.
func undecidedNames(assignments []masking.Assignment) []string {
	var names []string
	for _, a := range masking.Undecided(assignments) {
		names = append(names, columnKey(a))
	}
	return names
}

// TestSetupFixture_QuestionsAsked is the question count that `af mask init`
// now leaves for a schema of this shape: the built in rules and the probes
// settle every column except the ones the database itself forbids.
func TestSetupFixture_QuestionsAsked(t *testing.T) {
	conn, done := openLiveDatabase(t, setupFixtureDDL)
	defer done()
	seedFixture(t, conn)
	draft := draftFixture(t, conn)

	// What init lists: the built in rules' own decisions plus the drafted rules
	// the plan will refuse. maker_accounts.id is open because its CHECK ties it
	// to provider. mcp_oauth_codes.hash is no longer open: its key is referenced
	// by mcp_oauth_tokens.code_hash without ON UPDATE CASCADE, but the draft writes
	// no rule for that child, so the child takes the parent's hash_hex and the
	// pair is masked together (WithDeferredKeys).
	undecided := append(undecidedNames(draft.assignments), refusedNames(draft.refused)...)
	sort.Strings(undecided)
	t.Logf("undecided columns after init: %d %v", len(undecided), undecided)
	require.Equal(t, []string{"public.maker_accounts.id"}, undecided)

	reloaded := writeAndLoadRules(t, draft.tables, draft.rules)
	after := assignWith(t, conn, draft.tables, reloaded)
	var problems []string
	for _, a := range masking.Problems(after) {
		problems = append(problems, columnKey(a))
	}
	t.Logf("problems after the draft is reloaded as user rules: %d %v", len(problems), problems)
	// The same two columns init listed, now seen from the plan. The refusal for
	// mcp_oauth_codes.hash names its foreign key.
	require.ElementsMatch(t, undecided, problems)
	for _, a := range masking.Problems(after) {
		if columnKey(a) == "public.mcp_oauth_codes.hash" {
			require.Contains(t, a.Problem, "mcp_oauth_tokens_code_hash_fkey")
		}
	}

	require.Equal(t, "uuid_remap", transformFor(t, draft.rules, "public.posts.lease_token"))
	require.Equal(t, "uuid_remap", transformFor(t, draft.rules, "public.ai_conversations.run_token"))
	for _, c := range []string{"public.brands.accent", "public.posts.slot_key", "public.analytics_events.name", "public.analytics_recording_chunks.path"} {
		require.True(t, strings.HasPrefix(transformFor(t, draft.rules, c), "matches:"), c)
	}
	require.Equal(t, "matches:^azure$", transformFor(t, draft.rules, "public.spend_snapshots.source"))
	for _, c := range append(append([]string{}, fixtureMaskedColumns...), "public.spend_snapshots.source") {
		require.NotEqual(t, masking.PreserveTransform, transformFor(t, draft.rules, c), c)
	}
}

// TestSetupFixture_RulesFileRoundTrips checks that the masking.yaml the draft
// writes loads back into the same rules, and that the rule set accepts each.
func TestSetupFixture_RulesFileRoundTrips(t *testing.T) {
	conn, done := openLiveDatabase(t, setupFixtureDDL)
	defer done()
	seedFixture(t, conn)
	draft := draftFixture(t, conn)

	loaded := writeAndLoadRules(t, draft.tables, draft.rules)
	require.Len(t, loaded, len(draft.rules))
	for i, r := range draft.rules {
		require.Equal(t, r.Table, loaded[i].Table)
		require.Equal(t, r.Column, loaded[i].Column)
		require.Equal(t, r.Transform, loaded[i].Transform)
	}
	_, err := masking.NewRuleSet(loaded)
	require.NoError(t, err, "every drafted rule must be accepted by the rule set")
}

// TestSetupFixture_MaskingRunsAndReplacesValues builds the plan from the drafted
// rules plus user rules for the columns the draft leaves as questions, runs it,
// and reads the data back.
func TestSetupFixture_MaskingRunsAndReplacesValues(t *testing.T) {
	conn, done := openLiveDatabase(t, setupFixtureDDL)
	defer done()
	seedFixture(t, conn)
	draft := draftFixture(t, conn)

	// The draft writes hash_hex for mcp_oauth_codes.hash, which the plan
	// refuses (see QuestionsAsked), so the user's preserve replaces that rule
	// rather than being added beside it. maker_accounts.id needs its own
	// decision because its CHECK reads provider.
	rules := withRule(writeAndLoadRules(t, draft.tables, draft.rules),
		masking.Rule{Table: "public.maker_accounts", Column: "id", Transform: "preserve", Why: "a provider and a short id, kept as the account name"},
		masking.Rule{Table: "public.mcp_oauth_codes", Column: "hash", Transform: "preserve", Why: "the key the token table refers to, which must not change"},
	)
	plan := masking.BuildPlan(draft.tables, assignWith(t, conn, draft.tables, rules), "setup-fixture")
	require.True(t, plan.Runnable(), masking.DescribeProblems(plan.Problems))

	before := map[string]map[string]string{}
	for _, c := range [][2]string{
		{"brands", "accent"}, {"posts", "slot_key"}, {"posts", "lease_token"},
		{"ai_conversations", "run_token"}, {"analytics_events", "name"}, {"analytics_recording_chunks", "path"},
	} {
		before[c[0]+"."+c[1]] = snapshotColumn(t, conn, c[0], "id", c[1])
	}
	hashesBefore := snapshotColumn(t, conn, "mcp_oauth_codes", "hash", "hash")
	accountsBefore := snapshotColumn(t, conn, "maker_accounts", "id", "id")

	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	res, err := exec.Apply(context.Background(), conn, plan)
	require.NoError(t, err)
	require.False(t, res.Refused)
	t.Logf("run rewrote %d tables and %d rows", res.Tables, res.Rows)

	for _, c := range [][2]string{
		{"brands", "accent"}, {"posts", "slot_key"}, {"posts", "lease_token"},
		{"ai_conversations", "run_token"}, {"analytics_events", "name"}, {"analytics_recording_chunks", "path"},
	} {
		name := c[0] + "." + c[1]
		after := snapshotColumn(t, conn, c[0], "id", c[1])
		require.Len(t, after, len(before[name]), name)
		for id, old := range before[name] {
			require.NotEqual(t, old, after[id], "%s row %s still holds the value it was given", name, id)
		}
	}
	for _, check := range fixtureChecks {
		require.Zero(t, queryCount(t, conn, check), check)
	}
	require.Zero(t, queryCount(t, conn,
		`SELECT count(*) FROM posts p WHERE NOT EXISTS (SELECT 1 FROM brands b WHERE b.id = p.brand_id)`),
		"posts.brand_id no longer points at a brand")
	require.Zero(t, queryCount(t, conn,
		`SELECT count(*) FROM mcp_oauth_tokens t WHERE t.code_hash IS NOT NULL AND NOT EXISTS (SELECT 1 FROM mcp_oauth_codes c WHERE c.hash = t.code_hash)`),
		"a token points at a code that is not there")
	// mcp_oauth_tokens.code_hash accepts NULL and references a hash the draft
	// preserves, so it holds that same value and keeps it. It used to be emptied,
	// and every token lost its code for nothing.
	require.Equal(t, int64(5), queryCount(t, conn, `SELECT count(*) FROM mcp_oauth_tokens JOIN mcp_oauth_codes ON mcp_oauth_codes.hash = mcp_oauth_tokens.code_hash`))
	require.Equal(t, hashesBefore, snapshotColumn(t, conn, "mcp_oauth_codes", "hash", "hash"), "the preserved hashes changed")
	require.Equal(t, accountsBefore, snapshotColumn(t, conn, "maker_accounts", "id", "id"), "the preserved account ids changed")
	require.Zero(t, queryCount(t, conn, `SELECT count(*) FROM spend_snapshots WHERE source <> 'azure'`))

	// The same key and the same plan on a second copy give the same values.
	copyConn, copyDone := openLiveDatabase(t, setupFixtureDDL)
	defer copyDone()
	seedFixture(t, copyConn)
	secondExec, err := masking.NewExecutor(masking.ExecutorOptions{Key: testKey(t), Clock: clock.New()})
	require.NoError(t, err)
	_, err = secondExec.Apply(context.Background(), copyConn, plan)
	require.NoError(t, err)
	require.Equal(t, snapshotColumn(t, conn, "posts", "id", "slot_key"), snapshotColumn(t, copyConn, "posts", "id", "slot_key"),
		"the same key must mask the same value the same way")
}

// TestSetupFixture_FalsificationWithoutUUIDDefaultIsRefused proves the
// round trip can fail: a hash_hex rule on a uuid column must make the plan
// refuse, and the refusal must name uuid.
func TestSetupFixture_FalsificationWithoutUUIDDefaultIsRefused(t *testing.T) {
	conn, done := openLiveDatabase(t, setupFixtureDDL)
	defer done()
	seedFixture(t, conn)
	draft := draftFixture(t, conn)

	var rules []masking.Rule
	for _, r := range writeAndLoadRules(t, draft.tables, draft.rules) {
		if r.Table == "public.posts" && r.Column == "lease_token" {
			continue
		}
		rules = append(rules, r)
	}
	rules = append(rules, masking.Rule{Table: "public.posts", Column: "lease_token", Transform: "hash_hex", Why: "a hex digest"})
	plan := masking.BuildPlan(draft.tables, assignWith(t, conn, draft.tables, rules), "setup-fixture")
	require.False(t, plan.Runnable(), "hash_hex on a uuid column must not be runnable")
	require.Contains(t, masking.DescribeProblems(plan.Problems), "uuid")
	require.Contains(t, masking.DescribeProblems(plan.Problems), "posts.lease_token")
}

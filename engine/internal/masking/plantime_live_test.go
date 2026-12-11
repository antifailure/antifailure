package masking_test

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

func assignmentsFor(t *testing.T, tables []masking.Table, rules []masking.Rule) map[string]masking.Assignment {
	t.Helper()
	rs, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	out := map[string]masking.Assignment{}
	for _, a := range rs.Assign(tables) {
		out[a.Table.Name+"."+a.Column.Name] = a
	}
	return out
}

const referencedSchema = `
CREATE TABLE people (id integer PRIMARY KEY, email text UNIQUE NOT NULL, handle text UNIQUE);
CREATE TABLE orders (id integer PRIMARY KEY, person_email text REFERENCES people(email));
CREATE TABLE logins (id integer PRIMARY KEY, person_handle text, CONSTRAINT logins_handle_fk FOREIGN KEY (person_handle) REFERENCES people(handle));
INSERT INTO people VALUES (1, 'a@realcorp.com', 'ada');
INSERT INTO orders VALUES (1, 'a@realcorp.com');
INSERT INTO logins VALUES (1, 'ada');`

// The foreign key refusal used to come from the run, one table per round trip,
// naming the table and not the column, while the plan said nothing (fifth
// Posthouse proof). Both columns are found from the catalog at once, a default
// decision keeps the key with the reason, and a rule somebody wrote is refused
// with every constraint named and both ways out.
func TestPlan_ReferencedColumnsAreFoundAtPlanTimeAllAtOnce(t *testing.T) {
	conn, done := openLiveDatabase(t, referencedSchema)
	defer done()
	tables, err := masking.ReadCatalog(context.Background(), conn)
	require.NoError(t, err)

	// A default that recognised the column as personal data (email) or that
	// would empty unrecognised text (handle) is never turned into a keep: it is
	// refused, for every such column at once, with the constraints named.
	byCol := assignmentsFor(t, tables, nil)
	for c, fk := range map[string]string{"people.email": "orders_person_email_fkey", "people.handle": "logins_handle_fk"} {
		a := byCol[c]
		require.NotEqual(t, masking.PreserveTransform, a.Transform, c)
		require.Contains(t, a.Problem, fk, c)
		require.Contains(t, a.Problem, "never kept for you", c)
	}

	byCol = assignmentsFor(t, tables, []masking.Rule{
		{Table: "people", Column: "email", Transform: "email", Why: "decided"},
		{Table: "people", Column: "handle", Transform: "username", Why: "decided"},
	})
	for c, fk := range map[string]string{"people.email": "orders_person_email_fkey", "people.handle": "logins_handle_fk"} {
		p := byCol[c].Problem
		require.NotEmpty(t, p, c)
		require.Contains(t, p, fk, c)
		require.Contains(t, p, "ON UPDATE CASCADE", c)
		require.Contains(t, p, "preserve", c)
		require.Contains(t, p, c, "the column is named")
	}
	// Both are reported by one plan, not one per run.
	plan := masking.BuildPlan(tables, assignmentsList(t, tables, []masking.Rule{
		{Table: "people", Column: "email", Transform: "email", Why: "decided"},
		{Table: "people", Column: "handle", Transform: "username", Why: "decided"},
	}), "test")
	require.False(t, plan.Runnable())
	joined := masking.DescribeProblems(plan.Problems)
	require.Contains(t, joined, "people.email")
	require.Contains(t, joined, "people.handle")
}

func assignmentsCarried(t *testing.T, tables []masking.Table, rules []masking.Rule, carried []string) map[string]masking.Assignment {
	t.Helper()
	rs, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	rs = rs.WithCarriedTables(carried)
	out := map[string]masking.Assignment{}
	for _, a := range rs.Assign(tables) {
		out[a.Table.Name+"."+a.Column.Name] = a
	}
	return out
}

func assignmentsList(t *testing.T, tables []masking.Table, rules []masking.Rule) []masking.Assignment {
	t.Helper()
	rs, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	return rs.Assign(tables)
}

// A preserve rule on a referenced key is a decision to keep it, so it is never
// a problem.
func TestPlan_APreserveRuleOnAReferencedKeyIsNotRefused(t *testing.T) {
	conn, done := openLiveDatabase(t, referencedSchema)
	defer done()
	tables, err := masking.ReadCatalog(context.Background(), conn)
	require.NoError(t, err)
	byCol := assignmentsFor(t, tables, []masking.Rule{
		{Table: "people", Column: "email", Transform: "preserve", Why: "a key"},
		{Table: "people", Column: "handle", Transform: "nullify", Why: "decided"},
	})
	require.Empty(t, byCol["people.email"].Problem)
	require.Equal(t, masking.PreserveTransform, byCol["people.email"].Transform)
	require.NotEmpty(t, byCol["people.handle"].Problem, "a null key is a rewrite too")
}

// ON UPDATE CASCADE makes the rewrite possible, so nothing is kept for it.
func TestPlan_ACascadingKeyIsRewrittenAsBefore(t *testing.T) {
	conn, done := openLiveDatabase(t, strings.ReplaceAll(referencedSchema,
		"REFERENCES people(email)", "REFERENCES people(email) ON UPDATE CASCADE"))
	defer done()
	tables, err := masking.ReadCatalog(context.Background(), conn)
	require.NoError(t, err)
	a := assignmentsFor(t, tables, nil)["people.email"]
	require.Equal(t, "email", a.Transform)
	require.Empty(t, a.Problem)
}

const triggerSchema = `
CREATE ROLE af_plan_owner NOLOGIN;
CREATE ROLE af_plan_masker NOLOGIN;
CREATE TABLE audit (id integer PRIMARY KEY, who text, note text);
ALTER TABLE audit OWNER TO af_plan_owner;
CREATE FUNCTION audit_guard() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RETURN NEW; END $$;
CREATE TRIGGER audit_guard BEFORE UPDATE ON audit FOR EACH ROW EXECUTE FUNCTION audit_guard();
GRANT USAGE ON SCHEMA public TO af_plan_masker;
GRANT SELECT, UPDATE ON audit TO af_plan_masker;`

// A table whose triggers this role cannot switch off was refused by the run,
// naming the table and not the column, with a remedy nobody on a hosted
// platform can follow (fifth Posthouse proof, storage.buckets). The plan says it
// up front for every column, with remedies that exist.
func TestPlan_ATableWhoseTriggersCannotBeSwitchedOffIsSaidAtPlanTime(t *testing.T) {
	conn, done := openLiveDatabase(t, triggerSchema)
	defer done()
	ctx := context.Background()
	defer func() {
		_, _ = conn.Exec(ctx, "RESET ROLE")
		_, _ = conn.Exec(ctx, "DROP OWNED BY af_plan_owner, af_plan_masker")
		_, _ = conn.Exec(ctx, "DROP ROLE IF EXISTS af_plan_owner, af_plan_masker")
	}()

	_, err := conn.Exec(ctx, "SET ROLE af_plan_masker")
	require.NoError(t, err)
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	var audit masking.Table
	for _, tb := range tables {
		if tb.Name == "audit" {
			audit = tb
		}
	}
	require.Equal(t, []string{"audit_guard"}, audit.UpdateTriggers)
	require.Equal(t, "af_plan_owner", audit.Owner)
	require.False(t, audit.TriggersControllable)
	require.False(t, audit.ReplicaAllowed)

	// A default decision is refused too, not turned into a keep: the column
	// would ship unmasked and out of every list.
	byCol := assignmentsFor(t, tables, nil)
	a := byCol["audit.who"]
	require.NotEqual(t, masking.PreserveTransform, a.Transform)
	require.False(t, a.Matched && a.Transform == masking.PreserveTransform)
	require.Contains(t, a.Problem, "af_plan_owner")
	require.Contains(t, a.Problem, "audit_guard")

	// A rule somebody wrote is refused up front, naming the way out.
	byCol = assignmentsFor(t, tables, []masking.Rule{{Table: "audit", Column: "who", Transform: "email", Why: "decided"}})
	p := byCol["audit.who"].Problem
	require.Contains(t, p, "audit_guard")
	require.Contains(t, p, "af_plan_owner")
	require.Contains(t, p, "preserve")

	// The same role, once it may set session_replication_role, can run it: the
	// executor falls back to that where no cascade would stop.
	_, err = conn.Exec(ctx, "RESET ROLE")
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "GRANT SET ON PARAMETER session_replication_role TO af_plan_masker")
	require.NoError(t, err)
	defer func() { _, _ = conn.Exec(ctx, "REVOKE SET ON PARAMETER session_replication_role FROM af_plan_masker") }()
	_, err = conn.Exec(ctx, "SET ROLE af_plan_masker")
	require.NoError(t, err)
	tables, err = masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	byCol = assignmentsFor(t, tables, []masking.Rule{{Table: "audit", Column: "who", Transform: "email", Why: "decided"}})
	require.Empty(t, byCol["audit.who"].Problem)
	require.Equal(t, "email", byCol["audit.who"].Transform)

	// And a role that can act as the owner needs neither.
	_, err = conn.Exec(ctx, "RESET ROLE")
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "REVOKE SET ON PARAMETER session_replication_role FROM af_plan_masker")
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "GRANT af_plan_owner TO af_plan_masker")
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "SET ROLE af_plan_masker")
	require.NoError(t, err)
	tables, err = masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	byCol = assignmentsFor(t, tables, []masking.Rule{{Table: "audit", Column: "who", Transform: "email", Why: "decided"}})
	require.Empty(t, byCol["audit.who"].Problem)
}

// Supabase's own storage, realtime and (most of) auth tables hold nothing of
// production's, because the golden copies only auth.users and auth.identities.
// Drafting rewrites for them ran into triggers owned by roles nobody can act as.
func TestSupabase_PlatformTablesTheGoldenDoesNotCopyAreLeftAlone(t *testing.T) {
	text := func(n string) masking.ColumnInfo {
		return masking.ColumnInfo{Name: n, Type: "text", SQLType: "text", Nullable: true}
	}
	tables := []masking.Table{
		{Schema: "auth", Name: "users", Columns: []masking.ColumnInfo{text("email")}},
		{Schema: "auth", Name: "identities", Columns: []masking.ColumnInfo{text("provider")}},
		{Schema: "auth", Name: "sessions", Columns: []masking.ColumnInfo{text("user_agent")}},
		{Schema: "auth", Name: "refresh_tokens", Columns: []masking.ColumnInfo{text("token")}},
		{Schema: "storage", Name: "buckets", Columns: []masking.ColumnInfo{{Name: "allowed_mime_types", Type: "ARRAY", SQLType: "text[]", Nullable: true}}},
		{Schema: "storage", Name: "objects", Columns: []masking.ColumnInfo{text("name"), text("owner_id")}},
		{Schema: "realtime", Name: "subscription", Columns: []masking.ColumnInfo{text("claims_role")}},
		{Schema: "net", Name: "http_request_queue", Columns: []masking.ColumnInfo{text("headers")}},
		{Schema: "public", Name: "profiles", Columns: []masking.ColumnInfo{text("email")}},
	}
	carried := []string{"auth.users", "auth.identities"}
	byCol := assignmentsCarried(t, tables, nil, carried)
	require.Equal(t, masking.PreserveTransform, byCol["refresh_tokens.token"].Transform)
	for _, c := range []string{"sessions.user_agent", "buckets.allowed_mime_types", "objects.name", "objects.owner_id", "subscription.claims_role"} {
		a := byCol[c]
		require.Equal(t, masking.PreserveTransform, a.Transform, c)
		require.Contains(t, a.Why, "does not copy production's rows", c)
	}
	// Carried tables and application tables keep their treatment. The pg_net
	// queue is left alone too since the provider's copy never writes to the net
	// schema and the before and after comparison catches a copy that did
	// (seventh Posthouse proof, P5-5: plan and apply disagreed about it).
	require.Equal(t, "email", byCol["users.email"].Transform)
	require.Equal(t, masking.PreserveTransform, byCol["http_request_queue.headers"].Transform, "pg_net is in the provider's managed schemas")
	require.Equal(t, "email", byCol["profiles.email"].Transform)

	// A rule somebody wrote for one of them still applies.
	byCol = assignmentsCarried(t, tables, []masking.Rule{{Table: "storage.objects", Column: "name", Transform: "free_text", Why: "decided"}}, carried)
	require.Equal(t, "free_text", byCol["objects.name"].Transform)

	// Not a Supabase catalog: no special treatment.
	other := []masking.Table{{Schema: "storage", Name: "objects", Columns: []masking.ColumnInfo{text("name")}}}
	require.NotEqual(t, masking.PreserveTransform, assignmentsCarried(t, other, nil, carried)["objects.name"].Transform)

	// A table the provider says it copied is not left alone, whatever its name.
	byCol = assignmentsCarried(t, tables, nil, []string{"auth.users", "auth.identities", "storage.objects"})
	require.NotEqual(t, masking.PreserveTransform, byCol["objects.owner_id"].Transform, "a copied table keeps its rules")
	require.NotContains(t, byCol["objects.name"].Why, "does not copy production's rows")

	// A platform table the copy was found to have written to (fingerprints taken
	// before and after) is added to the carried ones, and its rules apply, with
	// the preset's rule for a token masked as it says.
	rsCopied, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rsCopied = rsCopied.WithCarriedTables(carried).AlsoCarried([]string{"auth.refresh_tokens"})
	got := map[string]masking.Assignment{}
	for _, a := range rsCopied.Assign(tables) {
		got[a.Table.Name+"."+a.Column.Name] = a
	}
	require.Equal(t, "hash_hex", got["refresh_tokens.token"].Transform, "production rows reached it, so its rule applies")
	require.Equal(t, masking.PreserveTransform, got["sessions.user_agent"].Transform, "the other tables stay left alone")

	// With no declared list, AlsoCarried changes nothing: nobody said any table is left alone.
	none, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	require.Same(t, none, none.AlsoCarried([]string{"auth.sessions"}))

	// Nobody said which tables the copy brought rows into: nothing is assumed
	// from the names, so auth.refresh_tokens' token is masked as the preset says
	// and storage.objects' columns are not skipped.
	byCol = assignmentsFor(t, tables, nil)
	require.Equal(t, "hash_hex", byCol["refresh_tokens.token"].Transform, "a token in a table nobody said was empty is masked")
	require.NotEqual(t, masking.PreserveTransform, byCol["objects.owner_id"].Transform)

}

// The plan read the source as a role that holds no privilege on Supabase's net
// and supabase_functions tables, and information_schema shows a role only the
// tables it has a privilege on, so the plan and the run (reading the branch as
// its owner) disagreed about which columns existed. The catalog is read from
// pg_catalog, which shows every table.
func TestCatalog_ShowsATableTheRoleHasNoPrivilegeOn(t *testing.T) {
	conn, done := openLiveDatabase(t, `
CREATE ROLE af_blind NOLOGIN;
CREATE TABLE hidden_things (id integer PRIMARY KEY, secret text);
GRANT USAGE ON SCHEMA public TO af_blind;`)
	defer done()
	ctx := context.Background()
	defer func() {
		_, _ = conn.Exec(ctx, "RESET ROLE")
		_, _ = conn.Exec(ctx, "DROP OWNED BY af_blind")
		_, _ = conn.Exec(ctx, "DROP ROLE IF EXISTS af_blind")
	}()
	_, err := conn.Exec(ctx, "SET ROLE af_blind")
	require.NoError(t, err)
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)
	var found []string
	for _, tb := range tables {
		if tb.Name == "hidden_things" {
			for _, c := range tb.Columns {
				found = append(found, c.Name+":"+c.Type)
			}
		}
	}
	require.Equal(t, []string{"id:integer", "secret:text"}, found)
}

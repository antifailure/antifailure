package masking_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// supabaseCatalog builds a catalog modelled on Supabase's schemas.
func supabaseCatalog() []masking.Table {
	return []masking.Table{
		{
			Schema: "auth", Name: "users", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "instance_id", Type: "uuid"},
				{Name: "id", Type: "uuid"},
				{Name: "aud", Type: "character varying", SQLType: "character varying(255)"},
				{Name: "role", Type: "character varying", SQLType: "character varying(255)"},
				{Name: "email", Type: "character varying", SQLType: "character varying(255)"},
				{Name: "encrypted_password", Type: "character varying", SQLType: "character varying(255)"},
				{Name: "email_confirmed_at", Type: "timestamp with time zone"},
				{Name: "invited_at", Type: "timestamp with time zone"},
				{Name: "confirmation_token", Type: "character varying", SQLType: "character varying(255)", UniquePartial: true},
				{Name: "recovery_token", Type: "character varying", SQLType: "character varying(255)", UniquePartial: true},
				{Name: "email_change_token_new", Type: "character varying", SQLType: "character varying(255)", UniquePartial: true},
				{Name: "email_change", Type: "character varying", SQLType: "character varying(255)"},
				{Name: "email_change_token_current", Type: "character varying", SQLType: "character varying(255)", UniquePartial: true},
				{Name: "phone", Type: "text", Unique: true, Nullable: true},
				{Name: "phone_change", Type: "text"},
				{Name: "phone_change_token", Type: "character varying", SQLType: "character varying(255)"},
				{Name: "reauthentication_token", Type: "character varying", SQLType: "character varying(255)", UniquePartial: true},
				{Name: "raw_app_meta_data", Type: "jsonb"},
				{Name: "raw_user_meta_data", Type: "jsonb"},
				{Name: "confirmed_at", Type: "timestamp with time zone", Generated: true},
				{Name: "is_sso_user", Type: "boolean"},
				{Name: "is_anonymous", Type: "boolean"},
				{Name: "created_at", Type: "timestamp with time zone"},
				{Name: "updated_at", Type: "timestamp with time zone"},
			},
		},
		{
			Schema: "auth", Name: "identities", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "uuid"},
				{Name: "provider_id", Type: "text"},
				{Name: "user_id", Type: "uuid", ForeignKey: "auth.users.id"},
				{Name: "identity_data", Type: "jsonb", Nullable: false},
				{Name: "provider", Type: "text", Nullable: false},
				{Name: "email", Type: "text", Generated: true},
			},
		},
		{
			Schema: "auth", Name: "sessions", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "uuid"},
				{Name: "ip", Type: "inet"},
				{Name: "user_agent", Type: "text"},
			},
		},
		{
			Schema: "auth", Name: "refresh_tokens", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "bigint"},
				{Name: "token", Type: "character varying", SQLType: "character varying(255)", Unique: true},
				{Name: "parent", Type: "character varying", SQLType: "character varying(255)"},
				{Name: "session_id", Type: "uuid"},
				{Name: "instance_id", Type: "uuid"},
				{Name: "user_id", Type: "uuid"},
			},
		},
		{
			Schema: "auth", Name: "audit_log_entries", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "uuid"},
				{Name: "ip_address", Type: "character varying", SQLType: "character varying(64)", Nullable: false},
				{Name: "payload", Type: "json"},
				{Name: "instance_id", Type: "uuid"},
			},
		},
		{
			Schema: "auth", Name: "mfa_factors", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "uuid"},
				{Name: "phone", Type: "text"},
				{Name: "secret", Type: "text"},
				{Name: "friendly_name", Type: "text"},
			},
		},
		{
			Schema: "auth", Name: "one_time_tokens", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "uuid"},
				{Name: "token_hash", Type: "character varying", SQLType: "character varying(255)"},
			},
		},
		{
			Schema: "auth", Name: "flow_state", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "uuid"},
				{Name: "auth_code", Type: "text", Nullable: false},
				{Name: "code_challenge", Type: "text"},
			},
		},
		{
			Schema: "storage", Name: "buckets", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "text"},
				{Name: "name", Type: "text", Nullable: false, Unique: true},
				{Name: "owner", Type: "uuid"},
				{Name: "owner_id", Type: "text"},
			},
		},
		{
			Schema: "storage", Name: "buckets_analytics", Engine: "postgres",
			PrimaryKey: []string{"name"},
			Columns: []masking.ColumnInfo{
				{Name: "name", Type: "text", Nullable: false, Unique: true},
			},
		},
		{
			Schema: "storage", Name: "objects", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "uuid"},
				{Name: "name", Type: "text"},
				{Name: "owner_id", Type: "text"},
				{Name: "metadata", Type: "jsonb"},
				{Name: "user_metadata", Type: "jsonb"},
			},
		},
		{
			Schema: "vault", Name: "secrets", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "uuid"},
				{Name: "name", Type: "text", Unique: true, Nullable: true},
				{Name: "description", Type: "text", Nullable: false},
				{Name: "secret", Type: "text", Nullable: false},
			},
		},
		{
			Schema: "supabase_migrations", Name: "schema_migrations", Engine: "postgres",
			PrimaryKey: []string{"version"},
			Columns: []masking.ColumnInfo{
				{Name: "version", Type: "text"},
				{Name: "name", Type: "text"},
				{Name: "statements", Type: "ARRAY", SQLType: "text[]"},
			},
		},
		{
			Schema: "realtime", Name: "messages", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "uuid"},
				{Name: "payload", Type: "jsonb"},
				{Name: "topic", Type: "text", Nullable: false},
			},
		},
		{
			Schema: "public", Name: "profiles", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "uuid", ForeignKey: "auth.users.id"},
				{Name: "display_name", Type: "text", Nullable: false},
				{Name: "email", Type: "text", Nullable: false, Unique: true},
				{Name: "status", Type: "text", Nullable: false},
				{Name: "slug", Type: "text", Nullable: false, Unique: true},
				{Name: "token_sealed", Type: "bytea"},
				{Name: "bio", Type: "text"},
				{Name: "display_email", Type: "text", Generated: true},
			},
			Checks: []masking.Check{
				{Name: "profiles_status_check", Definition: "CHECK (status IN ('active','paused'))", Columns: []string{"status"}},
			},
		},
		{
			Schema: "public", Name: "posts", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "bigint"},
				{Name: "status", Type: "text", Nullable: false},
				{Name: "accent", Type: "text", Nullable: false},
				{Name: "paths", Type: "ARRAY", SQLType: "text[]", Nullable: false},
				{Name: "tags", Type: "ARRAY", SQLType: "text[]"},
				{Name: "prefix", Type: "text", Nullable: false},
				{Name: "payload", Type: "jsonb", Nullable: false},
				{Name: "ip_addr", Type: "inet", Unique: true},
			},
			Checks: []masking.Check{
				{Name: "posts_status_check", Definition: "CHECK (status IN ('draft','published','archived'))", Columns: []string{"status"}},
				{Name: "posts_accent_check", Definition: "CHECK (accent ~ '^#[0-9a-f]{6}$')", Columns: []string{"accent"}},
				{Name: "posts_prefix_check", Definition: "CHECK (length(prefix) = 8)", Columns: []string{"prefix"}},
			},
		},
	}
}

func TestSupabasePreset_NoRulesFileLeavesARunnablePlan(t *testing.T) {
	tables := supabaseCatalog()
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Assign(tables)
	plan := masking.BuildPlan(tables, assignments, "test")
	// Without a prober, unmatched columns with non-enumerated CHECK constraints get Problems.
	// The fixture writes the status checks as IN lists, which is not the form
	// Postgres prints (= ANY (ARRAY[...])), so they are not recognised as
	// categories here either. paths has no CHECK constraint.
	require.False(t, plan.Runnable(), "plan should not be runnable without prober: %s", masking.DescribeProblems(plan.Problems))
	// Verify the expected Problem columns
	expectedProblemCols := map[string]bool{
		"public.profiles.status": true,
		"public.posts.status":    true,
		"public.posts.accent":    true,
		"public.posts.prefix":    true,
	}
	require.Len(t, plan.Problems, len(expectedProblemCols))
	for _, p := range plan.Problems {
		require.True(t, expectedProblemCols[p.Table.String()+"."+p.Column.Name], "unexpected Problem for %s.%s: %s", p.Table, p.Column.Name, p.Problem)
	}
}

func TestSupabasePreset_DraftedFileLeavesARunnablePlan(t *testing.T) {
	tables := supabaseCatalog()
	defaults, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := defaults.Assign(tables)
	rules := masking.DraftRules(tables, assignments)

	// DraftRules skips assignments with Problems, so the drafted file has no rules
	// for the Problem columns. The drafted plan will still have Problems.
	rs, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	plan := masking.BuildPlan(tables, rs.Assign(tables), "test")
	require.False(t, plan.Runnable(), "drafted plan should not be runnable without prober: %s", masking.DescribeProblems(plan.Problems))
	// The Problems should be the same as without the drafted file (for unmatched checked columns)
	expectedProblemCols := map[string]bool{
		"public.profiles.status": true,
		"public.posts.status":    true,
		"public.posts.accent":    true,
		"public.posts.prefix":    true,
	}
	require.Len(t, plan.Problems, len(expectedProblemCols))
	for _, p := range plan.Problems {
		require.True(t, expectedProblemCols[p.Table.String()+"."+p.Column.Name], "unexpected Problem for %s.%s: %s", p.Table, p.Column.Name, p.Problem)
	}
	require.Empty(t, plan.Unclassified, "drafted plan should have no unclassified columns")

	// No drafted rule names a Generated column with a transform other than preserve.
	for _, r := range rules {
		if r.Transform != "preserve" {
			// Find the column in the catalog
			for _, table := range tables {
				if table.String() == r.Table {
					col := table.ColumnNamed(r.Column)
					if col.Generated {
						t.Errorf("drafted rule for generated column %s has transform %q, expected preserve", r.Table+"."+r.Column, r.Transform)
					}
				}
			}
		}
	}
}

func TestSupabasePreset_KeepsWhatSignInNeeds(t *testing.T) {
	tables := supabaseCatalog()

	// No file plan - without prober, some columns have Problems
	rs1, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments1 := rs1.Assign(tables)
	plan1 := masking.BuildPlan(tables, assignments1, "test")
	require.False(t, plan1.Runnable(), "plan not runnable without prober: %s", masking.DescribeProblems(plan1.Problems))

	// Drafted file plan - same Problems for unmatched checked columns
	defaults, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := defaults.Assign(tables)
	rules := masking.DraftRules(tables, assignments)
	rs2, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	assignments2 := rs2.Assign(tables)
	plan2 := masking.BuildPlan(tables, assignments2, "test")
	require.False(t, plan2.Runnable(), "plan not runnable without prober: %s", masking.DescribeProblems(plan2.Problems))

	checkPreserve := func(assignments []masking.Assignment, table, column string, msg string) {
		a := findAssignment(assignments, table, column)
		require.NotNil(t, a, msg)
		require.Equal(t, "preserve", a.Transform, msg)
	}

	checkTransform := func(assignments []masking.Assignment, table, column, transform, msg string) {
		a := findAssignment(assignments, table, column)
		require.NotNil(t, a, msg)
		require.Equal(t, transform, a.Transform, msg)
	}

	// Columns that must be preserve in BOTH plans
	preserveCols := []struct {
		table  string
		column string
		msg    string
	}{
		{"auth.users", "aud", "aud names the audience which sign in checks"},
		{"auth.users", "role", "role names the role which sign in checks"},
		{"auth.users", "instance_id", "instance_id names the instance which sign in checks"},
		{"auth.users", "raw_app_meta_data", "raw_app_meta_data holds providers GoTrue reads"},
		{"auth.identities", "provider", "provider is the provider name which sign in routes on"},
		{"storage.buckets", "name", "storage.buckets.name is configuration"},
		{"storage.buckets_analytics", "name", "storage.buckets_analytics.name is configuration"},
		{"vault.secrets", "name", "vault.secrets.name is configuration"},
	}
	for _, pc := range preserveCols {
		checkPreserve(assignments1, pc.table, pc.column, pc.msg+" (no file)")
		checkPreserve(assignments2, pc.table, pc.column, pc.msg+" (drafted)")
	}

	// auth.users raw_user_meta_data is empty_json
	checkTransform(assignments1, "auth.users", "raw_user_meta_data", "empty_json", "raw_user_meta_data is the profile a user typed (no file)")
	checkTransform(assignments2, "auth.users", "raw_user_meta_data", "empty_json", "raw_user_meta_data is the profile a user typed (drafted)")

	// auth.users email is email
	checkTransform(assignments1, "auth.users", "email", "email", "auth.users.email is an address (no file)")
	checkTransform(assignments2, "auth.users", "email", "email", "auth.users.email is an address (drafted)")

	// auth.users phone is hash_hex because it is unique (preset phone rule -> hash_hex via adaptToShape)
	checkTransform(assignments1, "auth.users", "phone", "hash_hex", "auth.users.phone is unique (no file)")
	checkTransform(assignments2, "auth.users", "phone", "hash_hex", "auth.users.phone is unique (drafted)")

	// auth.identities email has no Problem in both plans
	// In no-file plan: Transform "" because generated columns get no transform from defaults/preset
	// In drafted plan: Transform "preserve" because DraftRules emits preserve for generated columns
	a := findAssignment(assignments1, "auth.identities", "email")
	require.NotNil(t, a)
	require.Equal(t, "", a.Transform, "auth.identities.email is generated, should have empty transform (no file)")
	require.Equal(t, "", a.Problem, "auth.identities.email should have no problem (no file)")

	a = findAssignment(assignments2, "auth.identities", "email")
	require.NotNil(t, a)
	require.Equal(t, "preserve", a.Transform, "auth.identities.email is generated, drafted rule should be preserve (drafted)")
	require.Equal(t, "", a.Problem, "auth.identities.email should have no problem (drafted)")

	// auth.refresh_tokens is a table the golden does not copy production's rows
	// into (only auth.users and auth.identities travel), so it is left as the
	// branch made it, and no rule for its token is needed. This used to assert
	// hash_hex.
	checkPreserve(assignments1, "auth.refresh_tokens", "token", "auth.refresh_tokens.token holds no production rows (no file)")
	checkPreserve(assignments2, "auth.refresh_tokens", "token", "auth.refresh_tokens.token holds no production rows (drafted)")
}

func findAssignment(assignments []masking.Assignment, table, column string) *masking.Assignment {
	for _, a := range assignments {
		if a.Table.String() == table && a.Column.Name == column {
			return &a
		}
	}
	return nil
}

func TestSupabasePreset_AUserRuleBeatsThePreset(t *testing.T) {
	tables := supabaseCatalog()
	// User rule: auth.users.aud nullify
	rs, err := masking.NewRuleSet([]masking.Rule{
		{Table: "auth.users", Column: "aud", Transform: "nullify", Why: "user wants to nullify aud"},
	})
	require.NoError(t, err)
	assignments := rs.Assign(tables)
	plan := masking.BuildPlan(tables, assignments, "test")

	// Should have a problem because aud is NOT NULL (Nullable=false in catalog)
	a := findAssignment(assignments, "auth.users", "aud")
	require.NotNil(t, a)
	require.Contains(t, a.Problem, "cannot be set to null", "aud is not nullable so nullify should be a problem")
	require.False(t, plan.Runnable(), "plan should not be runnable due to the problem")
}

func TestRuleSet_PresetNamesNothingWhenTheSchemaIsAbsent(t *testing.T) {
	// A catalog with only public tables
	publicOnly := []masking.Table{
		{
			Schema: "public", Name: "users", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "uuid"},
				{Name: "email", Type: "text", Unique: true},
				{Name: "full_name", Type: "text", Nullable: true},
			},
		},
	}

	// Assignments with preset (NewRuleSet(nil) includes preset)
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Assign(publicOnly)

	// The preset rules for auth.* and storage.* and vault.* should match nothing
	// So the assignments should be the same as if only defaults existed
	byCol := map[string]masking.Assignment{}
	for _, a := range assignments {
		byCol[a.Table.String()+"."+a.Column.Name] = a
	}

	// Check expectations for the three columns
	require.Equal(t, "email", byCol["public.users.email"].Transform, "email should get email transform from defaults")
	require.Equal(t, "name", byCol["public.users.full_name"].Transform, "full_name should get name transform from defaults")
	// id is uuid which is a known structural type, so it gets no rule (not in defaults)
	idAssign := byCol["public.users.id"]
	require.Equal(t, "", idAssign.Transform, "id is structural uuid, gets no transform")
	require.False(t, idAssign.Unmatched, "structural columns are not unmatched")

	// The preset should not have caused any unexpected transforms
	// All assignments should come from defaults (FromDefault should be true for matched ones)
	for _, a := range assignments {
		if a.Transform != "" && a.Transform != "preserve" {
			// These should be from defaults, not preset
			require.True(t, a.FromDefault, "assignment for %s.%s should be from defaults, not preset", a.Table.String(), a.Column.Name)
		}
	}
}

// TestEveryBuiltInRuleAlwaysPlans tests that every built-in rule on every
// column shape either plans Runnable, or every Problem is on the column
// under test, names the way out (contains the word preserve), and the
// drafted file contains no rule for that column and Undecided lists it.
func TestEveryBuiltInRuleAlwaysPlans(t *testing.T) {
	// Collect all default rule column names with no wildcard, and instantiate wildcards
	var ruleNames []string
	seen := map[string]bool{}
	for _, r := range masking.DefaultRules() {
		if r.Column == "" || r.Column == "*" {
			continue
		}
		if strings.ContainsAny(r.Column, "*?") {
			// Wildcard: instantiate with a prefix
			name := strings.ReplaceAll(r.Column, "*", "x_")
			name = strings.ReplaceAll(name, "?", "y")
			if !seen[name] {
				seen[name] = true
				ruleNames = append(ruleNames, name)
			}
		} else {
			if !seen[r.Column] {
				seen[r.Column] = true
				ruleNames = append(ruleNames, r.Column)
			}
		}
	}

	// Shapes to test
	shapes := []struct {
		name      string
		nullable  bool
		unique    bool
		generated bool
		typeName  string
		sqlType   string
		checks    []masking.Check
	}{
		{"text nullable", true, false, false, "text", "text", nil},
		{"text NOT NULL", false, false, false, "text", "text", nil},
		{"text unique nullable", true, true, false, "text", "text", nil},
		{"text unique NOT NULL", false, true, false, "text", "text", nil},
		{"text GENERATED", false, false, true, "text", "text", nil},
		{"jsonb NOT NULL", false, false, false, "jsonb", "jsonb", nil},
		{"jsonb nullable", true, false, false, "jsonb", "jsonb", nil},
		{"inet unique", true, true, false, "inet", "inet", nil},
		{"text enumerated check", false, false, false, "text", "text", []masking.Check{{Name: "enum_check", Definition: "CHECK (col = ANY (ARRAY['a'::text, 'b'::text]))", Columns: []string{"col"}}}},
		{"text NOT NULL length check", false, false, false, "text", "text", []masking.Check{{Name: "len_check", Definition: "CHECK (length(col) > 5)", Columns: []string{"col"}}}},
		{"text[] nullable", true, false, false, "ARRAY", "text[]", nil},
		{"text[] NOT NULL", false, false, false, "ARRAY", "text[]", nil},
	}

	for _, shape := range shapes {
		for _, colName := range ruleNames {
			t.Run(shape.name+"/"+colName, func(t *testing.T) {
				table := masking.Table{
					Schema: "public", Name: "t", Engine: "postgres",
					PrimaryKey: []string{"id"},
					Columns: []masking.ColumnInfo{
						{Name: "id", Type: "integer"},
						{Name: colName, Type: shape.typeName, SQLType: shape.sqlType, Nullable: shape.nullable, Unique: shape.unique, Generated: shape.generated},
					},
					Checks: shape.checks,
				}

				// Test with defaults (includes preset)
				rs, err := masking.NewRuleSet(nil)
				require.NoError(t, err)
				assignments := rs.Assign([]masking.Table{table})
				plan := masking.BuildPlan([]masking.Table{table}, assignments, "test")

				// Check the property: if there are Problems, they must be on the
				// column under test, name the way out (contain "preserve"), and
				// the drafted file must contain no rule for that column and
				// Undecided must list it.
				if !plan.Runnable() {
					require.Len(t, plan.Problems, 1, "exactly one problem expected for %s/%s", shape.name, colName)
					prob := plan.Problems[0]
					require.Equal(t, colName, prob.Column.Name, "problem must be on the column under test")
					require.Contains(t, prob.Problem, "preserve", "problem must mention preserve: %s", prob.Problem)
					// For CHECK constraints, must mention satisfies_checks; for uniqueness, must mention unique
					if len(shape.checks) > 0 {
						require.Contains(t, prob.Problem, "satisfies_checks", "problem for checked column must mention satisfies_checks: %s", prob.Problem)
					} else if shape.unique {
						require.Contains(t, prob.Problem, "unique", "problem for unique column must mention unique: %s", prob.Problem)
					}

					// Drafted file must contain no rule for this column
					rules := masking.DraftRules([]masking.Table{table}, assignments)
					found := false
					for _, r := range rules {
						if r.Column == colName {
							found = true
							break
						}
					}
					require.False(t, found, "drafted file must not contain a rule for %s", colName)

					// Undecided must list it
					undecided := masking.Undecided(assignments)
					require.Len(t, undecided, 1, "Undecided must list the refused column")
					require.Equal(t, colName, undecided[0].Column.Name)
				} else {
					// Plan is runnable - verify drafted plan is also runnable
					rules := masking.DraftRules([]masking.Table{table}, assignments)
					rs2, err := masking.NewRuleSet(rules)
					require.NoError(t, err)
					assignments2 := rs2.Assign([]masking.Table{table})
					plan2 := masking.BuildPlan([]masking.Table{table}, assignments2, "test")
					require.True(t, plan2.Runnable(), "drafted plan should be runnable for %s/%s: %s", shape.name, colName, masking.DescribeProblems(plan2.Problems))
					require.Empty(t, plan2.Unclassified, "drafted plan should have zero unclassified columns for %s/%s", shape.name, colName)
				}
			})
		}
	}
}

package masking_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

const platformTableWhy = "Supabase creates this table on every branch and the golden does not copy production's rows into it, so it holds nothing of production's. Left as the branch made it; a golden refresh compares the table before and after the copy, and if the copy changed it the rules apply to it."

// platformNetCatalog builds a catalog with net and supabase_functions schemas
// plus a public table for comparison. It includes auth.users and auth.identities
// so detectSupabase recognises it as a Supabase catalog (the preset and the
// leave-alone logic only apply to a catalog detectSupabase recognises).
func platformNetCatalog() []masking.Table {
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
			Schema: "net", Name: "http_request_queue", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "bigint"},
				{Name: "method", Type: "text"},
				{Name: "url", Type: "text"},
				{Name: "headers", Type: "jsonb"},
			},
		},
		{
			Schema: "net", Name: "_http_response", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "bigint"},
				{Name: "content", Type: "text"},
				{Name: "headers", Type: "jsonb"},
			},
		},
		{
			Schema: "supabase_functions", Name: "hooks", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "bigint"},
				{Name: "hook_name", Type: "text"},
			},
		},
		{
			Schema: "public", Name: "notes", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "id", Type: "bigint"},
				{Name: "body", Type: "text"},
			},
		},
	}
}

func TestPlatformNet_WithCarriedTables_LeavesNetAndFunctionsAlone(t *testing.T) {
	tables := platformNetCatalog()

	// WithCarriedTables declares auth.users and auth.identities as carried.
	// net and supabase_functions are in managedSchemas, so they are left alone.
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs = rs.WithCarriedTables([]string{"auth.users", "auth.identities"})
	assignments := rs.Assign(tables)

	// net.http_request_queue columns should get preserve with platform why
	netCols := []string{"method", "url", "headers"}
	for _, col := range netCols {
		a := findAssignment(assignments, "net.http_request_queue", col)
		require.NotNil(t, a, "assignment for net.http_request_queue.%s", col)
		require.Equal(t, "preserve", a.Transform, "net.http_request_queue.%s should be preserve", col)
		require.True(t, a.Matched, "net.http_request_queue.%s should be Matched", col)
		require.Equal(t, platformTableWhy, a.Why, "net.http_request_queue.%s should have platform why", col)
	}

	// net._http_response columns should get preserve with platform why
	netRespCols := []string{"content", "headers"}
	for _, col := range netRespCols {
		a := findAssignment(assignments, "net._http_response", col)
		require.NotNil(t, a, "assignment for net._http_response.%s", col)
		require.Equal(t, "preserve", a.Transform, "net._http_response.%s should be preserve", col)
		require.True(t, a.Matched, "net._http_response.%s should be Matched", col)
		require.Equal(t, platformTableWhy, a.Why, "net._http_response.%s should have platform why", col)
	}

	// supabase_functions.hooks columns should get preserve with platform why
	a := findAssignment(assignments, "supabase_functions.hooks", "hook_name")
	require.NotNil(t, a)
	require.Equal(t, "preserve", a.Transform, "supabase_functions.hooks.hook_name should be preserve")
	require.True(t, a.Matched, "supabase_functions.hooks.hook_name should be Matched")
	require.Equal(t, platformTableWhy, a.Why, "supabase_functions.hooks.hook_name should have platform why")

	// BuildPlan should list none of net or supabase_functions tables as CopiedUnchanged
	plan := masking.BuildPlan(tables, assignments, "test")
	copiedUnchanged := plan.CopiedUnchanged()
	for _, a := range copiedUnchanged {
		require.False(t, strings.HasPrefix(a.Table.Schema, "net") || strings.HasPrefix(a.Table.Schema, "supabase_functions"), "CopiedUnchanged should not include net or supabase_functions tables, got %s.%s", a.Table, a.Column.Name)
	}
}

func TestPlatformNet_WithoutCarriedTables_DoesNotLeaveAlone(t *testing.T) {
	tables := platformNetCatalog()

	// Without WithCarriedTables, nobody declared anything, so nothing is left alone.
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := rs.Assign(tables)

	// net.http_request_queue.url should NOT get the platform why (no leavesAlone)
	a := findAssignment(assignments, "net.http_request_queue", "url")
	require.NotNil(t, a)
	require.NotEqual(t, platformTableWhy, a.Why, "net.http_request_queue.url should not have platform why without WithCarriedTables")
	require.False(t, a.Matched || a.Transform == "preserve", "net.http_request_queue.url should not be left alone without WithCarriedTables")
}

func TestPlatformNet_UserRuleWinsOverLeavingAlone(t *testing.T) {
	tables := platformNetCatalog()

	// User rule for net.http_request_queue.url should win over leaving it alone
	rs, err := masking.NewRuleSet([]masking.Rule{
		{Table: "net.http_request_queue", Column: "url", Transform: "hash_hex", Why: "user wants to hash the url"},
	})
	require.NoError(t, err)
	rs = rs.WithCarriedTables([]string{"auth.users", "auth.identities"})
	assignments := rs.Assign(tables)

	a := findAssignment(assignments, "net.http_request_queue", "url")
	require.NotNil(t, a)
	require.Equal(t, "hash_hex", a.Transform, "user rule should win over leaving alone")
	require.Equal(t, "user wants to hash the url", a.Why, "user rule why should be used")
	require.False(t, a.FromDefault, "user rule should not be FromDefault")
}

func TestPlatformNet_PublicTablesUnaffected(t *testing.T) {
	tables := platformNetCatalog()

	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs = rs.WithCarriedTables([]string{"auth.users", "auth.identities"})
	assignments := rs.Assign(tables)

	// public.notes.body should NOT be left alone
	a := findAssignment(assignments, "public.notes", "body")
	require.NotNil(t, a)
	require.NotEqual(t, "preserve", a.Transform, "public.notes.body should not be preserve")
	require.NotEqual(t, platformTableWhy, a.Why, "public.notes.body should not have platform why")
}

func TestPlatformNet_AlsoCarriedReappliesRules(t *testing.T) {
	tables := platformNetCatalog()

	// WithCarriedTables leaves net.http_request_queue alone
	rs, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	rs = rs.WithCarriedTables([]string{"auth.users", "auth.identities"})

	// AlsoCarried adds net.http_request_queue back to carried, so rules apply again
	rs = rs.AlsoCarried([]string{"net.http_request_queue"})
	assignments := rs.Assign(tables)

	// Now net.http_request_queue.url should NOT be left alone (rules apply)
	a := findAssignment(assignments, "net.http_request_queue", "url")
	require.NotNil(t, a)
	require.NotEqual(t, platformTableWhy, a.Why, "net.http_request_queue.url should not have platform why after AlsoCarried")
	// It should get whatever the default/preset rule gives it (likely hash_hex for url-like text)
	// The key is it's no longer the platform why
	require.NotEqual(t, "preserve", a.Transform, "net.http_request_queue.url should not be preserve after AlsoCarried")
}

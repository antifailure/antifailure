package masking_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// supabaseCatalogWithAuditLog builds a minimal Supabase catalog with
// auth.users, auth.identities, and auth.audit_log_entries so that
// detectSupabase returns true.
func supabaseCatalogWithAuditLog() []masking.Table {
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
			Schema: "auth", Name: "audit_log_entries", Engine: "postgres",
			PrimaryKey: []string{"id"},
			Columns: []masking.ColumnInfo{
				{Name: "instance_id", Type: "uuid"},
				{Name: "id", Type: "uuid"},
				{Name: "payload", Type: "json", Nullable: false},
				{Name: "created_at", Type: "timestamp with time zone"},
				{Name: "ip_address", Type: "character varying", SQLType: "character varying(64)", Nullable: false},
			},
		},
	}
}

func TestDraftRules_SkipsPlatformTableWhenLeftAlone(t *testing.T) {
	tables := supabaseCatalogWithAuditLog()

	// WithCarriedTables containing ONLY auth.users and auth.identities
	// means auth.audit_log_entries is LEFT ALONE (not carried).
	// The placeholder assignments get platformTableWhy, and DraftRules should skip them.
	defaults, err := masking.NewRuleSet(nil)
	require.NoError(t, err)

	assignments := defaults.WithCarriedTables([]string{"auth.users", "auth.identities"}).Assign(tables)
	rules := masking.DraftRules(tables, assignments)

	// Verify no rule is emitted for auth.audit_log_entries columns
	for _, r := range rules {
		require.NotEqual(t, "auth.audit_log_entries", r.Table, "no rule should be drafted for auth.audit_log_entries when left alone")
	}

	// Verify rules ARE emitted for auth.users columns (carried table, not a platform table left alone)
	hasUsersRules := false
	for _, r := range rules {
		if r.Table == "auth.users" {
			hasUsersRules = true
			break
		}
	}
	require.True(t, hasUsersRules, "rules should be drafted for auth.users columns")
}

func TestDraftRules_PresetsApplyWhenAlsoCarried(t *testing.T) {
	tables := supabaseCatalogWithAuditLog()

	defaults, err := masking.NewRuleSet(nil)
	require.NoError(t, err)

	// Start with the usual carried tables (auth.users, auth.identities).
	// auth.audit_log_entries is left alone initially, so assignments have platformTableWhy.
	// Then AlsoCarried adds auth.audit_log_entries - this simulates the golden refresh
	// finding that the copy DID change this table.
	// The placeholder assignments (with platformTableWhy) are skipped by DraftRules,
	// but the preset rules (empty_json for payload) should be drafted instead.
	assignments := defaults.WithCarriedTables([]string{"auth.users", "auth.identities"}).
		AlsoCarried([]string{"auth.audit_log_entries"}).Assign(tables)
	rules := masking.DraftRules(tables, assignments)

	// Verify preset rules ARE emitted for auth.audit_log_entries columns
	// (payload should get empty_json from the Supabase preset)
	hasAuditLogRules := false
	for _, r := range rules {
		if r.Table == "auth.audit_log_entries" {
			hasAuditLogRules = true
			if r.Column == "payload" {
				require.Equal(t, "empty_json", r.Transform, "payload should get empty_json preset when carried")
			}
		}
	}
	require.True(t, hasAuditLogRules, "preset rules should be drafted for auth.audit_log_entries when AlsoCarried adds it")

	// Verify rules ARE emitted for auth.users columns
	hasUsersRules := false
	for _, r := range rules {
		if r.Table == "auth.users" {
			hasUsersRules = true
			break
		}
	}
	require.True(t, hasUsersRules, "rules should be drafted for auth.users columns")
}

func TestDraftRules_PlatformTableLeftAlone_StillEmitsRulesForCarriedTables(t *testing.T) {
	tables := supabaseCatalogWithAuditLog()

	defaults, err := masking.NewRuleSet(nil)
	require.NoError(t, err)

	// Default case: only auth.users and auth.identities are carried.
	// auth.audit_log_entries is left alone, so it gets placeholder assignments
	// with platformTableWhy. DraftRules should skip those.
	assignments := defaults.WithCarriedTables([]string{"auth.users", "auth.identities"}).Assign(tables)
	rules := masking.DraftRules(tables, assignments)

	// Verify no rule is emitted for auth.audit_log_entries columns
	for _, r := range rules {
		require.NotEqual(t, "auth.audit_log_entries", r.Table, "no rule should be drafted for auth.audit_log_entries even when left alone (placeholder skipped)")
	}

	// Verify rules ARE emitted for auth.users columns
	hasUsersRules := false
	for _, r := range rules {
		if r.Table == "auth.users" {
			hasUsersRules = true
			break
		}
	}
	require.True(t, hasUsersRules, "rules should be drafted for auth.users columns")
}

func TestDraftRules_PlatformTablePlaceholder_NotInDraftedFile(t *testing.T) {
	tables := supabaseCatalogWithAuditLog()

	defaults, err := masking.NewRuleSet(nil)
	require.NoError(t, err)

	// auth.audit_log_entries is left alone, so assignments will have
	// platformTableWhy for its columns.
	assignments := defaults.WithCarriedTables([]string{"auth.users", "auth.identities"}).Assign(tables)

	// Verify the assignments DO have platformTableWhy for audit_log_entries
	foundPlaceholder := false
	for _, a := range assignments {
		if a.Table.String() == "auth.audit_log_entries" && a.Why == platformTableWhy {
			foundPlaceholder = true
			break
		}
	}
	require.True(t, foundPlaceholder, "assignments should have platformTableWhy for auth.audit_log_entries when left alone")

	// But DraftRules should skip them
	rules := masking.DraftRules(tables, assignments)

	// Verify no rule with platformTableWhy appears in the drafted rules
	for _, r := range rules {
		require.NotEqual(t, platformTableWhy, r.Why, "no drafted rule should have platformTableWhy")
	}
}

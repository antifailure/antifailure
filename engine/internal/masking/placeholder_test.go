package masking_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/masking"
)

// platformTableWhy is the reason used by drafted placeholder rules for platform tables.
// It mirrors the unexported constant in vocabulary.go.
const platformTableWhy = "Supabase creates this table on every branch and the golden does not copy production's rows into it, so it holds nothing of production's. Left as the branch made it; a golden refresh compares the table before and after the copy, and if the copy changed it the rules apply to it."

// auditLogCatalog builds a minimal Supabase catalog with auth.users, auth.identities,
// and auth.audit_log_entries so that detectSupabase returns true.
func auditLogCatalog() []masking.Table {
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

func TestPlaceholderRule_SkippedWhenTableNotLeftAlone(t *testing.T) {
	tables := auditLogCatalog()

	// Case (i): user rule preserve on payload with Why == platformTableWhy
	// With carried tables = [auth.users, auth.identities], auth.audit_log_entries
	// is left alone, so the placeholder preserve rule applies.
	userRules := []masking.Rule{
		{Table: "auth.audit_log_entries", Column: "payload", Transform: "preserve", Why: platformTableWhy},
	}

	rs, err := masking.NewRuleSet(userRules)
	require.NoError(t, err)

	// WithCarriedTables says the copy only brings auth.users and auth.identities.
	// auth.audit_log_entries is NOT in that list, so it is left alone.
	assignments := rs.WithCarriedTables([]string{"auth.users", "auth.identities"}).Assign(tables)

	payload := findPHAssignment(assignments, "auth.audit_log_entries", "payload")
	require.NotNil(t, payload)
	require.Equal(t, "preserve", payload.Transform, "payload should be preserve when table is left alone (case i)")
	require.Equal(t, platformTableWhy, payload.Why)
}

func TestPlaceholderRule_BecomesEmptyJSONWhenTableCarried(t *testing.T) {
	tables := auditLogCatalog()

	// Case (ii): same placeholder rule, but after .AlsoCarried adds
	// auth.audit_log_entries, the table is no longer left alone.
	// The placeholder rule must be skipped, and the preset rule (empty_json for JSON)
	// must apply instead.
	userRules := []masking.Rule{
		{Table: "auth.audit_log_entries", Column: "payload", Transform: "preserve", Why: platformTableWhy},
	}

	rs, err := masking.NewRuleSet(userRules)
	require.NoError(t, err)

	// Start with the usual carried tables, then add auth.audit_log_entries.
	// This simulates the golden refresh finding that the copy DID change this table.
	assignments := rs.WithCarriedTables([]string{"auth.users", "auth.identities"}).
		AlsoCarried([]string{"auth.audit_log_entries"}).Assign(tables)

	payload := findPHAssignment(assignments, "auth.audit_log_entries", "payload")
	require.NotNil(t, payload)
	require.Equal(t, "empty_json", payload.Transform, "payload should get empty_json when table is carried (case ii), not preserve")
	require.NotEqual(t, platformTableWhy, payload.Why, "the Why should not be the placeholder reason")
}

func TestDeliberateUserRulePreserve_HonoredInBothStates(t *testing.T) {
	tables := auditLogCatalog()

	// Case (iii): a deliberate user rule with its own Why (not platformTableWhy)
	// must be honored regardless of whether the table is left alone or carried.
	userRules := []masking.Rule{
		{Table: "auth.audit_log_entries", Column: "payload", Transform: "preserve", Why: "Team reviewed and confirmed payload holds no PII"},
	}

	rs, err := masking.NewRuleSet(userRules)
	require.NoError(t, err)

	// State A: table is left alone
	assignmentsA := rs.WithCarriedTables([]string{"auth.users", "auth.identities"}).Assign(tables)
	payloadA := findPHAssignment(assignmentsA, "auth.audit_log_entries", "payload")
	require.NotNil(t, payloadA)
	require.Equal(t, "preserve", payloadA.Transform, "deliberate user rule preserve honored when left alone")
	require.Equal(t, "Team reviewed and confirmed payload holds no PII", payloadA.Why)

	// State B: table is carried (AlsoCarried adds it)
	assignmentsB := rs.WithCarriedTables([]string{"auth.users", "auth.identities"}).
		AlsoCarried([]string{"auth.audit_log_entries"}).Assign(tables)
	payloadB := findPHAssignment(assignmentsB, "auth.audit_log_entries", "payload")
	require.NotNil(t, payloadB)
	require.Equal(t, "preserve", payloadB.Transform, "deliberate user rule preserve honored when carried")
	require.Equal(t, "Team reviewed and confirmed payload holds no PII", payloadB.Why)
}

func findPHAssignment(assignments []masking.Assignment, table, column string) *masking.Assignment {
	for _, a := range assignments {
		if a.Table.String() == table && a.Column.Name == column {
			return &a
		}
	}
	return nil
}

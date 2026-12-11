package masking

// SupabaseRules returns the built in rules for Supabase's own schemas.
//
// These rules mask personal data while keeping the columns that sign in and
// platform operations depend on. A rule naming a table that is absent from the
// catalog simply matches nothing.
func SupabaseRules() []Rule {
	return []Rule{
		// auth.users
		{Table: "auth.users", Column: "aud", Transform: "preserve", Why: "Names the audience, which sign in checks; not personal data."},
		{Table: "auth.users", Column: "role", Transform: "preserve", Why: "Names the role, which sign in checks; not personal data."},
		{Table: "auth.users", Column: "instance_id", Transform: "preserve", Why: "Names the instance, which sign in checks; not personal data."},
		{Table: "auth.users", Column: "email", Transform: "email", Why: "An address a real person reads."},
		{Table: "auth.users", Column: "phone", Transform: "phone", Why: "A number that rings a real phone."},
		{Table: "auth.users", Column: "encrypted_password", Transform: "nullify", Why: "A password hash must not survive into a copy."},
		{Table: "auth.users", Column: "raw_user_meta_data", Transform: "empty_json", Why: "The profile a user typed."},
		{Table: "auth.users", Column: "raw_app_meta_data", Transform: "preserve", Why: "The providers GoTrue reads to sign someone in."},
		{Table: "auth.users", Column: "confirmation_token", Transform: "hash_hex", Why: "Grants access if it escapes."},
		{Table: "auth.users", Column: "recovery_token", Transform: "hash_hex", Why: "Grants access if it escapes."},
		{Table: "auth.users", Column: "email_change_token_new", Transform: "hash_hex", Why: "Grants access if it escapes."},
		{Table: "auth.users", Column: "email_change_token_current", Transform: "hash_hex", Why: "Grants access if it escapes."},
		{Table: "auth.users", Column: "phone_change_token", Transform: "hash_hex", Why: "Grants access if it escapes."},
		{Table: "auth.users", Column: "reauthentication_token", Transform: "hash_hex", Why: "Grants access if it escapes."},
		{Table: "auth.users", Column: "email_change", Transform: "nullify", Why: "A pending email change must not survive into a copy."},
		{Table: "auth.users", Column: "phone_change", Transform: "nullify", Why: "A pending phone change must not survive into a copy."},

		// auth.identities
		{Table: "auth.identities", Column: "identity_data", Transform: "empty_json", Why: "The profile a user typed."},
		{Table: "auth.identities", Column: "provider", Transform: "preserve", Why: "The provider name, which sign in routes on."},
		{Table: "auth.identities", Column: "provider_id", Transform: "hash_hex", Why: "An opaque identifier from the provider."},

		// auth.sessions
		{Table: "auth.sessions", Column: "ip", Transform: "ip", Why: "Locates a person."},
		{Table: "auth.sessions", Column: "user_agent", Transform: "nullify", Why: "A live session must not survive into a copy."},

		// auth.refresh_tokens
		{Table: "auth.refresh_tokens", Column: "token", Transform: "hash_hex", Why: "Grants access if it escapes."},
		{Table: "auth.refresh_tokens", Column: "parent", Transform: "hash_hex", Why: "Grants access if it escapes."},
		{Table: "auth.refresh_tokens", Column: "instance_id", Transform: "preserve", Why: "Names the instance, which sign in checks; not personal data."},
		{Table: "auth.refresh_tokens", Column: "user_id", Transform: "preserve", Why: "Names the user, which sign in checks; not personal data."},

		// auth.audit_log_entries
		{Table: "auth.audit_log_entries", Column: "ip_address", Transform: "ip", Why: "Locates a person."},
		{Table: "auth.audit_log_entries", Column: "payload", Transform: "empty_json", Why: "Free form JSON holds whatever the code that wrote it decided to include."},
		{Table: "auth.audit_log_entries", Column: "instance_id", Transform: "preserve", Why: "Names the instance, which sign in checks; not personal data."},

		// auth.mfa_factors
		{Table: "auth.mfa_factors", Column: "phone", Transform: "phone", Why: "A number that rings a real phone."},
		{Table: "auth.mfa_factors", Column: "secret", Transform: "hash_hex", Why: "Grants access if it escapes."},
		{Table: "auth.mfa_factors", Column: "friendly_name", Transform: "nullify", Why: "A user supplied label that is not needed in a copy."},

		// auth.one_time_tokens
		{Table: "auth.one_time_tokens", Column: "token_hash", Transform: "hash_hex", Why: "Grants access if it escapes."},

		// storage.buckets
		{Table: "storage.buckets", Column: "id", Transform: "preserve", Why: "Bucket names are configuration the application addresses by name."},
		{Table: "storage.buckets", Column: "name", Transform: "preserve", Why: "Bucket names are configuration the application addresses by name."},
		{Table: "storage.buckets", Column: "owner", Transform: "preserve", Why: "Names the owner, which platform operations check; not personal data."},
		{Table: "storage.buckets", Column: "owner_id", Transform: "preserve", Why: "Names the owner, which platform operations check; not personal data."},

		// storage.buckets_analytics
		{Table: "storage.buckets_analytics", Column: "name", Transform: "preserve", Why: "Bucket names are configuration the application addresses by name."},

		// The platform's own ledgers and internals. A Supabase branch creates
		// these itself, they are owned by Supabase's roles (the branch role gets
		// 42501 writing them), and they hold the branch's own bookkeeping, not
		// production data. A rule that rewrote a migration version would also be
		// wrong whether or not it could be written. They are named so that init
		// does not draft a transform for them, and so that the plan and the run
		// agree they are covered.
		{Table: "auth.schema_migrations", Column: "*", Transform: "preserve", Why: platformLedgerWhy},
		{Table: "storage.migrations", Column: "*", Transform: "preserve", Why: platformLedgerWhy},
		{Table: "realtime.schema_migrations", Column: "*", Transform: "preserve", Why: platformLedgerWhy},
		{Table: "supabase_migrations.*", Column: "*", Transform: "preserve", Why: platformLedgerWhy},
		{Table: "supabase_functions.*", Column: "*", Transform: "preserve", Why: platformLedgerWhy},
		{Table: "net.*", Column: "*", Transform: "preserve", Why: platformLedgerWhy},

		// vault.secrets
		{Table: "vault.secrets", Column: "name", Transform: "preserve", Why: "Secret names are configuration the application addresses by name."},
		{Table: "vault.secrets", Column: "secret", Transform: "hash_hex", Why: "Grants access if it escapes."},
	}
}

// platformLedgerWhy is the reason on every rule that leaves one of the
// platform's own tables alone.
const platformLedgerWhy = "A table Supabase creates and owns on every branch for its own bookkeeping; it holds no production data and the branch role cannot write it."

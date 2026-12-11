package masking_test

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/masking"
)

const supabaseLiveSchema = `
CREATE SCHEMA auth;
CREATE SCHEMA storage;
CREATE SCHEMA vault;

CREATE TABLE auth.users (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  instance_id uuid NOT NULL DEFAULT '00000000-0000-0000-0000-000000000000',
  aud varchar(255) NOT NULL DEFAULT 'authenticated',
  role varchar(255) NOT NULL DEFAULT 'authenticated',
  email varchar(255) NOT NULL,
  encrypted_password varchar(255) NOT NULL,
  email_confirmed_at timestamptz,
  phone_confirmed_at timestamptz,
  confirmation_token varchar(255),
  phone text UNIQUE DEFAULT NULL,
  phone_change text,
  raw_app_meta_data jsonb NOT NULL DEFAULT '{}',
  raw_user_meta_data jsonb NOT NULL DEFAULT '{}',
  confirmed_at timestamptz GENERATED ALWAYS AS (least(email_confirmed_at, phone_confirmed_at)) STORED,
  email_change_confirm_status integer NOT NULL DEFAULT 0,
  CHECK (email_change_confirm_status >= 0 AND email_change_confirm_status <= 2)
);
CREATE UNIQUE INDEX users_confirmation_token_unique ON auth.users (confirmation_token) WHERE confirmation_token !~ '^[0-9 ]*$';

CREATE TABLE auth.identities (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  provider_id text NOT NULL,
  user_id uuid NOT NULL REFERENCES auth.users(id),
  identity_data jsonb NOT NULL,
  provider text NOT NULL,
  email text GENERATED ALWAYS AS (lower(identity_data ->> 'email')) STORED,
  UNIQUE (provider_id, provider)
);

CREATE TABLE storage.buckets (
  id text PRIMARY KEY,
  name text NOT NULL UNIQUE,
  owner uuid,
  owner_id text
);

CREATE TABLE vault.secrets (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name text UNIQUE,
  description text NOT NULL DEFAULT '',
  secret text NOT NULL
);

CREATE TABLE public.profiles (
  id uuid PRIMARY KEY REFERENCES auth.users(id),
  email text NOT NULL UNIQUE,
  status text NOT NULL CHECK (status IN ('active','paused')),
  accent text NOT NULL CHECK (accent ~ '^#[0-9a-f]{6}$'),
  tags text[] NOT NULL DEFAULT '{}',
  token_sealed bytea,
  bio text,
  display_email text GENERATED ALWAYS AS (lower(email)) STORED
);
`

// seedSupabase inserts test data into the Supabase schema.
func seedSupabase(ctx context.Context, conn *pgx.Conn) error {
	// Insert 40 users
	for i := 1; i <= 40; i++ {
		var phone interface{}
		if i <= 20 {
			// Use a format that's guaranteed unique: 555-01XX where XX is the user number
			phone = fmt.Sprintf("555-01%02d", i)
		} else {
			// Use NULL for users without a phone (empty string violates unique constraint)
			phone = nil
		}
		numStr := strconv.Itoa(i)
		padded := strings.Repeat("0", 2-len(numStr)) + numStr
		email := "user" + padded + "@realcorp.com"
		encryptedPassword := "hash_" + email
		// Build the full INSERT with literal JSON to avoid parameter encoding issues
		rawUserMetaData := fmt.Sprintf(`{"name":"User %s"}`, numStr)
		query := fmt.Sprintf(`
			INSERT INTO auth.users (instance_id, aud, role, email, encrypted_password, phone, raw_app_meta_data, raw_user_meta_data, email_confirmed_at, phone_confirmed_at)
			VALUES (
				'00000000-0000-0000-0000-000000000001',
				'authenticated',
				'authenticated',
				%s,
				%s,
				%s,
				'{"provider":"email"}'::jsonb,
				%s::jsonb,
				now(),
				now()
			)
		`, quoteLiteral(email), quoteLiteral(encryptedPassword), quoteLiteralOrNull(phone), quoteLiteral(rawUserMetaData))
		_, err := conn.Exec(ctx, query)
		if err != nil {
			return err
		}
	}

	// Insert 40 identities
	for i := 1; i <= 40; i++ {
		email := "user" + strings.Repeat("0", 2-len(strconv.Itoa(i))) + strconv.Itoa(i) + "@realcorp.com"
		identityData := fmt.Sprintf(`{"email":"%s"}`, email)
		query := fmt.Sprintf(`
			INSERT INTO auth.identities (provider_id, user_id, identity_data, provider)
			SELECT %s, id, %s::jsonb, 'email'
			FROM auth.users WHERE email = %s
		`, quoteLiteral("provider_"+strconv.Itoa(i)), quoteLiteral(identityData), quoteLiteral(email))
		_, err := conn.Exec(ctx, query)
		if err != nil {
			return err
		}
	}

	// Insert 3 buckets
	for i := 1; i <= 3; i++ {
		_, err := conn.Exec(ctx, `
			INSERT INTO storage.buckets (id, name, owner, owner_id)
			VALUES ('bucket-`+strconv.Itoa(i)+`', 'bucket-`+strconv.Itoa(i)+`', '00000000-0000-0000-0000-000000000001', 'owner-`+strconv.Itoa(i)+`')
		`)
		if err != nil {
			return err
		}
	}

	// Insert 2 vault secrets
	for i := 1; i <= 2; i++ {
		_, err := conn.Exec(ctx, `
			INSERT INTO vault.secrets (name, description, secret)
			VALUES ('secret-`+strconv.Itoa(i)+`', 'desc `+strconv.Itoa(i)+`', 'super-secret-`+strconv.Itoa(i)+`')
		`)
		if err != nil {
			return err
		}
	}

	// Insert 40 profiles
	for i := 1; i <= 40; i++ {
		email := "user" + strings.Repeat("0", 2-len(strconv.Itoa(i))) + strconv.Itoa(i) + "@realcorp.com"
		status := "active"
		if i%2 == 0 {
			status = "paused"
		}
		_, err := conn.Exec(ctx, `
			INSERT INTO public.profiles (id, email, status, accent, tags)
			SELECT id, email, $1, '#aabbcc', ARRAY['tag1','tag2']
			FROM auth.users WHERE email = $2
		`, status, email)
		if err != nil {
			return err
		}
	}

	return nil
}

func quoteLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

func quoteLiteralOrNull(v interface{}) string {
	if v == nil {
		return "NULL"
	}
	return quoteLiteral(fmt.Sprintf("%v", v))
}

func TestSupabaseLive_BuiltInRulesApplyWithNoFile(t *testing.T) {
	conn, done := openLiveDatabase(t, supabaseLiveSchema)
	defer done()
	ctx := context.Background()

	// Seed data
	require.NoError(t, seedSupabase(ctx, conn))

	// Read catalog, apply built-in rules (no file)
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	// profiles.accent is a color and the only column nothing recognises under a
	// non enumerating check, so it is no longer copied unchanged: it is a
	// decision, and the person made it (not personal data, kept).
	rs, err := masking.NewRuleSet([]masking.Rule{
		{Table: "profiles", Column: "accent", Transform: "preserve", Why: "a color, not personal data"},
	})
	require.NoError(t, err)
	assignments := rs.Assign(tables)
	plan := masking.BuildPlan(tables, assignments, "test")
	require.True(t, plan.Runnable(), "plan should be runnable: %s", masking.DescribeProblems(plan.Problems))

	// Run the executor
	key, err := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: key, Clock: clock.New()})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err, "executor should apply without error")

	// Assertions
	// 1. Every auth.users row still has aud and role 'authenticated'
	var audCount, roleCount int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM auth.users WHERE aud = 'authenticated'`).Scan(&audCount))
	require.Equal(t, 40, audCount, "all users should keep aud='authenticated'")
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM auth.users WHERE role = 'authenticated'`).Scan(&roleCount))
	require.Equal(t, 40, roleCount, "all users should keep role='authenticated'")

	// 2. No auth.users email or profiles email contains realcorp
	var realcorpEmails int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM auth.users WHERE email LIKE '%@realcorp.com'`).Scan(&realcorpEmails))
	require.Zero(t, realcorpEmails, "no auth.users email should contain realcorp")
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM public.profiles WHERE email LIKE '%@realcorp.com'`).Scan(&realcorpEmails))
	require.Zero(t, realcorpEmails, "no profiles email should contain realcorp")

	// 3. count(distinct phone) equals count(phone) and no phone is unchanged
	var phoneCount, distinctPhoneCount int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(phone), count(DISTINCT phone) FROM auth.users WHERE phone IS NOT NULL`).Scan(&phoneCount, &distinctPhoneCount))
	require.Equal(t, phoneCount, distinctPhoneCount, "all phones should be distinct after masking")
	// Check no phone starts with the original prefix '555-01' (they all started with 555-01)
	var unchangedPhones int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM auth.users WHERE phone LIKE '555-01%'`).Scan(&unchangedPhones))
	require.Zero(t, unchangedPhones, "no phone should remain unchanged")

	// 4. raw_user_meta_data is '{}' for every row
	var emptyMetaCount int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM auth.users WHERE raw_user_meta_data = '{}'`).Scan(&emptyMetaCount))
	require.Equal(t, 40, emptyMetaCount, "all raw_user_meta_data should be emptied")

	// 5. storage.buckets names unchanged
	var bucketNames []string
	rows, err := conn.Query(ctx, `SELECT name FROM storage.buckets ORDER BY name`)
	require.NoError(t, err)
	for rows.Next() {
		var n string
		require.NoError(t, rows.Scan(&n))
		bucketNames = append(bucketNames, n)
	}
	rows.Close()
	require.Equal(t, []string{"bucket-1", "bucket-2", "bucket-3"}, bucketNames, "bucket names should be unchanged")

	// 6. vault.secrets names unchanged and secrets changed
	var secretNames []string
	var secretValues []string
	rows, err = conn.Query(ctx, `SELECT name, secret FROM vault.secrets ORDER BY name`)
	require.NoError(t, err)
	for rows.Next() {
		var n, s string
		require.NoError(t, rows.Scan(&n, &s))
		secretNames = append(secretNames, n)
		secretValues = append(secretValues, s)
	}
	rows.Close()
	require.Equal(t, []string{"secret-1", "secret-2"}, secretNames, "secret names should be unchanged")
	for _, s := range secretValues {
		require.NotEqual(t, "super-secret-1", s, "secret should be changed")
		require.NotEqual(t, "super-secret-2", s, "secret should be changed")
	}

	// 7. auth.identities email is no longer a real address (generated column follows identity_data, which is emptied, so it is NULL)
	var identityEmails int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM auth.identities WHERE email IS NOT NULL AND email != ''`).Scan(&identityEmails))
	require.Zero(t, identityEmails, "auth.identities.email should be NULL after identity_data is emptied")

	// 8. profiles status unchanged
	var activeCount, pausedCount int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM public.profiles WHERE status = 'active'`).Scan(&activeCount))
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM public.profiles WHERE status = 'paused'`).Scan(&pausedCount))
	require.Equal(t, 20, activeCount, "20 profiles should remain active")
	require.Equal(t, 20, pausedCount, "20 profiles should remain paused")
}

func TestSupabaseLive_DraftedFileAppliesToo(t *testing.T) {
	conn, done := openLiveDatabase(t, supabaseLiveSchema)
	defer done()
	ctx := context.Background()

	// Seed data
	require.NoError(t, seedSupabase(ctx, conn))

	// Read catalog, apply built-in rules, draft rules
	tables, err := masking.ReadCatalog(ctx, conn)
	require.NoError(t, err)

	defaults, err := masking.NewRuleSet(nil)
	require.NoError(t, err)
	assignments := defaults.Assign(tables)
	rules := masking.DraftRules(tables, assignments)
	// No rule is drafted for profiles.accent (nothing recognised it and no
	// candidate satisfies its check), so the person decides.
	rules = append(rules, masking.Rule{Table: "profiles", Column: "accent", Transform: "preserve", Why: "a color, not personal data"})

	// Apply drafted rules
	rs, err := masking.NewRuleSet(rules)
	require.NoError(t, err)
	assignments = rs.Assign(tables)
	plan := masking.BuildPlan(tables, assignments, "test")
	require.True(t, plan.Runnable(), "drafted plan should be runnable: %s", masking.DescribeProblems(plan.Problems))

	// Run the executor
	key, err := masking.NewKeyFromBytes([]byte("a-test-master-key-for-masking-000"))
	require.NoError(t, err)
	exec, err := masking.NewExecutor(masking.ExecutorOptions{Key: key, Clock: clock.New()})
	require.NoError(t, err)
	_, err = exec.Apply(ctx, conn, plan)
	require.NoError(t, err, "executor should apply without error")

	// Same assertions as TestSupabaseLive_BuiltInRulesApplyWithNoFile
	// 1. Every auth.users row still has aud and role 'authenticated'
	var audCount, roleCount int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM auth.users WHERE aud = 'authenticated'`).Scan(&audCount))
	require.Equal(t, 40, audCount)
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM auth.users WHERE role = 'authenticated'`).Scan(&roleCount))
	require.Equal(t, 40, roleCount)

	// 2. No auth.users email or profiles email contains realcorp
	var realcorpEmails int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM auth.users WHERE email LIKE '%@realcorp.com'`).Scan(&realcorpEmails))
	require.Zero(t, realcorpEmails)
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM public.profiles WHERE email LIKE '%@realcorp.com'`).Scan(&realcorpEmails))
	require.Zero(t, realcorpEmails)

	// 3. count(distinct phone) equals count(phone) and no phone is unchanged
	var phoneCount, distinctPhoneCount int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(phone), count(DISTINCT phone) FROM auth.users WHERE phone IS NOT NULL`).Scan(&phoneCount, &distinctPhoneCount))
	require.Equal(t, phoneCount, distinctPhoneCount)
	var unchangedPhones int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM auth.users WHERE phone LIKE '555-01%'`).Scan(&unchangedPhones))
	require.Zero(t, unchangedPhones)

	// 4. raw_user_meta_data is '{}' for every row
	var emptyMetaCount int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM auth.users WHERE raw_user_meta_data = '{}'`).Scan(&emptyMetaCount))
	require.Equal(t, 40, emptyMetaCount)

	// 5. storage.buckets names unchanged
	var bucketNames []string
	rows, err := conn.Query(ctx, `SELECT name FROM storage.buckets ORDER BY name`)
	require.NoError(t, err)
	for rows.Next() {
		var n string
		require.NoError(t, rows.Scan(&n))
		bucketNames = append(bucketNames, n)
	}
	rows.Close()
	require.Equal(t, []string{"bucket-1", "bucket-2", "bucket-3"}, bucketNames)

	// 6. vault.secrets names unchanged and secrets changed
	var secretNames []string
	var secretValues []string
	rows, err = conn.Query(ctx, `SELECT name, secret FROM vault.secrets ORDER BY name`)
	require.NoError(t, err)
	for rows.Next() {
		var n, s string
		require.NoError(t, rows.Scan(&n, &s))
		secretNames = append(secretNames, n)
		secretValues = append(secretValues, s)
	}
	rows.Close()
	require.Equal(t, []string{"secret-1", "secret-2"}, secretNames)
	for _, s := range secretValues {
		require.NotEqual(t, "super-secret-1", s)
		require.NotEqual(t, "super-secret-2", s)
	}

	// 7. auth.identities email is NULL
	var identityEmails int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM auth.identities WHERE email IS NOT NULL AND email != ''`).Scan(&identityEmails))
	require.Zero(t, identityEmails)

	// 8. profiles status unchanged
	var activeCount, pausedCount int
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM public.profiles WHERE status = 'active'`).Scan(&activeCount))
	require.NoError(t, conn.QueryRow(ctx, `SELECT count(*) FROM public.profiles WHERE status = 'paused'`).Scan(&pausedCount))
	require.Equal(t, 20, activeCount)
	require.Equal(t, 20, pausedCount)
}

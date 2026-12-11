-- Production database platform rows (different Supabase project)
-- Applied by supabase_admin after platform.sql, before production_public.sql

-- Ledgers: same 4 auth.schema_migrations versions as branch PLUS 3 production only
SET ROLE supabase_auth_admin;
INSERT INTO auth.schema_migrations (version) VALUES
  ('20171026211738'),
  ('20171026211808'),
  ('20171026211834'),
  ('20180103212743'),
  ('20210710035447'),
  ('20210722035447'),
  ('20210730183235');
RESET ROLE;

-- storage.migrations: same 3 PLUS 2 production only
SET ROLE supabase_storage_admin;
INSERT INTO storage.migrations (id, name, hash) VALUES
  (1, 'create-migrations-table', 'a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0'),
  (2, 'initialmigration', 'b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1'),
  (3, 'search-files-search-function', 'c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d2'),
  (4, 'add-automatic-avif-detection-flag', 'd4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d2e3'),
  (5, 'add-bucket-custom-limits', 'e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d2e3f4');
RESET ROLE;

-- storage.buckets: 'avatars' plus 'canary7f3a-private' (must be before bucket_lifecycle_states)
SET ROLE supabase_storage_admin;
INSERT INTO storage.buckets (id, name, owner, created_at, updated_at, public, avif_autodetection, file_size_limit, allowed_mime_types, owner_id, type) VALUES
  ('avatars', 'avatars', NULL, now(), now(), true, false, 5242880, ARRAY['image/png','image/jpeg'], NULL, 'STANDARD'),
  ('canary7f3a-private', 'canary7f3a-private', NULL, now(), now(), false, false, NULL, ARRAY['application/pdf'], NULL, 'STANDARD');
INSERT INTO storage.bucket_lifecycle_states (bucket_id, state) VALUES
  ('avatars', 'idle'),
  ('canary7f3a-private', 'idle');
RESET ROLE;

-- realtime.schema_migrations: same 3 PLUS 1
SET ROLE supabase_admin;
INSERT INTO realtime.schema_migrations (version, inserted_at) VALUES
  (20211116024918, now()),
  (20211116045059, now()),
  (20211116050929, now()),
  (20220329161857, now());
RESET ROLE;

-- supabase_migrations.schema_migrations: same 2 PLUS production only
SET ROLE supabase_admin;
INSERT INTO supabase_migrations.schema_migrations (version, name, statements) VALUES
  ('20260101000000', 'init', ARRAY['create table public.placeholder (id int)']),
  ('20260102000000', 'add_claims', ARRAY['select 1']),
  ('20261230000000', 'prod_only_backfill', ARRAY['update public.profiles set bio = ''canary7f3a prod only ledger statement''']);
RESET ROLE;

-- supabase_functions.migrations: 2 rows (same as branch)
SET ROLE supabase_functions_admin;
INSERT INTO supabase_functions.migrations (version) VALUES
  ('20260101000000'),
  ('20260102000000');
RESET ROLE;

-- auth.users: 5 users with fixed uuids
SET ROLE supabase_auth_admin;
INSERT INTO auth.users (
  instance_id, id, aud, role, email, encrypted_password,
  email_confirmed_at, invited_at, confirmation_token, confirmation_sent_at,
  recovery_token, recovery_sent_at, email_change_token_new, email_change,
  email_change_sent_at, last_sign_in_at, raw_app_meta_data, raw_user_meta_data,
  is_super_admin, created_at, updated_at, phone, phone_confirmed_at,
  phone_change, phone_change_token, phone_change_sent_at,
  email_change_token_current, email_change_confirm_status,
  banned_until, reauthentication_token, reauthentication_sent_at,
  is_sso_user, deleted_at, is_anonymous
) VALUES
  (
    '00000000-0000-0000-0000-000000000000',
    '11111111-1111-4111-8111-111111111111',
    'authenticated', 'authenticated',
    'ada.canary7f3a@example.test',
    '$2a$10$canary7f3afakebcryptstringxxxxxxxxxxxxxxxxxxxxxx',
    now(), NULL, 'canary7f3a-confirm-token', now(),
    NULL, NULL, 'canary7f3a-change-token', 'ada.new.canary7f3a@example.test',
    now(), now(),
    '{"provider":"email","providers":["email"]}',
    '{"full_name":"Ada Canary7f3a"}',
    false, now(), now(), NULL, NULL,
    '', '', NULL,
    '', 0,
    NULL, '', NULL,
    false, NULL, false
  ),
  (
    '00000000-0000-0000-0000-000000000000',
    '22222222-2222-4222-8222-222222222222',
    'authenticated', 'authenticated',
    'grace.canary7f3a@example.test',
    '$2a$10$canary7f3afakebcryptstringxxxxxxxxxxxxxxxxxxxxxx',
    now(), NULL, NULL, NULL,
    NULL, NULL, NULL, '',
    NULL, now(),
    '{"provider":"email","providers":["email"]}',
    '{"full_name":"Grace Canary7f3a"}',
    false, now(), now(), '+15550100002', NULL,
    '+15550100002', '', NULL,
    '', 0,
    NULL, '', NULL,
    false, NULL, false
  ),
  (
    '00000000-0000-0000-0000-000000000000',
    '33333333-3333-4333-8333-333333333333',
    'authenticated', 'authenticated',
    'linus.canary7f3a@example.test',
    '$2a$10$canary7f3afakebcryptstringxxxxxxxxxxxxxxxxxxxxxx',
    now(), NULL, 'canary7f3a-confirm-token', now(),
    'canary7f3a-recovery-token', now(), NULL, '',
    NULL, now(),
    '{"provider":"email","providers":["email"]}',
    '{"full_name":"Linus Canary7f3a"}',
    false, now(), now(), '+15550100003', NULL,
    '', '', NULL,
    NULL, 0,
    NULL, NULL, NULL,
    false, NULL, false
  ),
  (
    '00000000-0000-0000-0000-000000000000',
    '44444444-4444-4444-8444-444444444444',
    'authenticated', 'authenticated',
    'margaret.canary7f3a@example.test',
    '$2a$10$canary7f3afakebcryptstringxxxxxxxxxxxxxxxxxxxxxx',
    now(), NULL, NULL, NULL,
    NULL, NULL, NULL, '',
    NULL, now(),
    '{"provider":"email","providers":["email"]}',
    '{"full_name":"Margaret Canary7f3a"}',
    false, now(), now(), NULL, NULL,
    '', '', NULL,
    NULL, 0,
    NULL, NULL, NULL,
    false, NULL, false
  ),
  (
    '00000000-0000-0000-0000-000000000000',
    '55555555-5555-4555-8555-555555555555',
    'authenticated', 'authenticated',
    'admin.canary7f3a@example.test',
    '$2a$10$canary7f3afakebcryptstringxxxxxxxxxxxxxxxxxxxxxx',
    now(), NULL, NULL, NULL,
    NULL, NULL, NULL, '',
    NULL, now(),
    '{"provider":"email","providers":["email"]}',
    '{"full_name":"Admin Canary7f3a"}',
    false, now(), now(), NULL, NULL,
    '', '', NULL,
    '', 0,
    NULL, '', NULL,
    false, NULL, false
  );
RESET ROLE;

-- auth.identities: 5 rows
SET ROLE supabase_auth_admin;
INSERT INTO auth.identities (provider_id, user_id, identity_data, provider, last_sign_in_at, created_at, updated_at) VALUES
  ('11111111-1111-4111-8111-111111111111', '11111111-1111-4111-8111-111111111111', '{"sub":"11111111-1111-4111-8111-111111111111","email":"ada.canary7f3a@example.test"}', 'email', now(), now(), now()),
  ('22222222-2222-4222-8222-222222222222', '22222222-2222-4222-8222-222222222222', '{"sub":"22222222-2222-4222-8222-222222222222","email":"grace.canary7f3a@example.test"}', 'email', now(), now(), now()),
  ('33333333-3333-4333-8333-333333333333', '33333333-3333-4333-8333-333333333333', '{"sub":"33333333-3333-4333-8333-333333333333","email":"linus.canary7f3a@example.test"}', 'email', now(), now(), now()),
  ('44444444-4444-4444-8444-444444444444', '44444444-4444-4444-8444-444444444444', '{"sub":"44444444-4444-4444-8444-444444444444","email":"margaret.canary7f3a@example.test"}', 'email', now(), now(), now()),
  ('55555555-5555-4555-8555-555555555555', '55555555-5555-4555-8555-555555555555', '{"sub":"55555555-5555-4555-8555-555555555555","email":"admin.canary7f3a@example.test"}', 'email', now(), now(), now());
RESET ROLE;

-- auth.sessions: 2 rows
SET ROLE supabase_auth_admin;
INSERT INTO auth.sessions (id, user_id, created_at, updated_at, factor_id, aal, not_after, refreshed_at, user_agent, ip, tag) VALUES
  (gen_random_uuid(), '11111111-1111-4111-8111-111111111111', now(), now(), NULL, 'aal1', now() + interval '1 hour', now(), 'Canary7f3aBrowser/1.0', '203.0.113.7', NULL),
  (gen_random_uuid(), '22222222-2222-4222-8222-222222222222', now(), now(), NULL, 'aal1', now() + interval '1 hour', now(), 'Canary7f3aBrowser/1.0', '203.0.113.7', NULL);
RESET ROLE;

-- auth.refresh_tokens: 3 rows
SET ROLE supabase_auth_admin;
INSERT INTO auth.refresh_tokens (instance_id, token, user_id, revoked, created_at, updated_at, parent, session_id) VALUES
  ('00000000-0000-0000-0000-000000000000', 'canary7f3a-refresh-1', '11111111-1111-4111-8111-111111111111', false, now(), now(), NULL, NULL),
  ('00000000-0000-0000-0000-000000000000', 'canary7f3a-refresh-2', '22222222-2222-4222-8222-222222222222', false, now(), now(), NULL, NULL),
  ('00000000-0000-0000-0000-000000000000', 'canary7f3a-refresh-3', '33333333-3333-4333-8333-333333333333', false, now(), now(), NULL, NULL);
RESET ROLE;

-- auth.audit_log_entries: 3 rows
SET ROLE supabase_auth_admin;
INSERT INTO auth.audit_log_entries (instance_id, id, payload, created_at, ip_address) VALUES
  ('00000000-0000-0000-0000-000000000000', gen_random_uuid(), '{"actor_username":"ada.canary7f3a@example.test","action":"login"}', now(), '203.0.113.7'),
  ('00000000-0000-0000-0000-000000000000', gen_random_uuid(), '{"actor_username":"grace.canary7f3a@example.test","action":"login"}', now(), '203.0.113.7'),
  ('00000000-0000-0000-0000-000000000000', gen_random_uuid(), '{"actor_username":"linus.canary7f3a@example.test","action":"login"}', now(), '203.0.113.7');
RESET ROLE;

-- storage.objects: 3 rows
SET ROLE supabase_storage_admin;
INSERT INTO storage.objects (id, bucket_id, name, owner, created_at, updated_at, last_accessed_at, metadata, version, owner_id, user_metadata) VALUES
  (gen_random_uuid(), 'avatars', 'canary7f3a-ada/avatar.png', '11111111-1111-4111-8111-111111111111', now(), now(), now(), '{"owner":"ada.canary7f3a@example.test"}', '1', '11111111-1111-4111-8111-111111111111', '{}'),
  (gen_random_uuid(), 'canary7f3a-private', 'canary7f3a-grace/document.pdf', '22222222-2222-4222-8222-222222222222', now(), now(), now(), '{"owner":"grace.canary7f3a@example.test"}', '1', '22222222-2222-4222-8222-222222222222', '{}'),
  (gen_random_uuid(), 'avatars', 'canary7f3a-linus/photo.jpg', '33333333-3333-4333-8333-333333333333', now(), now(), now(), '{"owner":"linus.canary7f3a@example.test"}', '1', '33333333-3333-4333-8333-333333333333', '{}');
RESET ROLE;

-- vault.secrets: 2 rows
SET ROLE supabase_admin;
INSERT INTO vault.secrets (name, description, secret, key_id, nonce) VALUES
  ('canary7f3a-secret-1', 'test secret', 'canary7f3a-vault-secret-1', gen_random_uuid(), decode('00000000000000000000000000000000', 'hex')),
  ('canary7f3a-secret-2', 'test secret', 'canary7f3a-vault-secret-2', gen_random_uuid(), decode('00000000000000000000000000000000', 'hex'));
RESET ROLE;

-- net._http_response: 2 rows
SET ROLE supabase_admin;
INSERT INTO net._http_response (id, status_code, content_type, headers, content, timed_out, error_msg) VALUES
  (1, 200, 'application/json', '{}', '{"email":"canary7f3a@example.test"}', false, NULL),
  (2, 200, 'application/json', '{}', '{"email":"admin.canary7f3a@example.test"}', false, NULL);
RESET ROLE;

-- realtime.subscription: 2 rows - inserted at END of production_public.sql instead
-- (entity 'public.profiles'::regclass not possible before profiles exists)

-- GoTrue writes empty string not NULL in the eight string columns for a user with nothing pending.
-- The DDL has no default so some rows arrived as NULL; normalize to '' for all, then restore NULL
-- for the two deliberate columns on the fourth user (written by something other than GoTrue).
SET ROLE supabase_auth_admin;
UPDATE auth.users SET
  confirmation_token = COALESCE(confirmation_token, ''),
  recovery_token = COALESCE(recovery_token, ''),
  email_change_token_new = COALESCE(email_change_token_new, ''),
  email_change = COALESCE(email_change, ''),
  email_change_token_current = COALESCE(email_change_token_current, ''),
  reauthentication_token = COALESCE(reauthentication_token, ''),
  phone_change = COALESCE(phone_change, ''),
  phone_change_token = COALESCE(phone_change_token, '');
UPDATE auth.users SET
  reauthentication_token = NULL,
  email_change_token_current = NULL
WHERE id = '44444444-4444-4444-8444-444444444444';
RESET ROLE;
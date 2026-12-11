-- Per database platform setup for a Supabase branch, run against an empty database by supabase_admin

-- Create schemas with owners
CREATE SCHEMA auth AUTHORIZATION supabase_auth_admin;
CREATE SCHEMA storage AUTHORIZATION supabase_storage_admin;
CREATE SCHEMA realtime AUTHORIZATION supabase_admin;
CREATE SCHEMA supabase_migrations AUTHORIZATION supabase_admin;
CREATE SCHEMA extensions AUTHORIZATION supabase_admin;
CREATE SCHEMA vault AUTHORIZATION supabase_admin;
CREATE SCHEMA net AUTHORIZATION supabase_admin;
CREATE SCHEMA supabase_functions AUTHORIZATION supabase_functions_admin;

ALTER SCHEMA public OWNER TO postgres;

-- An extension enabled from the dashboard is created by postgres (pgcrypto is trusted), so postgres owns it.
-- One owned by supabase_admin makes pg_restore fail on COMMENT ON EXTENSION with "must be owner of extension",
-- and whether a real project ever has one is not known here, so this models the case that is known to restore.
GRANT CREATE ON SCHEMA extensions TO postgres;
SET ROLE postgres;
CREATE EXTENSION pgcrypto SCHEMA extensions;
RESET ROLE;

-- Publication for realtime
CREATE PUBLICATION supabase_realtime;

-- Event trigger for PostgREST DDL watch (provider filters these out of dump; must exist)
CREATE OR REPLACE FUNCTION extensions.pgrst_ddl_watch() RETURNS event_trigger
  LANGUAGE plpgsql
  SECURITY DEFINER
  SET search_path = extensions
AS $$
BEGIN
  NULL;
END;
$$;

CREATE EVENT TRIGGER pgrst_ddl_watch ON ddl_command_end EXECUTE FUNCTION extensions.pgrst_ddl_watch();
RESET ROLE;

-- auth schema objects owned by supabase_auth_admin
SET ROLE supabase_auth_admin;

-- auth.users: final column set from all GoTrue migrations
CREATE TABLE auth.users (
  instance_id uuid,
  id uuid PRIMARY KEY,
  aud varchar(255),
  role varchar(255),
  email varchar(255),
  encrypted_password varchar(255),
  email_confirmed_at timestamptz,
  invited_at timestamptz,
  confirmation_token varchar(255),
  confirmation_sent_at timestamptz,
  recovery_token varchar(255),
  recovery_sent_at timestamptz,
  email_change_token_new varchar(255),
  email_change varchar(255),
  email_change_sent_at timestamptz,
  last_sign_in_at timestamptz,
  raw_app_meta_data jsonb,
  raw_user_meta_data jsonb,
  is_super_admin bool,
  created_at timestamptz,
  updated_at timestamptz,
  phone text UNIQUE DEFAULT NULL,
  phone_confirmed_at timestamptz,
  phone_change text DEFAULT '',
  phone_change_token varchar(255) DEFAULT '',
  phone_change_sent_at timestamptz,
  confirmed_at timestamptz GENERATED ALWAYS AS (LEAST(email_confirmed_at, phone_confirmed_at)) STORED,
  email_change_token_current varchar(255) DEFAULT '',
  email_change_confirm_status smallint DEFAULT 0 CHECK (email_change_confirm_status >= 0 AND email_change_confirm_status <= 2),
  banned_until timestamptz,
  reauthentication_token varchar(255) DEFAULT '',
  reauthentication_sent_at timestamptz,
  is_sso_user boolean NOT NULL DEFAULT false,
  deleted_at timestamptz,
  is_anonymous boolean NOT NULL DEFAULT false
);

-- Columns that GoTrue scans as plain strings; NULL there breaks sign in:
-- confirmation_token, recovery_token, email_change_token_new, email_change,
-- email_change_token_current, reauthentication_token, phone_change, phone_change_token

CREATE INDEX users_instance_id_email_idx ON auth.users (instance_id, email);
CREATE INDEX users_instance_id_idx ON auth.users (instance_id);
CREATE INDEX users_is_anonymous_idx ON auth.users (is_anonymous);
CREATE UNIQUE INDEX users_email_partial_idx ON auth.users (email) WHERE is_sso_user = false;
COMMENT ON TABLE auth.users IS 'Auth: Stores user login data within a secure schema.';

-- auth.identities
CREATE TABLE auth.identities (
  id uuid DEFAULT gen_random_uuid() PRIMARY KEY,
  provider_id text NOT NULL,
  user_id uuid NOT NULL REFERENCES auth.users(id) ON DELETE CASCADE,
  identity_data jsonb NOT NULL,
  provider text NOT NULL,
  last_sign_in_at timestamptz,
  created_at timestamptz,
  updated_at timestamptz,
  email text GENERATED ALWAYS AS (lower(identity_data->>'email')) STORED,
  UNIQUE (provider_id, provider)
);

CREATE INDEX identities_email_idx ON auth.identities (email text_pattern_ops);
COMMENT ON TABLE auth.identities IS 'Auth: Stores identities associated to a user.';
COMMENT ON COLUMN auth.identities.email IS 'Auth: Email is a generated column that references the optional email property in the identity_data';

-- auth.sessions
CREATE TABLE auth.sessions (
  id uuid PRIMARY KEY,
  user_id uuid NOT NULL REFERENCES auth.users(id) ON DELETE CASCADE,
  created_at timestamptz,
  updated_at timestamptz,
  factor_id uuid,
  aal text,
  not_after timestamptz,
  refreshed_at timestamp,
  user_agent text,
  ip inet,
  tag text
);

COMMENT ON TABLE auth.sessions IS 'Auth: Stores session data associated to a user.';

-- auth.refresh_tokens
CREATE TABLE auth.refresh_tokens (
  id bigserial PRIMARY KEY,
  instance_id uuid,
  token varchar(255) UNIQUE,
  user_id varchar(255),
  revoked bool,
  created_at timestamptz,
  updated_at timestamptz,
  parent varchar(255),
  session_id uuid REFERENCES auth.sessions(id) ON DELETE CASCADE
);

CREATE INDEX refresh_tokens_instance_id_idx ON auth.refresh_tokens (instance_id);
CREATE INDEX refresh_tokens_instance_id_user_id_idx ON auth.refresh_tokens (instance_id, user_id);
CREATE INDEX refresh_tokens_token_idx ON auth.refresh_tokens (token);
COMMENT ON TABLE auth.refresh_tokens IS 'Auth: Store of tokens used to refresh JWT tokens once they expire.';

-- auth.audit_log_entries
CREATE TABLE auth.audit_log_entries (
  instance_id uuid,
  id uuid PRIMARY KEY,
  payload json,
  created_at timestamptz,
  ip_address varchar(64) DEFAULT ''
);

CREATE INDEX audit_logs_instance_id_idx ON auth.audit_log_entries (instance_id);
COMMENT ON TABLE auth.audit_log_entries IS 'Auth: Audit trail for user actions.';

-- auth.schema_migrations
CREATE TABLE auth.schema_migrations (
  version varchar(255) PRIMARY KEY
);

COMMENT ON TABLE auth.schema_migrations IS 'Auth: Manages updates to the auth system.';

-- auth.uid() and auth.role() functions
CREATE OR REPLACE FUNCTION auth.uid() RETURNS uuid
  LANGUAGE sql
  STABLE
  SET search_path = auth
AS $$
  SELECT nullif(current_setting('request.jwt.claim.sub', true), '')::uuid;
$$;

CREATE OR REPLACE FUNCTION auth.role() RETURNS text
  LANGUAGE sql
  STABLE
  SET search_path = auth
AS $$
  SELECT nullif(current_setting('request.jwt.claim.role', true), '')::text;
$$;

RESET ROLE;

-- storage schema objects owned by supabase_storage_admin
SET ROLE supabase_storage_admin;

-- storage.buckets
CREATE TABLE storage.buckets (
  id text PRIMARY KEY,
  name text NOT NULL,
  owner uuid,
  created_at timestamptz DEFAULT now(),
  updated_at timestamptz DEFAULT now(),
  public boolean DEFAULT false,
  avif_autodetection boolean DEFAULT false,
  file_size_limit bigint,
  allowed_mime_types text[],
  owner_id text,
  type text NOT NULL DEFAULT 'STANDARD' CHECK (type IN ('STANDARD','ANALYTICS'))
);

CREATE UNIQUE INDEX buckets_name_idx ON storage.buckets (name);

-- storage.objects
CREATE TABLE storage.objects (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  bucket_id text REFERENCES storage.buckets(id),
  name text,
  owner uuid,
  created_at timestamptz,
  updated_at timestamptz,
  last_accessed_at timestamptz,
  metadata jsonb,
  path_tokens text[] GENERATED ALWAYS AS (string_to_array(name, '/')) STORED,
  version text,
  owner_id text,
  user_metadata jsonb
);

-- storage.migrations
CREATE TABLE storage.migrations (
  id integer PRIMARY KEY,
  name varchar(100) UNIQUE NOT NULL,
  hash varchar(40) NOT NULL,
  executed_at timestamp DEFAULT CURRENT_TIMESTAMP
);

-- storage.bucket_lifecycle_states
CREATE TABLE storage.bucket_lifecycle_states (
  bucket_id text PRIMARY KEY REFERENCES storage.buckets(id) ON UPDATE CASCADE ON DELETE CASCADE,
  state text NOT NULL DEFAULT 'idle'
);

-- Triggers on storage.buckets (owned by supabase_storage_admin, cannot be disabled by postgres)
CREATE OR REPLACE FUNCTION storage.enforce_bucket_name_length()
RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = storage
AS $$
BEGIN
  IF length(NEW.name) > 100 THEN
    RAISE EXCEPTION 'bucket name too long';
  END IF;
  RETURN NEW;
END;
$$;

CREATE TRIGGER enforce_bucket_name_length_trigger
BEFORE INSERT OR UPDATE OF name ON storage.buckets
FOR EACH ROW EXECUTE FUNCTION storage.enforce_bucket_name_length();

CREATE OR REPLACE FUNCTION storage.protect_bucket_control_update()
RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = storage
AS $$
BEGIN
  IF NEW.public IS DISTINCT FROM OLD.public THEN
    IF current_user NOT IN ('supabase_storage_admin', 'supabase_admin') THEN
      RAISE EXCEPTION 'permission denied to change bucket public status';
    END IF;
  END IF;
  RETURN NEW;
END;
$$;

CREATE TRIGGER protect_bucket_control_update
BEFORE UPDATE ON storage.buckets
FOR EACH ROW EXECUTE FUNCTION storage.protect_bucket_control_update();

CREATE OR REPLACE FUNCTION storage.wake_lifecycle_on_policy_write()
RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = storage
AS $$
BEGIN
  RETURN NEW;
END;
$$;

CREATE TRIGGER wake_lifecycle_on_policy_write
AFTER UPDATE ON storage.buckets
FOR EACH ROW EXECUTE FUNCTION storage.wake_lifecycle_on_policy_write();

-- Trigger on storage.objects
CREATE OR REPLACE FUNCTION storage.update_objects_updated_at()
RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = storage
AS $$
BEGIN
  NEW.updated_at = now();
  RETURN NEW;
END;
$$;

CREATE TRIGGER update_objects_updated_at
BEFORE UPDATE ON storage.objects
FOR EACH ROW EXECUTE FUNCTION storage.update_objects_updated_at();

RESET ROLE;

-- realtime schema objects owned by supabase_admin
SET ROLE supabase_admin;

-- realtime.schema_migrations
CREATE TABLE realtime.schema_migrations (
  version bigint PRIMARY KEY,
  inserted_at timestamp(0)
);

-- realtime.subscription
CREATE TABLE realtime.subscription (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  subscription_id uuid NOT NULL,
  entity regclass NOT NULL,
  claims jsonb NOT NULL,
  created_at timestamp NOT NULL DEFAULT timezone('utc', now())
);

-- Trigger function and trigger on realtime.subscription
CREATE OR REPLACE FUNCTION realtime.subscription_check_filters()
RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = realtime
AS $$
BEGIN
  RETURN NEW;
END;
$$;

CREATE TRIGGER tr_check_filters
BEFORE INSERT OR UPDATE ON realtime.subscription
FOR EACH ROW EXECUTE FUNCTION realtime.subscription_check_filters();

RESET ROLE;

-- supabase_migrations schema objects owned by supabase_admin
SET ROLE supabase_admin;

CREATE TABLE supabase_migrations.schema_migrations (
  version text PRIMARY KEY,
  statements text[],
  name text
);

CREATE TABLE supabase_migrations.seed_files (
  path text PRIMARY KEY,
  hash text
);

RESET ROLE;

-- vault schema objects owned by supabase_admin
SET ROLE supabase_admin;

CREATE TABLE vault.secrets (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  name text,
  description text NOT NULL DEFAULT '',
  secret text NOT NULL,
  key_id uuid,
  nonce bytea,
  created_at timestamptz DEFAULT now(),
  updated_at timestamptz DEFAULT now()
);

RESET ROLE;

-- net schema objects owned by supabase_admin
SET ROLE supabase_admin;

CREATE TABLE net._http_response (
  id bigint,
  status_code integer,
  content_type text,
  headers jsonb,
  content text,
  timed_out boolean,
  error_msg text,
  created timestamptz DEFAULT now()
);

RESET ROLE;

-- supabase_functions schema objects owned by supabase_functions_admin
SET ROLE supabase_functions_admin;

CREATE TABLE supabase_functions.migrations (
  version text PRIMARY KEY,
  inserted_at timestamptz DEFAULT now()
);

CREATE TABLE supabase_functions.hooks (
  id bigserial PRIMARY KEY,
  hook_table_id integer NOT NULL,
  hook_name text NOT NULL,
  created_at timestamptz DEFAULT now(),
  request_id bigint
);

RESET ROLE;

-- Grants for the application role postgres (and anon, authenticated, service_role)
-- USAGE on schemas
GRANT USAGE ON SCHEMA auth, storage, realtime, extensions, supabase_migrations, vault, net, supabase_functions TO postgres, anon, authenticated, service_role;

-- ALL PRIVILEGES on auth tables
GRANT ALL PRIVILEGES ON auth.users, auth.identities, auth.sessions, auth.refresh_tokens, auth.audit_log_entries TO postgres;

-- ALL PRIVILEGES on storage tables
GRANT ALL PRIVILEGES ON storage.buckets, storage.objects, storage.bucket_lifecycle_states TO postgres;

-- ALL PRIVILEGES on realtime tables
GRANT ALL PRIVILEGES ON realtime.subscription TO postgres;

-- ALL PRIVILEGES on vault and net tables
GRANT ALL PRIVILEGES ON vault.secrets, net._http_response TO postgres;

-- SELECT ONLY on ledger tables (so UPDATE fails with 42501)
GRANT SELECT ON auth.schema_migrations TO postgres;
GRANT SELECT ON storage.migrations TO postgres;
GRANT SELECT ON realtime.schema_migrations TO postgres;
GRANT SELECT ON supabase_migrations.schema_migrations TO postgres;
GRANT SELECT ON supabase_migrations.seed_files TO postgres;
GRANT SELECT ON supabase_functions.migrations TO postgres;

-- USAGE, SELECT, UPDATE on every sequence in auth and realtime
GRANT USAGE, SELECT, UPDATE ON ALL SEQUENCES IN SCHEMA auth TO postgres;
GRANT USAGE, SELECT, UPDATE ON ALL SEQUENCES IN SCHEMA realtime TO postgres;

-- public schema grants
GRANT USAGE ON SCHEMA public TO anon, authenticated, service_role;
ALTER DEFAULT PRIVILEGES FOR ROLE postgres IN SCHEMA public GRANT ALL ON TABLES TO anon, authenticated, service_role;
ALTER DEFAULT PRIVILEGES FOR ROLE postgres IN SCHEMA public GRANT ALL ON SEQUENCES TO anon, authenticated, service_role;
ALTER DEFAULT PRIVILEGES FOR ROLE postgres IN SCHEMA public GRANT ALL ON FUNCTIONS TO anon, authenticated, service_role;

-- Fix protect_bucket_control_update to use session_user instead of current_user
-- The function is SECURITY DEFINER so current_user returns the function owner
-- session_user returns the actual caller
SET ROLE supabase_storage_admin;
CREATE OR REPLACE FUNCTION storage.protect_bucket_control_update()
RETURNS trigger
LANGUAGE plpgsql
SECURITY DEFINER
SET search_path = storage
AS $$
BEGIN
  IF NEW.public IS DISTINCT FROM OLD.public THEN
    IF session_user NOT IN ('supabase_storage_admin', 'supabase_admin') THEN
      RAISE EXCEPTION 'permission denied to change bucket public status';
    END IF;
  END IF;
  RETURN NEW;
END;
$$;
RESET ROLE;
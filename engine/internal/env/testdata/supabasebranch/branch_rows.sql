-- Fresh Supabase branch fixture rows before anything is copied into it
-- Applied by supabase_admin after platform.sql

-- auth.schema_migrations: exactly 4 rows
SET ROLE supabase_auth_admin;
INSERT INTO auth.schema_migrations (version) VALUES
  ('20171026211738'),
  ('20171026211808'),
  ('20171026211834'),
  ('20180103212743');
RESET ROLE;

-- storage.migrations: 3 rows with 40 character hex hashes
SET ROLE supabase_storage_admin;
INSERT INTO storage.migrations (id, name, hash) VALUES
  (1, 'create-migrations-table', 'a1b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0'),
  (2, 'initialmigration', 'b2c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1'),
  (3, 'search-files-search-function', 'c3d4e5f6a7b8c9d0e1f2a3b4c5d6e7f8a9b0c1d2');
RESET ROLE;

-- storage.buckets: one default bucket 'avatars' (must be before bucket_lifecycle_states)
SET ROLE supabase_storage_admin;
INSERT INTO storage.buckets (id, name, owner, public, allowed_mime_types, file_size_limit, owner_id, type)
VALUES ('avatars', 'avatars', NULL, true, ARRAY['image/png','image/jpeg'], 5242880, NULL, 'STANDARD');
INSERT INTO storage.bucket_lifecycle_states (bucket_id, state) VALUES
  ('avatars', 'idle');
RESET ROLE;

-- realtime.schema_migrations: 3 rows
SET ROLE supabase_admin;
INSERT INTO realtime.schema_migrations (version, inserted_at) VALUES
  (20211116024918, now()),
  (20211116045059, now()),
  (20211116050929, now());
RESET ROLE;

-- supabase_migrations.schema_migrations: 2 rows
SET ROLE supabase_admin;
INSERT INTO supabase_migrations.schema_migrations (version, name, statements) VALUES
  ('20260101000000', 'init', ARRAY['create table public.placeholder (id int)']),
  ('20260102000000', 'add_claims', ARRAY['select 1']);
RESET ROLE;

-- supabase_functions.migrations: 2 rows
SET ROLE supabase_functions_admin;
INSERT INTO supabase_functions.migrations (version) VALUES
  ('20260101000000'),
  ('20260102000000');
RESET ROLE;

-- NO rows in auth.users, auth.identities, auth.sessions, vault.secrets, net._http_response, storage.objects
-- (tables exist from platform.sql but remain empty)
-- (tables exist from platform.sql but remain empty)

-- Leftovers from Supabase migration replay in application schema (public, owned by postgres)
SET ROLE postgres;

-- Function claim_free
CREATE OR REPLACE FUNCTION public.claim_free() RETURNS integer
LANGUAGE sql
AS 'select 1';

-- Function handle_new_user (public.profiles does not exist yet, plpgsql binds lazily)
CREATE OR REPLACE FUNCTION public.handle_new_user() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
  INSERT INTO public.profiles (user_id, display_name, email)
  VALUES (NEW.id, NEW.raw_user_meta_data->>'full_name', NEW.email);
  RETURN NEW;
END;
$$;

-- Trigger on_auth_user_created (created as supabase_admin)
RESET ROLE;
SET ROLE supabase_admin;
CREATE TRIGGER on_auth_user_created
AFTER INSERT ON auth.users
FOR EACH ROW EXECUTE FUNCTION public.handle_new_user();
RESET ROLE;

-- Table public.placeholder (owned by postgres)
SET ROLE postgres;
CREATE TABLE public.placeholder (id int);
RESET ROLE;
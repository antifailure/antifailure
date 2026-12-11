-- Production application schema and rows (production only)
-- Applied by supabase_admin after production_platform_rows.sql
-- All objects created as role postgres

SET ROLE postgres;

-- 1. public.profiles
CREATE TABLE public.profiles (
  user_id uuid PRIMARY KEY REFERENCES auth.users(id) ON DELETE CASCADE,
  display_name text NOT NULL,
  email text NOT NULL,
  bio text,
  timezone text NOT NULL DEFAULT 'UTC',
  created_at timestamptz DEFAULT now()
);

INSERT INTO public.profiles (user_id, display_name, email, bio, timezone, created_at) VALUES
  ('11111111-1111-4111-8111-111111111111', 'Ada Canary7f3a', 'ada.canary7f3a@example.test', 'Software engineer who loves canary7f3a testing', 'America/Chicago', now()),
  ('22222222-2222-4222-8222-222222222222', 'Grace Canary7f3a', 'grace.canary7f3a@example.test', 'Designer working on canary7f3a projects daily', 'Europe/Berlin', now()),
  ('33333333-3333-4333-8333-333333333333', 'Linus Canary7f3a', 'linus.canary7f3a@example.test', 'Backend developer focused on canary7f3a infrastructure', 'Asia/Kolkata', now()),
  ('44444444-4444-4444-8444-444444444444', 'Margaret Canary7f3a', 'margaret.canary7f3a@example.test', 'Product manager driving canary7f3a features forward', 'UTC', now()),
  ('55555555-5555-4555-8555-555555555555', 'Admin Canary7f3a', 'admin.canary7f3a@example.test', 'Platform admin overseeing canary7f3a deployments', 'Pacific/Auckland', now());

ALTER TABLE public.profiles ENABLE ROW LEVEL SECURITY;
CREATE POLICY profiles_self_read ON public.profiles FOR SELECT USING (user_id = auth.uid());

-- 2. public.admin_logins
CREATE TABLE public.admin_logins (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  admin_email text NOT NULL,
  brand_name text NOT NULL,
  session_id uuid NOT NULL,
  signed_in_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO public.admin_logins (admin_email, brand_name, session_id, signed_in_at) VALUES
  ('admin.canary7f3a@example.test', 'Canary7f3a Bakery', gen_random_uuid(), now()),
  ('admin.canary7f3a@example.test', 'Canary7f3a Bakery', gen_random_uuid(), now() - interval '1 day'),
  ('admin.canary7f3a@example.test', 'Canary7f3a Bakery', gen_random_uuid(), now() - interval '7 days');

-- Append-only guard function and trigger
CREATE OR REPLACE FUNCTION public.admin_logins_guard() RETURNS trigger
LANGUAGE plpgsql
AS $$
BEGIN
  IF NEW.admin_email IS DISTINCT FROM OLD.admin_email
     OR NEW.brand_name IS DISTINCT FROM OLD.brand_name
     OR NEW.session_id IS DISTINCT FROM OLD.session_id THEN
    RAISE EXCEPTION 'admin_logins is append only';
  END IF;
  RETURN NEW;
END;
$$;

CREATE TRIGGER admin_logins_guard
BEFORE UPDATE ON public.admin_logins
FOR EACH ROW EXECUTE FUNCTION public.admin_logins_guard();

-- 3. public.workspaces and public.workspace_members
CREATE TYPE public.plan_kind AS ENUM ('free','team');

CREATE TABLE public.workspaces (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  handle text NOT NULL UNIQUE,
  title text NOT NULL,
  plan public.plan_kind NOT NULL DEFAULT 'free'
);

INSERT INTO public.workspaces (handle, title, plan) VALUES
  ('acme-bakery', 'Acme Bakery', 'team'),
  ('north-wind', 'North Wind', 'free'),
  ('blue-harbor', 'Blue Harbor', 'team');

CREATE TABLE public.workspace_members (
  workspace_handle text NOT NULL REFERENCES public.workspaces(handle),
  user_id uuid NOT NULL REFERENCES auth.users(id) ON DELETE CASCADE,
  role text NOT NULL CHECK (role IN ('owner','member')),
  PRIMARY KEY (workspace_handle, user_id)
);

INSERT INTO public.workspace_members (workspace_handle, user_id, role) VALUES
  ('acme-bakery', '11111111-1111-4111-8111-111111111111', 'owner'),
  ('acme-bakery', '22222222-2222-4222-8222-222222222222', 'member'),
  ('north-wind', '33333333-3333-4333-8333-333333333333', 'owner'),
  ('blue-harbor', '44444444-4444-4444-8444-444444444444', 'owner'),
  ('blue-harbor', '55555555-5555-4555-8555-555555555555', 'member');

-- 4. public.share_lists
CREATE TABLE public.share_lists (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  title text NOT NULL,
  shared_with text[] NOT NULL
);

INSERT INTO public.share_lists (title, shared_with) VALUES
  ('Project Alpha', ARRAY['friend1.canary7f3a@example.test','friend2.canary7f3a@example.test']),
  ('Design Review', ARRAY['friend3.canary7f3a@example.test','friend4.canary7f3a@example.test','friend5.canary7f3a@example.test']),
  ('Team Sync', ARRAY['friend6.canary7f3a@example.test','friend7.canary7f3a@example.test']);

-- 5. public.feedback and public.feedback_replies
CREATE TABLE public.feedback (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  user_id uuid REFERENCES auth.users(id) ON DELETE SET NULL,
  kind text NOT NULL CHECK (kind IN ('bug','idea','praise')),
  message text NOT NULL CHECK (char_length(message) BETWEEN 1 AND 280)
);

INSERT INTO public.feedback (user_id, kind, message) VALUES
  ('11111111-1111-4111-8111-111111111111', 'bug', 'Found a canary7f3a issue with the login flow that needs fixing soon'),
  ('22222222-2222-4222-8222-222222222222', 'idea', 'Would love a canary7f3a dark mode toggle in the settings panel'),
  ('33333333-3333-4333-8333-333333333333', 'praise', 'The canary7f3a dashboard is incredibly fast and well designed'),
  ('44444444-4444-4444-8444-444444444444', 'bug', 'Mobile layout breaks on canary7f3a profile pages when scrolling down');

CREATE TABLE public.feedback_replies (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  feedback_id bigint NOT NULL REFERENCES public.feedback(id),
  message_id text,
  body text NOT NULL
);

CREATE UNIQUE INDEX feedback_replies_message_id_key ON public.feedback_replies (message_id) WHERE message_id IS NOT NULL;

INSERT INTO public.feedback_replies (feedback_id, message_id, body) VALUES
  (1, '<canary7f3a-1@mail.example.test>', 'Thanks for reporting this canary7f3a bug, we will investigate'),
  (2, '<canary7f3a-2@mail.example.test>', 'Great canary7f3a suggestion, adding to our roadmap'),
  (3, '<canary7f3a-3@mail.example.test>', 'Appreciate the canary7f3a feedback, glad you like it'),
  (4, NULL, 'We are looking into this canary7f3a mobile issue now');

-- 6. public.run_tokens
CREATE TABLE public.run_tokens (
  id bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  run_token uuid NOT NULL UNIQUE,
  label text NOT NULL
);

INSERT INTO public.run_tokens (run_token, label) VALUES
  ('aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee', 'nightly import'),
  ('ffffffff-1111-2222-3333-444444444444', 'nightly import'),
  ('55555555-6666-7777-8888-999999999999', 'nightly import');

-- 7. Sequence and enum (plan_kind already created above, used by workspaces.plan)

-- 8. realtime.subscription inserts (as supabase_admin, after profiles exists)
RESET ROLE;
SET ROLE supabase_admin;
INSERT INTO realtime.subscription (subscription_id, entity, claims) VALUES
  (gen_random_uuid(), 'public.profiles'::regclass, '{"email":"ada.canary7f3a@example.test"}'::jsonb),
  (gen_random_uuid(), 'public.profiles'::regclass, '{"email":"grace.canary7f3a@example.test"}'::jsonb);
RESET ROLE;
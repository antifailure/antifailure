-- What a company's directory may do to an account, stated in the database.
--
-- An account from single sign-on or SCIM did not say which organization made
-- it. Every rule about such an account needs that one fact, so it is recorded
-- here and the rules follow from it:
--
--   1. Only the organization that made an account may change its profile, and
--      only while the account is in no other organization and in no other
--      organization's directory.
--   2. Its address changes only from one domain that organization has verified
--      to another.
--   3. An account is found by its address only while the organization that made
--      it has verified the domain of that address. GitHub verified the address
--      of its own accounts. Neither is found by an address that the directory of
--      the company owning the domain has moved to somebody else or switched off.
--   4. Two entries of one directory never point at the same account.
--
-- Policies are combined with OR, so a wide one decides for a narrow one beside
-- it. Updates of users therefore have one policy for each caller that exists:
-- GitHub sign-in and member sync, a person closing their own account, and a
-- directory.

BEGIN;

ALTER TABLE users
  ADD COLUMN provisioned_by uuid REFERENCES organizations(id) ON DELETE SET NULL;
CREATE INDEX users_provisioned_by_idx ON users (provisioned_by) WHERE provisioned_by IS NOT NULL;

ALTER TABLE scim_resources
  -- When the directory last asked to remove somebody who could not be removed,
  -- because they were the only owner. Null once it is settled.
  ADD COLUMN removal_refused_at timestamptz,
  -- The last identifier the directory gave for this person. external_id follows
  -- what the directory sends and can become empty; this one stays.
  ADD COLUMN person_ref text,
  -- An account this entry shared with another entry until now. Whoever removes
  -- this entry has to know that the account is still in use.
  ADD COLUMN shared_user_id uuid REFERENCES users(id) ON DELETE SET NULL,
  -- Members who signed in with the address this person had before a rename. They
  -- are removed with the entry. Ids and not addresses, because the address moves
  -- on to somebody else.
  ADD COLUMN earlier_accounts uuid[] NOT NULL DEFAULT '{}';
-- An empty identifier says nothing about who somebody is.
UPDATE scim_resources SET person_ref = external_id WHERE external_id ~ '\S';

-- ---------------------------------------------------------------------------
-- What is there already
-- ---------------------------------------------------------------------------

-- A closed account is nobody's any more, so no entry points at one.
UPDATE scim_resources r SET user_id = NULL
FROM users u WHERE u.id = r.user_id AND u.closed_at IS NOT NULL;

-- One entry per account. The entry that carries the account's own address keeps
-- it, then an active one, then the oldest. The others stay as they are and stop
-- pointing at the account: nothing is deleted, nobody loses access, and such an
-- entry gets an account of its own the next time the directory writes it.
DO $$
DECLARE
  extra bigint;
BEGIN
  SELECT count(*) INTO extra FROM (
    SELECT row_number() OVER (PARTITION BY org_id, user_id) AS n
    FROM scim_resources WHERE user_id IS NOT NULL) r
  WHERE r.n > 1;
  RAISE NOTICE 'directory entries that share an account with another entry: %', extra;
  IF extra > 0 THEN
    UPDATE scim_resources SET shared_user_id = user_id, user_id = NULL WHERE id IN (
      SELECT id FROM (
        SELECT r.id, row_number() OVER (
          PARTITION BY r.org_id, r.user_id
          ORDER BY (r.user_name = u.email) DESC, r.active DESC, r.created_at, r.id) AS n
        FROM scim_resources r JOIN users u ON u.id = r.user_id) ranked
      WHERE n > 1);
  END IF;
END
$$;

CREATE UNIQUE INDEX scim_resources_account_key
  ON scim_resources (org_id, user_id) WHERE user_id IS NOT NULL;

-- Who made each existing account. The organization that verified the domain of
-- its address, among those whose directory or sign-on has it; otherwise the only
-- such organization. With several and no proof the answer is not known, and it
-- stays null: nobody may then change the account or find it by its address.
WITH known AS (
  SELECT r.user_id, r.org_id FROM scim_resources r WHERE r.user_id IS NOT NULL
  UNION
  SELECT m.user_id, m.org_id FROM members m WHERE m.source IN ('sso', 'scim')
), ranked AS (
  SELECT k.user_id, k.org_id,
         EXISTS (SELECT 1 FROM sso_domains d
                 WHERE d.org_id = k.org_id AND d.verified_at IS NOT NULL
                   AND d.domain = substring(u.email from '[^@]*$')) AS proven,
         count(*) OVER (PARTITION BY k.user_id) AS candidates
  FROM known k JOIN users u ON u.id = k.user_id AND u.identity_source <> 'github')
UPDATE users u SET provisioned_by = r.org_id
FROM ranked r WHERE r.user_id = u.id AND (r.proven OR r.candidates = 1);

-- ---------------------------------------------------------------------------
-- Which accounts a directory has stood for
--
-- One row for each account an entry has ever pointed at, noted or removed, kept
-- after the entry is gone and until the account or the organization is closed.
-- Companies give an address to somebody new after a person leaves, and the
-- directory's own identifier is what tells the two apart. A row without one says
-- that this account was somebody and that nobody can say who, which is a
-- different thing from no row at all.
--
-- Written by a trigger, so that no way of writing an entry can leave it out, and
-- only read by the application.
-- ---------------------------------------------------------------------------

CREATE TABLE scim_accounts (
  org_id       uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  user_id      uuid NOT NULL REFERENCES users(id) ON DELETE CASCADE,
  person_ref   text,
  PRIMARY KEY (org_id, user_id)
);
CREATE INDEX scim_accounts_user_idx ON scim_accounts (user_id);
GRANT SELECT ON scim_accounts TO antifailure_app;
ALTER TABLE scim_accounts ENABLE ROW LEVEL SECURITY;
ALTER TABLE scim_accounts FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON scim_accounts
  FOR SELECT TO antifailure_app
  USING (org_id = current_org());

INSERT INTO scim_accounts (org_id, user_id, person_ref)
SELECT org_id, user_id, person_ref FROM scim_resources WHERE user_id IS NOT NULL;
-- Accounts a directory made whose entry has been deleted since. Whose they were
-- is not known any more.
INSERT INTO scim_accounts (org_id, user_id)
SELECT provisioned_by, id FROM users WHERE identity_source = 'scim' AND provisioned_by IS NOT NULL AND closed_at IS NULL
ON CONFLICT DO NOTHING;

CREATE FUNCTION remember_directory_accounts() RETURNS trigger
  LANGUAGE plpgsql SECURITY DEFINER
  SET search_path = public, pg_temp
  AS $$
  BEGIN
    INSERT INTO scim_accounts AS known (org_id, user_id, person_ref)
    -- Only an entry that has an account can say who it is. A noted one keeps the
    -- identifier it had.
    SELECT NEW.org_id, u.id, CASE WHEN u.id = NEW.user_id THEN NEW.person_ref END FROM users u
    WHERE u.id = NEW.user_id OR u.id = ANY(NEW.earlier_accounts)
    ON CONFLICT (org_id, user_id)
    DO UPDATE SET person_ref = EXCLUDED.person_ref WHERE known.user_id = NEW.user_id;
    RETURN NULL;
  END
  $$;
REVOKE ALL ON FUNCTION remember_directory_accounts() FROM PUBLIC;

CREATE TRIGGER remember_directory_accounts
  -- Every update: a column list looks at what a statement names, and person_ref
  -- can be filled in by keep_person_ref below.
  AFTER INSERT OR UPDATE ON scim_resources
  FOR EACH ROW EXECUTE FUNCTION remember_directory_accounts();

-- The version before this one writes external_id and knows nothing of person_ref,
-- and it still runs for a few minutes while this is applied, or for longer after
-- a rollback. An inactive entry is left as it is: whether another identifier is
-- the same person is decided when it becomes active.
CREATE FUNCTION keep_person_ref() RETURNS trigger
  LANGUAGE plpgsql
  SET search_path = public, pg_temp
  AS $$
  BEGIN
    IF NEW.external_id ~ '\S' AND (
         (TG_OP = 'INSERT' AND NEW.person_ref IS NULL)
         OR (TG_OP = 'UPDATE' AND OLD.active AND NEW.external_id IS DISTINCT FROM OLD.external_id
             AND NEW.person_ref IS NOT DISTINCT FROM OLD.person_ref)) THEN
      NEW.person_ref := NEW.external_id;
    END IF;
    RETURN NEW;
  END
  $$;
CREATE TRIGGER keep_person_ref BEFORE INSERT OR UPDATE ON scim_resources
  FOR EACH ROW EXECUTE FUNCTION keep_person_ref();

-- Closing an account erases the person from it. What ties it to a directory goes
-- with that, in every organization. The entry itself is the company's and stays.
CREATE FUNCTION forget_closed_account() RETURNS trigger
  LANGUAGE plpgsql SECURITY DEFINER
  SET search_path = public, pg_temp
  AS $$
  BEGIN
    UPDATE scim_resources SET
      user_id = NULLIF(user_id, NEW.id),
      shared_user_id = NULLIF(shared_user_id, NEW.id),
      earlier_accounts = array_remove(earlier_accounts, NEW.id)
    WHERE user_id = NEW.id OR shared_user_id = NEW.id OR NEW.id = ANY(earlier_accounts);
    DELETE FROM scim_accounts WHERE user_id = NEW.id;
    RETURN NULL;
  END
  $$;
REVOKE ALL ON FUNCTION forget_closed_account() FROM PUBLIC;
CREATE TRIGGER forget_closed_account AFTER UPDATE OF closed_at ON users
  FOR EACH ROW WHEN (OLD.closed_at IS NULL AND NEW.closed_at IS NOT NULL)
  EXECUTE FUNCTION forget_closed_account();

-- ---------------------------------------------------------------------------
-- The questions the rules ask
--
-- SECURITY DEFINER, because row level security hides the rows that decide them,
-- and a check that cannot see is a check that always passes. Each one answers
-- yes or no, or names one account.
-- ---------------------------------------------------------------------------

CREATE FUNCTION organization_proves_address(org uuid, address text) RETURNS boolean
  LANGUAGE sql STABLE SECURITY DEFINER
  SET search_path = public, pg_temp
  AS $$
    SELECT EXISTS (
      SELECT 1 FROM sso_domains d
      WHERE d.org_id = org AND d.verified_at IS NOT NULL
        AND d.domain = substring(lower(address) from '[^@]*$'))
  $$;

CREATE FUNCTION account_is_elsewhere(target uuid, org uuid) RETURNS boolean
  LANGUAGE sql STABLE SECURITY DEFINER
  SET search_path = public, pg_temp
  AS $$
    SELECT EXISTS (SELECT 1 FROM members m
                   WHERE m.user_id = target AND m.org_id IS DISTINCT FROM org)
        OR EXISTS (SELECT 1 FROM scim_resources r
                   WHERE r.user_id = target AND r.org_id IS DISTINCT FROM org)
  $$;

-- Whether an account's address stopped being that person's in an organization's
-- directory: the directory has stood for the account, and no active entry of it
-- has the account under that address now. A deactivated person's address can be
-- somebody else's before the directory says so. False for an account it has never
-- stood for. A caller asks this only about the organization that verified the
-- domain, or any other one could take an address away.
CREATE FUNCTION account_left_its_address(target uuid, org uuid) RETURNS boolean
  LANGUAGE sql STABLE SECURITY DEFINER
  SET search_path = public, pg_temp
  AS $$
    SELECT EXISTS (SELECT 1 FROM scim_accounts a WHERE a.org_id = org AND a.user_id = target)
       AND NOT EXISTS (SELECT 1 FROM scim_resources r JOIN users u ON u.id = r.user_id
                       WHERE r.org_id = org AND r.user_id = target AND r.active AND r.user_name = u.email)
  $$;

-- The one account an emailed link opens, or null when no link may be sent.
--
-- The company that verified the domain decides who reads the mailbox, and it may
-- have given the address to somebody new. So its directory comes first: an
-- account that left the address there is not found, and neither is any other one
-- when its entry for the address points at an account that carries it. After that
-- the accounts of its own members, then the oldest.
--
-- An account whose maker is not known, for instance because that organization was
-- deleted, is vouched for by an organization that verified the domain and has the
-- person as a member.
CREATE FUNCTION email_signin_account(address text) RETURNS uuid
  LANGUAGE sql STABLE SECURITY DEFINER
  SET search_path = public, pg_temp
  AS $$
    WITH company AS (
      SELECT d.org_id FROM sso_domains d
      WHERE d.verified_at IS NOT NULL AND d.domain = substring(lower(address) from '[^@]*$'))
    SELECT u.id FROM users u
    WHERE u.email = lower(address)
      AND EXISTS (SELECT 1 FROM members m WHERE m.user_id = u.id)
      AND (u.identity_source = 'github'
           OR organization_proves_address(u.provisioned_by, u.email)
           OR (u.provisioned_by IS NULL AND EXISTS (
             SELECT 1 FROM company c JOIN members m ON m.org_id = c.org_id WHERE m.user_id = u.id)))
      AND NOT EXISTS (SELECT 1 FROM company c WHERE account_left_its_address(u.id, c.org_id))
      AND NOT EXISTS (SELECT 1 FROM company c JOIN scim_resources r ON r.org_id = c.org_id
                      JOIN users holder ON holder.id = r.user_id
                      WHERE r.user_name = u.email AND holder.email = u.email AND holder.id <> u.id)
    ORDER BY EXISTS (SELECT 1 FROM company c JOIN members m ON m.org_id = c.org_id
                     WHERE m.user_id = u.id) DESC,
             u.created_at, u.id
    LIMIT 1
  $$;

CREATE OR REPLACE FUNCTION email_signin_candidate(addr text) RETURNS boolean
  LANGUAGE sql STABLE SECURITY DEFINER
  SET search_path = public, pg_temp
  AS $$ SELECT email_signin_account(addr) IS NOT NULL $$;

-- An account this organization made, that belongs to nobody and that no entry
-- points at. `ref` is the directory's identifier for the person arriving, and it
-- has to be the one the account was made for. An address is given to somebody new
-- after a person leaves, so without two identifiers that are the same there is no
-- account to give back, and the person gets one of their own.
CREATE FUNCTION adoptable_directory_user(target_email text, ref text) RETURNS uuid
  LANGUAGE sql STABLE SECURITY DEFINER
  SET search_path = public, pg_temp
  AS $$
    SELECT u.id FROM users u
    WHERE u.email = lower(target_email)
      AND u.identity_source <> 'github'
      AND u.provisioned_by = current_org()
      AND organization_proves_address(current_org(), u.email)
      AND EXISTS (SELECT 1 FROM scim_accounts a
                  WHERE a.org_id = current_org() AND a.user_id = u.id AND a.person_ref = ref)
      AND NOT EXISTS (SELECT 1 FROM members m WHERE m.user_id = u.id)
      AND NOT EXISTS (SELECT 1 FROM scim_resources r WHERE r.user_id = u.id)
    ORDER BY u.created_at DESC, u.id
    LIMIT 1
  $$;

-- Called by the version before this one, which can still be running while this is
-- applied. It names no identifier, so there is never an account to give back.
CREATE OR REPLACE FUNCTION adoptable_directory_user(target_email text) RETURNS uuid
  LANGUAGE sql STABLE SECURITY DEFINER
  SET search_path = public, pg_temp
  AS $$ SELECT NULL::uuid $$;

-- Whether the invitation the caller holds gives this role in this organization
-- now. Only an owner can make an owner, and that has to be true when the
-- invitation is used as well as when it is sent.
CREATE FUNCTION invitation_grants(target_org uuid, granted member_role) RETURNS boolean
  LANGUAGE sql STABLE SECURITY DEFINER
  SET search_path = public, pg_temp
  AS $$
    SELECT EXISTS (
      SELECT 1 FROM invitations i
      WHERE i.token_hash = current_invitation_token()
        AND i.org_id = target_org AND i.role = granted
        AND (i.role <> 'owner' OR EXISTS (
          SELECT 1 FROM members m
          WHERE m.org_id = i.org_id AND m.user_id = i.invited_by AND m.role = 'owner')))
  $$;

REVOKE ALL ON FUNCTION
  organization_proves_address(uuid, text), account_is_elsewhere(uuid, uuid),
  account_left_its_address(uuid, uuid), email_signin_account(text), adoptable_directory_user(text, text),
  invitation_grants(uuid, member_role)
FROM PUBLIC;
GRANT EXECUTE ON FUNCTION
  organization_proves_address(uuid, text), account_is_elsewhere(uuid, uuid),
  account_left_its_address(uuid, uuid), email_signin_account(text), adoptable_directory_user(text, text),
  invitation_grants(uuid, member_role)
TO antifailure_app;

-- ---------------------------------------------------------------------------
-- Writing an account
-- ---------------------------------------------------------------------------

DROP POLICY profile_refresh ON users;
DROP POLICY directory_updates ON users;
DROP FUNCTION user_belongs_only_to(uuid, uuid);

-- Sign-in with GitHub and the member sync, for the ids GitHub just named.
CREATE POLICY github_refresh ON users
  FOR UPDATE TO antifailure_app
  USING (identity_source = 'github' AND github_id = ANY(current_github_ids()))
  WITH CHECK (identity_source = 'github' AND github_id = ANY(current_github_ids()));

-- A person, on their own account. Closing it is the caller.
CREATE POLICY own_account ON users
  FOR UPDATE TO antifailure_app
  USING (id = current_actor())
  WITH CHECK (id = current_actor());

CREATE POLICY directory_updates ON users
  FOR UPDATE TO antifailure_app
  USING (identity_source <> 'github' AND provisioned_by = current_org()
         AND NOT account_is_elsewhere(id, current_org()))
  WITH CHECK (identity_source <> 'github' AND provisioned_by = current_org()
              AND NOT account_is_elsewhere(id, current_org()));

-- An update needs to read the row it changes, and a deactivated person has no
-- membership that would make theirs readable. The same rows as above, so that a
-- directory can still correct the address of somebody who has left.
CREATE POLICY directory_reads ON users
  FOR SELECT TO antifailure_app
  USING (identity_source <> 'github' AND provisioned_by = current_org()
         AND NOT account_is_elsewhere(id, current_org()));

-- What a policy cannot say, because it never sees the old row and the new one
-- together: where an account came from does not change, and a directory moves an
-- address only between domains its organization has verified.
--
-- row_security_active rather than the name of a role. An installation connects
-- as its own login that is a member of antifailure_app, so a comparison with
-- that name would never be true there. The operator role and a migration are not
-- held by the policies above and are not held by this either.
CREATE FUNCTION keep_account_origin() RETURNS trigger
  LANGUAGE plpgsql
  SET search_path = public, pg_temp
  AS $$
  BEGIN
    IF NOT row_security_active('public.users') THEN
      RETURN NEW;
    END IF;
    IF TG_OP = 'INSERT' THEN
      -- Taken from the transaction, never from the statement.
      NEW.provisioned_by := CASE WHEN NEW.identity_source = 'github' THEN NULL ELSE current_org() END;
      RETURN NEW;
    END IF;
    IF NEW.identity_source IS DISTINCT FROM OLD.identity_source
       OR NEW.provisioned_by IS DISTINCT FROM OLD.provisioned_by THEN
      RAISE EXCEPTION 'where an account came from does not change' USING ERRCODE = '42501';
    END IF;
    IF NEW.email IS DISTINCT FROM OLD.email
       AND OLD.identity_source <> 'github'
       AND OLD.id IS DISTINCT FROM current_actor()
       AND NOT (organization_proves_address(current_org(), OLD.email)
                AND organization_proves_address(current_org(), NEW.email)) THEN
      -- Kept and not refused. The version before this one does not ask first, and
      -- an error here would undo the directory's own entry with it.
      NEW.email := OLD.email;
    END IF;
    RETURN NEW;
  END
  $$;

CREATE TRIGGER keep_account_origin BEFORE INSERT OR UPDATE ON users
  FOR EACH ROW EXECUTE FUNCTION keep_account_origin();

-- ---------------------------------------------------------------------------
-- Finding an account by its address
-- ---------------------------------------------------------------------------

-- A link is for the account its address opened when it was sent. Between sending
-- and opening, the address can go to somebody else.
--
-- Filled in here and not by the application, so that a link the version before
-- this one sends opens as well. Null for an address without an account: such a
-- link opens nothing, also when an account is made later.
ALTER TABLE email_signin_tokens
  ADD COLUMN account_id uuid REFERENCES users(id) ON DELETE CASCADE;
CREATE INDEX email_signin_tokens_account_idx ON email_signin_tokens (account_id);

CREATE FUNCTION keep_link_account() RETURNS trigger
  LANGUAGE plpgsql
  SET search_path = public, pg_temp
  AS $$
  BEGIN
    NEW.account_id := CASE WHEN TG_OP = 'INSERT' THEN email_signin_account(NEW.email) ELSE OLD.account_id END;
    RETURN NEW;
  END
  $$;

-- Links that are open while this runs, once and before the trigger holds them.
UPDATE email_signin_tokens SET account_id = email_signin_account(email) WHERE consumed_at IS NULL;

CREATE TRIGGER keep_link_account BEFORE INSERT OR UPDATE ON email_signin_tokens
  FOR EACH ROW EXECUTE FUNCTION keep_link_account();

-- One account and not every account with the address: the one the link was sent
-- for, while the address still opens it.
DROP POLICY email_token_owner ON users;
CREATE POLICY email_token_owner ON users
  FOR SELECT TO antifailure_app
  USING (id = (SELECT t.account_id FROM email_signin_tokens t
               WHERE t.token_hash = current_email_token_hash()
                 AND t.account_id = email_signin_account(t.email)));

-- The membership an invitation creates, with the role it was given and only
-- while whoever sent it could still give that role.
DROP POLICY invitation_holder_joins ON members;
CREATE POLICY invitation_holder_joins ON members
  FOR INSERT TO antifailure_app
  WITH CHECK (invitation_grants(org_id, role));

COMMIT;

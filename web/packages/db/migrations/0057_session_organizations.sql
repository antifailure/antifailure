BEGIN;

ALTER TABLE sessions ADD COLUMN sign_in_method text
  CHECK (sign_in_method IN ('github', 'email_link', 'sso', 'recovery', 'impersonation'));

-- When an administrator last signed this member out of the organization. A
-- session opened before then cannot be taken back into it.
ALTER TABLE members ADD COLUMN sessions_revoked_at timestamptz;

CREATE POLICY signin_reads_own_organizations ON organizations
  FOR SELECT TO antifailure_app
  USING (current_org() IS NULL AND EXISTS (
    SELECT 1 FROM members m
    WHERE m.org_id = organizations.id AND m.user_id = current_signin_user()
  ));

COMMIT;

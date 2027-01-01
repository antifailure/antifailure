/* A passing check can wait for a reviewer. Existing checks keep their result. */
BEGIN;
SET LOCAL lock_timeout = '5s';

ALTER TABLE pull_requests ADD COLUMN author_github_id bigint, ADD COLUMN head_pusher_github_id bigint,
  ADD COLUMN pusher_github_ids bigint[];

CREATE TABLE merge_rules (
  org_id uuid PRIMARY KEY REFERENCES organizations(id) ON DELETE CASCADE,
  repository text CHECK (repository IS NULL),
  required_role text NOT NULL CHECK (required_role IN ('member', 'admin', 'owner')),
  enabled boolean NOT NULL DEFAULT false,
  updated_by uuid REFERENCES users(id) ON DELETE SET NULL,
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE change_approvals (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  pull_request_id uuid NOT NULL REFERENCES pull_requests(id) ON DELETE CASCADE,
  head_sha text NOT NULL,
  base_ref text NOT NULL,
  attempt integer NOT NULL CHECK (attempt > 0),
  approved_by uuid REFERENCES users(id) ON DELETE SET NULL,
  label text NOT NULL,
  approved_at timestamptz NOT NULL DEFAULT now(),
  note text CHECK (char_length(note) <= 500),
  /* A second person can approve what a stricter rule no longer accepts from the first. */
  UNIQUE (org_id, pull_request_id, head_sha, attempt, base_ref, approved_by)
);

GRANT SELECT, INSERT, UPDATE ON merge_rules TO antifailure_app;
GRANT SELECT, INSERT ON change_approvals TO antifailure_app;
ALTER TABLE merge_rules ENABLE ROW LEVEL SECURITY;
ALTER TABLE merge_rules FORCE ROW LEVEL SECURITY;
ALTER TABLE change_approvals ENABLE ROW LEVEL SECURITY;
ALTER TABLE change_approvals FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON merge_rules FOR ALL TO antifailure_app
  USING (org_id = current_org()) WITH CHECK (org_id = current_org() AND updated_by = current_actor());
CREATE POLICY tenant_isolation ON change_approvals FOR ALL TO antifailure_app
  USING (org_id = current_org())
  WITH CHECK (org_id = current_org() AND approved_by = current_actor() AND EXISTS (
    SELECT 1 FROM pull_requests WHERE id = change_approvals.pull_request_id AND org_id = current_org()));

CREATE POLICY github_reads_rules ON merge_rules FOR SELECT TO antifailure_app
  USING (org_id IN (SELECT org_id FROM github_installations WHERE lower(account_login) = current_github_account()));
CREATE POLICY github_reads_approvals ON change_approvals FOR SELECT TO antifailure_app
  USING (org_id IN (SELECT org_id FROM github_installations WHERE lower(account_login) = current_github_account()));
/* Whether an approval still counts depends on the reviewer's role today. */
CREATE POLICY github_reads_reviewers ON members FOR SELECT TO antifailure_app
  USING (EXISTS (SELECT 1 FROM change_approvals a JOIN github_installations i ON i.org_id = a.org_id
    WHERE a.org_id = members.org_id AND a.approved_by = members.user_id
      AND lower(i.account_login) = current_github_account()));
CREATE POLICY github_reads_reviewer_accounts ON users FOR SELECT TO antifailure_app
  USING (EXISTS (SELECT 1 FROM change_approvals a JOIN github_installations i ON i.org_id = a.org_id
    WHERE a.approved_by = users.id AND lower(i.account_login) = current_github_account()));
CREATE POLICY github_reads_plan ON organizations FOR SELECT TO antifailure_app
  USING (id IN (SELECT org_id FROM github_installations WHERE lower(account_login) = current_github_account()));
CREATE POLICY github_reads_rule_override ON entitlement_overrides FOR SELECT TO antifailure_app
  USING (feature = 'merge_rule' AND org_id IN (
    SELECT org_id FROM github_installations WHERE lower(account_login) = current_github_account()));

/* Row locks need UPDATE visibility. No replacement row is allowed. */
CREATE POLICY tenant_locks_head ON pull_requests FOR UPDATE TO antifailure_app
  USING (org_id = current_org()) WITH CHECK (false);
CREATE POLICY tenant_locks_attempt ON pr_generations FOR UPDATE TO antifailure_app
  USING (org_id = current_org()) WITH CHECK (false);

/* The callback policy also permits clearing a token. Tenant locks must never grant that write. */
CREATE POLICY tenant_cannot_write_attempt ON pr_generations AS RESTRICTIVE FOR UPDATE TO antifailure_app
  USING (true) WITH CHECK (current_org() IS NULL);

ALTER TABLE pr_generations ADD COLUMN approval_hold text, ADD COLUMN approval_review_at timestamptz;
CREATE INDEX pr_generations_held_idx ON pr_generations (pull_request_id, approval_review_at)
  WHERE state = 'passed' AND approval_review_at IS NOT NULL;
CREATE POLICY sweep_held_checks ON pr_generations FOR SELECT TO antifailure_app
  USING (current_sweeper() AND approval_review_at IS NOT NULL AND state = 'passed');
CREATE POLICY sweep_held_heads ON pull_requests FOR SELECT TO antifailure_app
  USING (current_sweeper() AND state = 'open' AND EXISTS (
    SELECT 1 FROM pr_generations g WHERE g.pull_request_id = pull_requests.id
      AND g.head_sha = pull_requests.head_sha AND g.approval_review_at IS NOT NULL AND g.state = 'passed'));
COMMIT;

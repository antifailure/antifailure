-- Checks on a timer, and who is told.
--
-- THE FAILURE THIS EXISTS FOR. The product ran when a pull request changed and
-- at no other time, and it told nobody. A workflow that broke on the main
-- branch overnight was found by the first person who opened GitHub.
--
-- FIVE TABLES. `check_schedules` is the timer of one repository.
-- `scheduled_check_runs` is one time it was due and what became of it.
-- `alert_channels` is one place a result is sent. `alert_states` is what that
-- place was last told, and `alert_messages` is what is waiting to be sent.
--
-- A MESSAGE COMES FROM A DIFFERENCE, not from an event. The worker compares the
-- newest answer of each workflow with `alert_states` and writes a message when
-- the two disagree. So a result that arrives twice changes nothing, a result
-- that came before the setting is still seen, and the order of the two does not
-- matter. The state and the message are written in one transaction.
--
-- THE ADDRESS OF A WEBHOOK IS A CREDENTIAL. Whoever holds it can post. It is
-- sealed as `provider_keys` is, bound to the organization and to this row, and
-- no route returns it. The host and the last four characters are kept beside it
-- so that a person can recognise it.
--
-- WHOSE MAIN BRANCH. A branch called main in a fork, or on a laptop, is not the
-- main branch, and nothing recorded which it was. GitHub signs what started a job
-- and on which ref, and 0053 keeps that with the job's token.
-- `runs.of_repository` and `runs.of_branch` say what it was signed for, and
-- `runs.of_project` which manifest it ran, because a repository can have two. They are
-- written once, when the run is, and are null for a run that is of no branch. The
-- run's environment is not asked, because any token can have made that row.
--
-- WHAT IT DOES TO PRODUCTION. It creates five empty tables, and adds three empty
-- columns and an index to `runs`. It rewrites no rows. The index reads `runs` once
-- and finds nothing to put in it. `runs` is taken for the migration alone from
-- there until it commits, so that is the end of the file.
-- The references take SHARE ROW EXCLUSIVE on organizations, users, members and
-- repositories until it commits, which stops writers of those four and no reader.
-- It waits at most five seconds for each lock. Then it gives up, changes nothing
-- and is run again, so nobody queues behind it for longer. The code that is
-- serving while this runs does not know the tables or the columns, and keeps
-- working on the new schema.

BEGIN;

SET LOCAL lock_timeout = '5s';

CREATE TABLE check_schedules (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id         uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  -- One timer for each repository.
  repository_id  uuid NOT NULL UNIQUE REFERENCES repositories(id) ON DELETE CASCADE,
  -- Minutes after midnight on the clock of time_zone.
  at_minute      integer NOT NULL,
  time_zone      text NOT NULL,
  -- Names out of the manifest. Empty means all of them.
  workflows      text[] NOT NULL DEFAULT '{}',
  workflow_file  text NOT NULL DEFAULT 'antifailure.yml',
  -- The next time it is due. Computed when the setting is saved and each time it
  -- fires, so a server that was not running finds what it missed in the row.
  next_fire_at   timestamptz NOT NULL,
  created_by     uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at     timestamptz NOT NULL DEFAULT now(),
  updated_at     timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT check_schedules_at_minute CHECK (at_minute BETWEEN 0 AND 1439),
  CONSTRAINT check_schedules_time_zone CHECK (length(time_zone) BETWEEN 1 AND 64),
  CONSTRAINT check_schedules_workflows CHECK (cardinality(workflows) <= 50),
  CONSTRAINT check_schedules_workflow_file CHECK (length(workflow_file) BETWEEN 1 AND 100)
);

CREATE INDEX check_schedules_org_idx ON check_schedules (org_id);
CREATE INDEX check_schedules_due_idx ON check_schedules (next_fire_at);

CREATE TABLE scheduled_check_runs (
  -- The engine reports against this id, as `scheduled-` and the id.
  id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id           uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  repository_id    uuid NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
  -- Null once the timer is removed. A run that is on still finishes.
  schedule_id      uuid REFERENCES check_schedules(id) ON DELETE SET NULL,
  due_at           timestamptz NOT NULL,
  -- The branch and the settings as they were when it was due.
  branch           text NOT NULL,
  workflows        text[] NOT NULL DEFAULT '{}',
  workflow_file    text NOT NULL,
  -- Who set the timer, for whom the run is started. It does not start when they
  -- may no longer start one.
  set_by           uuid REFERENCES users(id) ON DELETE SET NULL,
  -- starting: GitHub is being asked. asked: GitHub took the request. running:
  -- the engine said it began. finished: the engine said how it ended.
  -- not_started: GitHub or a limit refused. no_report: the deadline passed.
  state            text NOT NULL DEFAULT 'starting',
  -- The job that reports on it, in the words of runs.began_by. Null until the
  -- first report, and never changed after it.
  began_by         text,
  verdict          text,
  -- Each invariant of the run, as [{"name": ..., "value": ...}].
  rules            jsonb NOT NULL DEFAULT '[]'::jsonb,
  -- Why it did not start, in this product's own words.
  detail           text,
  attempts         integer NOT NULL DEFAULT 0,
  -- When a worker has to look at it again: the end of a lease, the next try, or
  -- the deadline for a report.
  look_at          timestamptz NOT NULL,
  started_at       timestamptz,
  finished_at      timestamptz,
  created_at       timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT scheduled_check_runs_state CHECK (state IN
    ('starting', 'asked', 'running', 'finished', 'not_started', 'no_report')),
  CONSTRAINT scheduled_check_runs_verdict CHECK (verdict IS NULL OR verdict IN
    ('pass', 'fail', 'flaky', 'blocked', 'unverified')),
  CONSTRAINT scheduled_check_runs_detail CHECK (detail IS NULL OR length(detail) <= 1000),
  -- Two servers that see the same timer write one run.
  UNIQUE (schedule_id, due_at)
);

CREATE INDEX scheduled_check_runs_org_idx ON scheduled_check_runs (org_id);
CREATE INDEX scheduled_check_runs_repository_idx
  ON scheduled_check_runs (repository_id, branch, due_at DESC);
CREATE INDEX scheduled_check_runs_open_idx ON scheduled_check_runs (look_at)
  WHERE state IN ('starting', 'asked', 'running');

CREATE TABLE alert_channels (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id         uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  repository_id  uuid NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
  kind           text NOT NULL,
  -- Null means the default branch, whatever it is called.
  branch         text,
  -- Mail goes to a member and to nobody else, so that this cannot be used to
  -- send mail to a stranger. The row goes when the membership does.
  user_id        uuid,
  host           text,
  last4          text,
  ciphertext     bytea,
  nonce          bytea,
  key_version    text,
  fingerprint    text,
  created_by     uuid REFERENCES users(id) ON DELETE SET NULL,
  created_at     timestamptz NOT NULL DEFAULT now(),
  FOREIGN KEY (org_id, user_id) REFERENCES members (org_id, user_id) ON DELETE CASCADE,
  CONSTRAINT alert_channels_kind CHECK (kind IN ('slack', 'webhook', 'mail')),
  CONSTRAINT alert_channels_branch CHECK (branch IS NULL OR length(branch) BETWEEN 1 AND 255),
  CONSTRAINT alert_channels_one_destination CHECK (
    (kind = 'mail' AND user_id IS NOT NULL AND ciphertext IS NULL AND nonce IS NULL
      AND key_version IS NULL AND fingerprint IS NULL AND host IS NULL AND last4 IS NULL)
    OR
    (kind <> 'mail' AND user_id IS NULL AND octet_length(ciphertext) > 16
      AND octet_length(nonce) > 0 AND key_version IS NOT NULL AND fingerprint IS NOT NULL
      AND host IS NOT NULL AND char_length(last4) = 4))
);

CREATE INDEX alert_channels_org_idx ON alert_channels (org_id);
CREATE INDEX alert_channels_repository_idx ON alert_channels (repository_id);

CREATE TABLE alert_states (
  org_id         uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  channel_id     uuid NOT NULL REFERENCES alert_channels(id) ON DELETE CASCADE,
  branch         text NOT NULL,
  -- run, workflow:<name> or rule:<name>.
  subject        text NOT NULL,
  failing        boolean NOT NULL,
  since          timestamptz NOT NULL,
  PRIMARY KEY (channel_id, branch, subject)
);

CREATE INDEX alert_states_org_idx ON alert_states (org_id);

CREATE TABLE alert_messages (
  -- Sent with the message and the same on every try, so that a receiver can
  -- drop a second copy.
  id               uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id           uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  channel_id       uuid NOT NULL REFERENCES alert_channels(id) ON DELETE CASCADE,
  -- The order they were written in, which is the order they are sent in.
  seq              bigint GENERATED ALWAYS AS IDENTITY,
  body             jsonb NOT NULL,
  state            text NOT NULL DEFAULT 'waiting',
  attempts         integer NOT NULL DEFAULT 0,
  look_at          timestamptz NOT NULL,
  -- A status code or this product's own words. Never what the receiver answered.
  last_error       text,
  created_at       timestamptz NOT NULL,
  sent_at          timestamptz,
  CONSTRAINT alert_messages_state CHECK (state IN ('waiting', 'sent', 'given_up')),
  CONSTRAINT alert_messages_last_error CHECK (last_error IS NULL OR length(last_error) <= 500)
);

CREATE INDEX alert_messages_org_idx ON alert_messages (org_id);
CREATE INDEX alert_messages_channel_idx ON alert_messages (channel_id, seq);
CREATE INDEX alert_messages_waiting_idx ON alert_messages (look_at) WHERE state = 'waiting';

-- ---------------------------------------------------------------------------
-- Grants
-- ---------------------------------------------------------------------------

GRANT SELECT, INSERT, UPDATE, DELETE ON check_schedules, alert_channels TO antifailure_app;
-- What happened stays until the repository or the channel goes.
GRANT SELECT, INSERT, UPDATE ON scheduled_check_runs, alert_states, alert_messages
  TO antifailure_app;
REVOKE DELETE, TRUNCATE ON scheduled_check_runs, alert_states, alert_messages
  FROM antifailure_app;

-- ---------------------------------------------------------------------------
-- Isolation
-- ---------------------------------------------------------------------------

DO $$
DECLARE t text;
BEGIN
  FOREACH t IN ARRAY ARRAY['check_schedules', 'scheduled_check_runs', 'alert_channels',
                           'alert_states', 'alert_messages'] LOOP
    EXECUTE format('ALTER TABLE %I ENABLE ROW LEVEL SECURITY', t);
    EXECUTE format('ALTER TABLE %I FORCE ROW LEVEL SECURITY', t);
    EXECUTE format('CREATE POLICY tenant_isolation ON %I FOR ALL TO antifailure_app '
      'USING (org_id = current_org()) WITH CHECK (org_id = current_org())', t);
  END LOOP;
END $$;

-- What the worker may see before it knows whose work is due. SELECT, under the
-- sweeper's own declaration, and only rows with work in them. It reads which
-- organizations have some and then does everything on a connection scoped to
-- one of them. The argument is in 0021, above teardown_claim_sweep.
CREATE POLICY schedule_due_sweep ON check_schedules
  FOR SELECT TO antifailure_app
  USING (current_sweeper() AND next_fire_at <= now());
CREATE POLICY scheduled_run_due_sweep ON scheduled_check_runs
  FOR SELECT TO antifailure_app
  USING (current_sweeper() AND state IN ('starting', 'asked', 'running') AND look_at <= now());
CREATE POLICY channel_sweep ON alert_channels
  FOR SELECT TO antifailure_app
  USING (current_sweeper());

ALTER TABLE runs
  ADD COLUMN of_repository uuid REFERENCES repositories(id) ON DELETE SET NULL,
  ADD COLUMN of_branch text,
  ADD COLUMN of_project text;
CREATE INDEX runs_of_branch_idx ON runs (of_repository, of_branch, finished_at)
  WHERE of_repository IS NOT NULL;

COMMIT;

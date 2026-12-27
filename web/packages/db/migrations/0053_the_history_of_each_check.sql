-- The history of each check.
--
-- THE FAILURE THIS EXISTS FOR. Every run was judged alone. A person reading a
-- failed check could not see whether it was new, had been there for weeks, or
-- comes and goes. The control plane could not have said so either: `verdicts`
-- holds one row for each workflow, and everything else a run found, the
-- findings, the invariants and the project's own checks, arrived only as the
-- text of a report on a pull request. A run of the main branch has no pull
-- request, so of those nothing was kept at all.
--
-- TWO TABLES. `check_runs` is one `af ci`, and `check_results` is what each
-- check said in it.
--
-- A RUN SAYS WHAT IT LOOKED AT, and that is the part everything else rests on.
-- A workflow that ran has a row whatever it said. A finding has a row only when
-- it is there, so its absence means either that somebody looked and it was
-- gone, or that nobody looked. `check_runs.looked` is the list of places the
-- run did look at, and `check_results.gone_scope` names the place a later run
-- has to have looked at before the absence of this finding means anything.
-- Empty means that no run can prove it, and then nothing says fixed.
--
-- A RUN SAYS WHAT STARTED IT. A run of main is what every pull request is
-- compared with, and a person on a laptop has main checked out too, with
-- changes nobody has committed. `trigger` is the word a reader sees.
-- `of_branch` and `of_pull_request` are what the comparison asks, and only the
-- token GitHub signed for a job can make them true, so engine_tokens keeps what
-- that token said. A sender's own word never does.
--
-- A RUN IS OF ONE PROJECT. A repository can hold several, each with a manifest
-- and checks of its own, and two of them may both have a workflow called
-- sign-up. `project` is the manifest's name. A run that did not say which has the
-- empty one, and is compared only with runs that did not say either.
--
-- A RUN BELONGS TO WHOEVER BEGAN IT. Every token of an organization can send
-- events, so a job of another branch could end a run of main and say that all of
-- it passed. `began_by` names the job that began the run, on check_runs and on
-- runs, and a report from any other one changes neither the row nor its verdicts.
--
-- WHAT IT DOES TO PRODUCTION. It creates two empty tables and adds one empty
-- column to runs and one to engine_tokens. Neither has a default, so no row is
-- rewritten, and they are the last statements: nothing reads or writes a run or
-- a token from there to the end of this file, which is a moment. The code that
-- is serving names the columns it inserts and does not see the new ones. A run
-- it began names nobody, and the next report on it says whose it is. The two
-- references take a short lock on organizations and repositories, against
-- writers and not against readers, for as long as this file takes to run.
-- lock_timeout means that it gives up and is run again, and never makes
-- everybody else queue behind it. The code that is serving while this runs does
-- not know the tables and does not touch them.

BEGIN;

SET LOCAL lock_timeout = '5s';

CREATE TABLE check_runs (
  -- Derived from the organization, the repository and the engine's own
  -- identifier for the run, the way ingest derives runs.id, so that the event
  -- that starts a run and the event that ends it write one row in either order.
  id             uuid PRIMARY KEY,
  org_id         uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  repository_id  uuid NOT NULL REFERENCES repositories(id) ON DELETE CASCADE,
  project        text NOT NULL DEFAULT '',
  -- The engine's name for the environment. Text and not a reference, because a
  -- project with only checks has no environment, and because the row outlives it.
  env_id         text,
  branch         text NOT NULL,
  -- The branch a pull request would merge into, when the run knew it.
  base_branch    text,
  pull_request   integer,
  commit_sha     text,
  -- What started it: push, schedule, pull_request, local, or the CI system's
  -- own word. Null for a run that did not say.
  trigger        text,
  -- GitHub signed that the job was started for this branch, or for this pull
  -- request. Decided when the row is written, and never again.
  of_branch      boolean NOT NULL DEFAULT false,
  of_pull_request boolean NOT NULL DEFAULT false,
  -- The run said that it checked out something else than the commit its job was
  -- started for. It is kept and shown, and never compared with.
  other_commit   boolean NOT NULL DEFAULT false,
  -- Who began it: the job GitHub signed for, or the token where nobody signed.
  -- Only the same one may write to this row again.
  began_by       text NOT NULL,
  -- running: it began and has said nothing since, which is also what a run that
  -- was killed looks like. complete: it reached its end. incomplete: it was
  -- cancelled, ran out of time or never had an environment. Only a complete run
  -- is compared with.
  state          text NOT NULL,
  reason         text,
  -- True when the run had more checks than one event may carry. The absence of
  -- a finding from such a run means nothing.
  truncated      boolean NOT NULL DEFAULT false,
  looked         text[] NOT NULL DEFAULT '{}',
  started_at     timestamptz NOT NULL,
  finished_at    timestamptz,
  -- When the end of it arrived here, by this server's clock. finished_at is
  -- what the machine that ran it says.
  reported_at    timestamptz,
  created_at     timestamptz NOT NULL DEFAULT now(),
  CONSTRAINT check_runs_state CHECK (state IN ('running', 'complete', 'incomplete')),
  CONSTRAINT check_runs_reason_length CHECK (reason IS NULL OR length(reason) <= 500)
);

-- The history of one branch of a project, and the history of the whole
-- repository.
CREATE INDEX check_runs_branch_idx
  ON check_runs (org_id, repository_id, project, branch, started_at DESC);
CREATE INDEX check_runs_repository_idx
  ON check_runs (org_id, repository_id, started_at DESC);

CREATE TABLE check_results (
  id             uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  org_id         uuid NOT NULL REFERENCES organizations(id) ON DELETE CASCADE,
  check_run_id   uuid NOT NULL REFERENCES check_runs(id) ON DELETE CASCADE,
  -- What stays the same between runs: the kind, the rule and the place, with
  -- every number that moves taken out by the engine.
  key            text NOT NULL,
  kind           text NOT NULL,
  name           text NOT NULL,
  place          text NOT NULL DEFAULT '',
  title          text NOT NULL DEFAULT '',
  -- none is a check that has no answer: blocked, unverified, or an invariant
  -- nobody could ask. It is never read as a pass.
  result         text NOT NULL,
  reason         text,
  -- What a run must have looked at before the absence of this finding from it
  -- means that the finding was not there yet, and that it is gone.
  new_scope      text NOT NULL DEFAULT '',
  gone_scope     text NOT NULL DEFAULT '',
  CONSTRAINT check_results_kind CHECK (kind IN ('workflow', 'invariant', 'check', 'finding')),
  CONSTRAINT check_results_result CHECK (result IN ('pass', 'fail', 'warn', 'flaky', 'none')),
  UNIQUE (check_run_id, key)
);

CREATE INDEX check_results_org_idx ON check_results (org_id);

-- No DELETE. A run that happened stays in the history of its branch, and both
-- tables go with the organization or the repository they belong to.
GRANT SELECT, INSERT, UPDATE ON check_runs TO antifailure_app;
GRANT SELECT, INSERT ON check_results TO antifailure_app;

ALTER TABLE check_runs ENABLE ROW LEVEL SECURITY;
ALTER TABLE check_runs FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON check_runs
  FOR ALL TO antifailure_app
  USING (org_id = current_org())
  WITH CHECK (org_id = current_org());

ALTER TABLE check_results ENABLE ROW LEVEL SECURITY;
ALTER TABLE check_results FORCE ROW LEVEL SECURITY;
CREATE POLICY tenant_isolation ON check_results
  FOR ALL TO antifailure_app
  USING (org_id = current_org())
  WITH CHECK (org_id = current_org());

-- Null for a run from before this was kept.
ALTER TABLE runs ADD COLUMN began_by text;

-- What GitHub's token said about the job an engine token was given to: the
-- repository, event, ref and sha, and the run and its attempt. Null for a token that no job was given.
ALTER TABLE engine_tokens ADD COLUMN workflow jsonb;

COMMIT;

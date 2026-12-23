-- GitHub does not send a failed webhook delivery again by itself. The control
-- plane answered 5xx and relied on the opposite, so a database that was away
-- for a moment, or a process a deploy ended inside a handler, lost a pull
-- request's check without a word.
--
-- 0021 says GitHub gives a delivery another identifier when somebody asks for it
-- again. It does not: the identifier belongs to the event and is the same on
-- every attempt, which is what lets the ledger and the table below agree.
--
-- github_redeliveries is one row per event GitHub could not deliver, kept until
-- the ledger says the event was handled or it is given up on. A row that was
-- given up on stays, because that is the only place the loss can be read.
--
-- github_redelivery_sweep is one row for the whole installation: which replica
-- is asking GitHub, how far back it has read, and when a pass last finished. The
-- last one is what lets the health page say it cannot tell, rather than nothing
-- is wrong, when no pass has finished.
--
-- WHAT THIS LOCKS. Two new tables, and one policy on github_deliveries, which
-- takes that table exclusively for the moment it takes to record it. Nothing is
-- rewritten. It only adds, so the release serving while this runs reads and
-- writes exactly what it did before.

BEGIN;

CREATE TABLE github_redeliveries (
  -- The x-github-delivery header, the same on every attempt at one event.
  delivery_id     text PRIMARY KEY,
  -- GitHub's number for the newest failed attempt, which is what a redelivery
  -- is asked for by. Text, because it does not fit a JavaScript number.
  attempt_id      text NOT NULL,
  event           text NOT NULL,
  action          text,
  -- When GitHub first tried. This is the time of the event, and a handler
  -- compares against it to tell an old event from a new one.
  first_failed_at timestamptz NOT NULL,
  last_status     text,
  asks            integer NOT NULL DEFAULT 0,
  last_asked_at   timestamptz,
  next_ask_at     timestamptz NOT NULL,
  state           text NOT NULL DEFAULT 'waiting'
                    CHECK (state IN ('waiting', 'recovered', 'given_up')),
  -- One sentence, for a row that was given up on. Never a payload.
  reason          text,
  settled_at      timestamptz
);
CREATE INDEX github_redeliveries_open_idx ON github_redeliveries (next_ask_at)
  WHERE state = 'waiting';
CREATE INDEX github_redeliveries_given_up_idx ON github_redeliveries (settled_at)
  WHERE state = 'given_up';

CREATE TABLE github_redelivery_sweep (
  only_row        boolean PRIMARY KEY DEFAULT true CHECK (only_row),
  holder          text,
  leased_until    timestamptz,
  -- Everything GitHub logged before this has been read.
  read_through    timestamptz,
  -- A reading that did not reach read_through yet: where it goes on, and when
  -- it began. Null when none is unfinished.
  cursor          text,
  reading_since   timestamptz,
  last_finished_at timestamptz,
  last_error      text
);
INSERT INTO github_redelivery_sweep DEFAULT VALUES;

GRANT SELECT, INSERT, UPDATE ON github_redeliveries TO antifailure_app;
GRANT SELECT, UPDATE ON github_redelivery_sweep TO antifailure_app;
REVOKE DELETE, TRUNCATE ON github_redeliveries, github_redelivery_sweep FROM antifailure_app;

ALTER TABLE github_redeliveries ENABLE ROW LEVEL SECURITY;
ALTER TABLE github_redeliveries FORCE ROW LEVEL SECURITY;
ALTER TABLE github_redelivery_sweep ENABLE ROW LEVEL SECURITY;
ALTER TABLE github_redelivery_sweep FORCE ROW LEVEL SECURITY;

-- Neither table names an organization, and no tenant may read either.
CREATE POLICY redelivery_sweep ON github_redeliveries
  FOR ALL TO antifailure_app
  USING (current_sweeper()) WITH CHECK (current_sweeper());
CREATE POLICY redelivery_sweep ON github_redelivery_sweep
  FOR ALL TO antifailure_app
  USING (current_sweeper()) WITH CHECK (current_sweeper());

-- A delivery being handled may read the one row about itself, to learn that it
-- is late and since when.
CREATE POLICY github_delivery_reads_its_own_failure ON github_redeliveries
  FOR SELECT TO antifailure_app
  USING (delivery_id = current_github_delivery());

-- The sweep has to know whether the ledger has a delivery as handled. It sees
-- the rows GitHub reported as failed and no others, so this does not open the
-- ledger to every sweeper.
CREATE POLICY redelivery_sweep_reads_the_ledger ON github_deliveries
  FOR SELECT TO antifailure_app
  USING (current_sweeper() AND delivery_id IN (SELECT r.delivery_id FROM github_redeliveries r));

COMMIT;

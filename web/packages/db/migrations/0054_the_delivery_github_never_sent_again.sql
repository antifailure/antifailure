-- A GitHub delivery that failed was removed from the ledger, so when it came
-- again nothing knew that it was old, and what its payload said about a moment
-- long past was believed.
--
-- The row now stays. first_received_at is when the event first reached for us and
-- never moves; failed_at says that the last attempt failed and the claim is free.
--
-- 0021 says GitHub gives a delivery another identifier when somebody asks for it
-- again. It does not: the identifier belongs to the event and is the same on
-- every attempt, which is what lets one row speak for all of them.
--
-- WHAT THIS LOCKS. github_deliveries, exclusively, until the commit. Two columns
-- without a default are a change of the catalog and rewrite nothing. The runner
-- gives up after LOCK_TIMEOUT_MS, three seconds, and then nothing of this file
-- stays, so deliveries do not queue behind it. The release serving while this runs
-- names its columns and goes on as before.

BEGIN;

ALTER TABLE github_deliveries
  ADD COLUMN first_received_at timestamptz,
  ADD COLUMN failed_at timestamptz;

COMMIT;

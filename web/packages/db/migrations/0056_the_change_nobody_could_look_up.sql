-- The change nobody could look up.
--
-- THE FAILURE THIS EXISTS FOR. A check named the commit it ran on, but
-- nobody could find the change by author or tell who merged it. The person
-- who approved running a fork may be somebody else.
--
-- WHAT IT DOES TO PRODUCTION. Three nullable columns with no default leave
-- existing rows alone. Older writers name their columns. Bound the wait for
-- the table lock so a busy installation can retry without holding up traffic.

BEGIN;
SET LOCAL lock_timeout = '5s';

ALTER TABLE pull_requests
  ADD COLUMN author_login text,
  ADD COLUMN merged_at timestamptz,
  ADD COLUMN merged_by text;

COMMIT;

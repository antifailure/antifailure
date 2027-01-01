-- The plan that was spelled differently.
--
-- THE FAILURE THIS EXISTS FOR. An operator typed the name of a plan by hand, and
-- "Enterprise" was saved as typed. Every limit is looked up by "enterprise", so that
-- organization was held to the free plan's three app copies and five seats while its
-- own Plan page said Enterprise. The form now offers only the plans there are; this
-- corrects the names saved before it did.
--
-- ONLY THE SPELLING. A name that differs in more than its letter case and the spaces
-- around it is left alone, because which plan was meant is not for a migration to guess.
--
-- WHY THE ROW POLICY IS LIFTED FOR THE OWNER. This table is under FORCE ROW LEVEL
-- SECURITY, so an owner without BYPASSRLS, which is what a managed Postgres gives,
-- would update no row and report success. It is put back in the same transaction, and
-- nobody else can see the table in between: ALTER TABLE holds it until the commit.

BEGIN;
SET LOCAL lock_timeout = '5s';

ALTER TABLE organizations NO FORCE ROW LEVEL SECURITY;

UPDATE organizations SET plan = lower(btrim(plan)), updated_at = now()
WHERE lower(btrim(plan)) IN ('free', 'team', 'enterprise')
  AND plan <> lower(btrim(plan));

ALTER TABLE organizations FORCE ROW LEVEL SECURITY;

COMMIT;

# fixed

`af mask plan` and the golden run disagreed about which columns existed, because the plan's role could not see some platform tables.

The masking catalog was read from `information_schema`, which shows a role only the tables it has a privilege on. The plan read the source as a role with no access to Supabase's `net` and `supabase_functions` tables, the run read the branch as one that owns them, and the run printed "columns copied unchanged with no rule" for tables the plan never mentioned. The catalog is now read from `pg_catalog`, which lists every table, with the same type names as before.

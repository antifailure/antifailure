---
title: permission denied to create extension "pageinspect"
description: Some extensions are for superusers only, others need the CREATE right on the database. The hint tells you which case you have.
message: permission denied to create extension "%s"
kind: access
related: extension-is-not-available, permission-denied-for-database, must-be-owner-of-extension
---
**Read the hint. Some extensions may only be created by a superuser. For the "trusted" ones, the right `CREATE` on the database is enough.** Let an administrator run the statement once.
After that, other roles can use what the extension opens to them. The functions of `pageinspect` stay with superusers.

```sql setup
CREATE ROLE app;
SET ROLE app;
```

```sql fails
CREATE EXTENSION pageinspect;
```

```sql fails
CREATE EXTENSION pg_trgm;
```

The two hints are different. `pageinspect` can read the raw pages of any table, so it stays with superusers. `pg_trgm` is trusted:

```sql works
RESET ROLE;
GRANT CREATE ON DATABASE work TO app;
SET ROLE app;
CREATE EXTENSION pg_trgm;
```

## Which ones are trusted

```sql works
SELECT name, superuser, trusted FROM pg_available_extension_versions
WHERE name IN ('pgcrypto', 'pg_trgm', 'uuid-ossp', 'citext', 'pg_stat_statements', 'pageinspect', 'postgres_fdw')
GROUP BY name, superuser, trusted ORDER BY trusted DESC, name;
```

## In a migration

`CREATE EXTENSION IF NOT EXISTS` is fine for a role without rights, if the extension is there already. So let an administrator create it once, and keep the line in the migration for new databases:

```sql works
CREATE EXTENSION IF NOT EXISTS pg_trgm;
```

On a hosted database you have no superuser. The provider has a list of extensions that its administrator role may create. If yours is not on the list, no `GRANT` will help.

## Perhaps you do not need it

`uuid-ossp` and `pgcrypto` are often loaded for a random `uuid` only. That is built in:

```sql works
SELECT length(gen_random_uuid()::text);
```

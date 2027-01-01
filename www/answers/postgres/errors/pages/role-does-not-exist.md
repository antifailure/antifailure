---
title: role "app" does not exist
description: Roles belong to the whole server and are not in a dump of one database. How to find the right name, and why capital letters matter.
message: role "%s" does not exist
kind: access
related: must-be-able-to-set-role, permission-denied-for-table, permission-denied-for-schema
---
**The server has no role with this name. Roles belong to the server and not to a database, so a dump of one database does not bring them along.** Create the role before you run the statement again.

```sql setup
CREATE TABLE orders (id integer);
```

```sql fails
GRANT SELECT ON orders TO app;
```

```sql works
CREATE ROLE app;
GRANT SELECT ON orders TO app;
```

A role for signing in needs `LOGIN` as well. `CREATE USER` is the same as `CREATE ROLE ... LOGIN`.

## Capital letters

Without double quotes, Postgres makes all letters small. A role that was made with quotes is only found with them:

```sql works
CREATE ROLE "Auditor";
```

```sql fails
GRANT SELECT ON orders TO Auditor;
```

```sql works
GRANT SELECT ON orders TO "Auditor";
SELECT rolname FROM pg_roles WHERE rolname ILIKE 'audit%';
```

## In a restore or a migration

The error comes for each `GRANT` and `OWNER TO` that names the missing role. The tables and the data are usually there. Three ways to go on:

- Bring the roles first, with `pg_dumpall --roles-only` on the old server. Without a superuser there, as on most hosted databases, add
  `--no-role-passwords` and set the passwords again.
- Restore without owners and rights, with `pg_restore --no-owner --no-privileges`.
- In a migration that runs on many servers, make the role only if it is missing:

```sql works
DO $$
BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'app') THEN
    CREATE ROLE app;
  END IF;
END $$;
```

There is no `CREATE ROLE IF NOT EXISTS`, so this is the usual way.

## When you connect

The same words can appear before any query runs. If you name no user, psql takes the name that you have on your computer. Say who you are with `psql -U postgres`.

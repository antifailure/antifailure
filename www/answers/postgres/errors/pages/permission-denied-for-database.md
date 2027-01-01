---
title: permission denied for database
description: CREATE SCHEMA and some extensions need the CREATE right on the database itself. How to give it, and why temporary tables can fail too.
message: permission denied for database %s | permission denied to create temporary tables in database "%s"
kind: access
related: permission-denied-for-schema, permission-denied-to-create-extension, permission-denied-to-create-database
---
**To make a new schema, a role needs the right `CREATE` on the database.** It does not have that by default, even when it may create tables in `public`. The owner of the database can give
it, or can make the schema for the role.

```sql setup
CREATE ROLE app;
GRANT CREATE ON SCHEMA public TO app;
SET ROLE app;
```

```sql fails
CREATE SCHEMA billing;
```

## Make the schema for the role

If the app needs only this one schema, this is the smaller step. The role owns the schema and may do everything in it, and nothing outside:

```sql works
RESET ROLE;
CREATE SCHEMA billing AUTHORIZATION app;
SET ROLE app;
CREATE TABLE billing.invoices (id integer PRIMARY KEY);
```

## Give the right on the database

For a migration tool that makes schemas itself, give the right. The name of the database here is `work`:

```sql works
RESET ROLE;
GRANT CREATE ON DATABASE work TO app;
SET ROLE app;
CREATE SCHEMA reports;
```

`CREATE SCHEMA IF NOT EXISTS` does not save you from this error. Postgres checks the right before it looks whether the schema is there:

```sql setup
RESET ROLE;
REVOKE CREATE ON DATABASE work FROM app;
SET ROLE app;
```

```sql fails
CREATE SCHEMA IF NOT EXISTS reports;
```

So a migration that only repeats what exists can fail for a role with few rights. It does not help that the role owns the schema, as here. Run the migration with a role that has `CREATE` on the database, or ask first whether the schema exists:

```sql works
DO $$
BEGIN
  IF to_regnamespace('reports') IS NULL THEN
    CREATE SCHEMA reports;
  END IF;
END $$;
```

## Temporary tables

This right, `TEMPORARY`, is normally open to everybody. Some setups take it away:

```sql setup
RESET ROLE;
REVOKE TEMPORARY ON DATABASE work FROM PUBLIC;
SET ROLE app;
```

```sql fails
CREATE TEMP TABLE import (id integer);
```

```sql works
RESET ROLE;
GRANT TEMPORARY ON DATABASE work TO app;
SET ROLE app;
CREATE TEMP TABLE import (id integer);
```

---
title: permission denied for schema public
description: Since Postgres 15, not everybody may create tables in public. How to give the right, and what USAGE means for other schemas.
message: permission denied for schema %s
kind: access
related: permission-denied-for-table, no-schema-has-been-selected-to-create-in, permission-denied-for-database
---
**Your role may not create things in this schema. In a database made with Postgres 15 or later, only its owner may do that in `public`.** Give the role
`CREATE` on the schema, or better, a schema of its own.

```sql setup
CREATE ROLE app;
SET ROLE app;
```

```sql fails
CREATE TABLE orders (id integer PRIMARY KEY);
```

Up to version 14 this worked for every role, so it turns up on a new server with an old setup script. `GRANT ALL ON DATABASE` is what many people try first. It does not help, because
a right on the database says nothing about the schemas in it:

```sql works
RESET ROLE;
DO $$ BEGIN EXECUTE format('GRANT ALL ON DATABASE %I TO app', current_database()); END $$;
SET ROLE app;
```

```sql fails
CREATE TABLE orders (id integer PRIMARY KEY);
```

This does:

```sql works
RESET ROLE;
GRANT CREATE ON SCHEMA public TO app;
SET ROLE app;
CREATE TABLE orders (id integer PRIMARY KEY);
```

If the database is only for this app, you can also make the role its owner with `ALTER DATABASE ... OWNER TO app`. The owner of the database may create in
`public`.

## Another schema, and only reading

To see anything in a schema, a role needs `USAGE` on it. A right on the table alone is not enough:

```sql setup
RESET ROLE;
CREATE SCHEMA billing;
CREATE TABLE billing.invoices (id integer PRIMARY KEY);
GRANT SELECT ON billing.invoices TO app;
SET ROLE app;
```

```sql fails
SELECT * FROM billing.invoices;
```

```sql works
RESET ROLE;
GRANT USAGE ON SCHEMA billing TO app;
SET ROLE app;
SELECT count(*) FROM billing.invoices;
```

`USAGE` opens the door, and the rights on each table say what you may do inside. The role needs both.

To see who may do what, where `U` is `USAGE` and `C` is `CREATE`:

```sql works
SELECT nspname, nspacl FROM pg_namespace WHERE nspname IN ('public', 'billing') ORDER BY nspname;
```

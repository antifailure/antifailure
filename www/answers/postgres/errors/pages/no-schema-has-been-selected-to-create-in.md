---
title: no schema has been selected to create in
description: None of the schemas in search_path exist, or the path is empty. How to see the path, and why a restored dump can cause this.
message: no schema has been selected to create in
kind: setting
related: schema-does-not-exist, permission-denied-for-schema
---
**You gave a name without a schema, and `search_path` holds no schema that exists.** So Postgres does not know where to
put the new table. Write the schema in front of the name, or repair `search_path`.

Postgres does not complain when you set a path to a schema that is not there:

```sql works
SET search_path = shop;
```

The error comes later, at the first thing you create:

```sql fails
CREATE TABLE orders (id integer PRIMARY KEY);
```

## See what is wrong

`SHOW` gives what was asked for. `current_schemas` gives what really exists:

```sql works
SHOW search_path;
SELECT current_schemas(false);
```

Empty brackets mean that nothing on the path exists, or that you may not use it. Create the schema, or go back to the
default:

```sql works
CREATE SCHEMA shop;
CREATE TABLE orders (id integer PRIMARY KEY);
SELECT schemaname, tablename FROM pg_tables WHERE tablename = 'orders';
```

## After you ran a dump file

A file from `pg_dump` empties the path at the start, with this line:

```sql works
SELECT pg_catalog.set_config('search_path', '', false);
```

The dump writes the schema in front of every name, so it needs no path. But the setting stays for the rest of the
session. If a migration tool runs the file and then goes on over the same connection, its next statement fails:

```sql fails
CREATE TABLE customers (id integer PRIMARY KEY);
```

```sql works
RESET search_path;
CREATE TABLE customers (id integer PRIMARY KEY);
```

If you keep such a file as your first migration, remove that line from it, or add the `RESET` at the end.

## If it happens for one user only

A role or a database can have a path of its own, set with `ALTER ROLE ... SET search_path`. This shows them:

```sql works
SELECT setdatabase, setrole::regrole, setconfig FROM pg_db_role_setting;
```

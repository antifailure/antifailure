---
title: type "datetime" does not exist
description: The type has another name in Postgres, comes from an extension, or is in a schema you do not search. A list of the usual names from other databases.
message: type "%s" does not exist
kind: migration
related: type-already-exists, operator-class-does-not-exist-for-access-method, extension-is-not-available
---
**Postgres has no type with this name here. If the SQL was written for MySQL or SQL Server, the type only has another name.** If the name is right, the extension or the migration that creates the type did not run in this database.

```sql fails
CREATE TABLE orders (id integer PRIMARY KEY, placed_at datetime);
```

```sql works
CREATE TABLE orders (id integer PRIMARY KEY, placed_at timestamptz);
```

## The usual names

- `datetime` and `datetime2`: `timestamptz`, or `timestamp` without a time zone
- `double`: `double precision`
- `tinyint`: `smallint`, or `boolean` for yes and no
- `blob` and `varbinary`: `bytea`
- `nvarchar` and `longtext`: `text`
- `number`: `numeric` or `bigint`
- `uniqueidentifier`: `uuid`

```sql setup hidden
DO $$ BEGIN
  IF EXISTS (SELECT FROM unnest(ARRAY['datetime', 'datetime2', 'double', 'tinyint', 'blob', 'varbinary', 'nvarchar', 'longtext', 'number', 'uniqueidentifier']) AS name WHERE to_regtype(name) IS NOT NULL) THEN
    RAISE EXCEPTION 'one of these is a type';
  END IF;
END $$;
```

```sql works
CREATE TABLE files (
  id      uuid PRIMARY KEY,
  name    text,
  content bytea,
  size    bigint,
  rating  double precision,
  hidden  boolean
);
```

## From an extension

```sql fails
CREATE TABLE users (id integer PRIMARY KEY, email citext);
```

```sql works
CREATE EXTENSION citext;
CREATE TABLE users (id integer PRIMARY KEY, email citext);
```

The extension has to be created in each database, also in the one for tests. If it is there and the error stays, it is in a schema that is not on your `search_path`:

```sql works
SELECT t.typname, t.typnamespace::regnamespace AS schema
FROM pg_type t WHERE t.typname = 'citext';
```

## Your own type

An enum that was made with quotes and a capital letter needs the quotes each time. This is the usual trap with tools that name the type after a class:

```sql setup
CREATE TYPE "OrderStatus" AS ENUM ('open', 'paid');
```

```sql fails
ALTER TABLE orders ADD COLUMN status OrderStatus;
```

```sql works
ALTER TABLE orders ADD COLUMN status "OrderStatus";
```

The message shows `orderstatus` in small letters. That is how you recognise it.

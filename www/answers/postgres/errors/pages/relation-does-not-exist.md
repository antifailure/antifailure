---
title: relation "users" does not exist
description: Postgres found no table or view with this name. It may be in another schema or database, or have capital letters. How to find out which it is.
message: relation "%s" does not exist
kind: query
related: column-does-not-exist, missing-from-clause-entry-for-table, syntax-error-at-or-near-user
---
**Postgres found no table, view or sequence with this name in the schemas that it searches.** The table can still be
there: with capital letters in its name, in another schema, or in another database. Look for it first, before you
create it again.

```sql setup
CREATE SCHEMA shop;
CREATE TABLE shop.orders (id integer PRIMARY KEY, total integer);
CREATE TABLE "Customers" (id integer PRIMARY KEY, name text);
```

## Look for it

```sql works
SELECT schemaname, tablename FROM pg_tables
WHERE tablename ILIKE '%order%' OR tablename ILIKE '%customer%' ORDER BY tablename;
```

If the list is empty, check where you are with `SELECT current_database();`. An app that is connected to the wrong
database, or to one without its migrations, gets the same message.

## Capital letters

```sql fails
SELECT name FROM Customers;
```

The message says `customers`. Postgres turns names without quotes into small letters, and the table was made with
quotes and a capital C. Tools that create tables from class names do this.

```sql works
SELECT name FROM "Customers";
```

## Another schema

```sql fails
SELECT total FROM orders;
```

Name the schema, or add it to the search path of the session:

```sql works
SELECT total FROM shop.orders;
SET search_path = shop, public;
SELECT total FROM orders;
```

To set it for each new connection of a user, use `ALTER ROLE app SET search_path = shop, public;`. A connection pool
that shares connections between users may lose a plain `SET`.

## A WITH query that refers to itself

If the name belongs to a `WITH` query, `DETAIL` says so, and the word `RECURSIVE` is missing:

```sql fails
WITH counter AS (SELECT 1 AS n UNION ALL SELECT n + 1 FROM counter WHERE n < 3)
SELECT n FROM counter;
```

```sql works
WITH RECURSIVE counter AS (SELECT 1 AS n UNION ALL SELECT n + 1 FROM counter WHERE n < 3)
SELECT n FROM counter;
```

## Only in production

Then a migration may be missing there, or the new version of the app was live before it. The app may also log in as a
user who has no right to use the schema. Postgres then leaves that schema out of the search and says nothing about it:

```sql fails
CREATE ROLE app;
GRANT SELECT ON shop.orders TO app;
SET ROLE app;
SELECT total FROM orders;
```

The right on the table is there, and the one on the schema is missing:

```sql works
RESET ROLE;
GRANT USAGE ON SCHEMA shop TO app;
SET ROLE app;
SELECT total FROM orders;
```

With the schema in front, `shop.orders`, the first try would have said `permission denied for schema shop`. That is
easier to understand, so use the full name when you look for the cause.

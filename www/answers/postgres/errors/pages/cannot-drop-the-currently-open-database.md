---
title: cannot drop the currently open database
description: You are connected to the database you want to drop or rename. Connect to another one, for example postgres, and run it from there.
message: cannot drop the currently open database | current database cannot be renamed
kind: migration
related: database-is-being-accessed-by-other-users, cannot-run-inside-a-transaction-block
---
**You are inside the database that you want to remove. Connect to another one first and drop it from there.** Nearly every server has a database called `postgres` for this kind of work.

```sql setup
CREATE DATABASE shop;
\c shop
```

```sql fails
DROP DATABASE shop;
```

```sql fails
ALTER DATABASE shop RENAME TO shop_old;
```

`WITH (FORCE)` does not help. It ends the connections of others, not your own:

```sql fails
DROP DATABASE shop WITH (FORCE);
```

## Change the connection

In `psql`, `\c` does that:

```sql works
\c postgres
ALTER DATABASE shop RENAME TO shop_old;
DROP DATABASE shop_old;
```

An app or a script has to open a new connection with another database name in the address. There is no SQL statement that moves a connection from one database to another. The commands `dropdb` and `createdb` do it right by themselves, because they connect to `postgres`.

## If you only want to empty it

You do not have to leave for that, and the settings and rights of the database stay. Drop the schema with everything in it, and make it again:

```sql works
\c work
CREATE TABLE orders (id integer PRIMARY KEY);
DROP SCHEMA public CASCADE;
CREATE SCHEMA public;
SELECT count(*) AS tables_left FROM pg_tables WHERE schemaname = 'public';
```

All tables in `public` are gone after this, with their rows. Other schemas stay as they are. Extensions that lived there are gone as well, so create them again. The new schema also has no special rights. If other roles used `public`, give them back their `USAGE`.

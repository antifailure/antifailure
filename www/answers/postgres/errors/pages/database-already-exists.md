---
title: database "shop" already exists
description: CREATE DATABASE knows no IF NOT EXISTS and cannot run in a DO block. A line for psql that creates the database only when it is missing.
message: database "%s" already exists
kind: migration
related: cannot-be-executed-from-a-function, database-is-being-accessed-by-other-users, role-already-exists
---
**The server has a database with this name, and `CREATE DATABASE` has no `IF NOT EXISTS`.** Use the one that is there, or ask first and create it only when it is missing. Dropping it to start again deletes all of its data.

```sql setup
CREATE DATABASE shop;
```

```sql fails
CREATE DATABASE shop;
```

## Look before you decide

```sql works
SELECT datname, pg_get_userbyid(datdba) AS owner, pg_encoding_to_char(encoding) AS encoding
FROM pg_database WHERE datname = 'shop';
```

A database with the right name can still have the wrong owner or encoding. Then the next step of your setup fails with a message that does not mention this.

## Create it only when it is missing

For `psql`, this is one statement. The query writes the command only when there is no such database, and `\gexec` runs it:

```sql works
SELECT 'CREATE DATABASE shop' WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'shop') \gexec
SELECT 'CREATE DATABASE shop_test' WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = 'shop_test') \gexec
```

Nothing was printed for the first line, because there was nothing to do.

A `DO` block with an `IF` does not work here. `CREATE DATABASE` cannot run inside a function, and a `DO` block is one.

## In a container

The official image creates the database from `POSTGRES_DB` by itself when it starts with an empty data folder. A setup script with the same `CREATE DATABASE` then fails. Remove one of the two.

## For tests

A name that is used once cannot be taken. Add the number of the run to it, and drop the database at the end:

```sql works
CREATE DATABASE shop_test_4711;
DROP DATABASE shop_test_4711;
```

```sql setup hidden
DROP DATABASE shop;
DROP DATABASE shop_test;
```

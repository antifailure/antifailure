---
title: cross-database references are not implemented
description: A query cannot read a table of another database on the same server. Use schemas, a second connection, or postgres_fdw. All three in short.
message: cross-database references are not implemented: "%s.%s.%s" | cross-database references are not implemented: %s
kind: query
related: schema-does-not-exist, relation-already-exists
---
**A connection sees only its own database, also when the other one is on the same server.** A name with three parts works only for the database that you are in. Connect to the other one, or make its table visible with `postgres_fdw`.

```sql setup
CREATE DATABASE shop;
\c shop
CREATE TABLE users (id integer PRIMARY KEY, name text);
INSERT INTO users VALUES (1, 'Ada');
\c work
```

```sql fails
SELECT * FROM shop.public.users;
```

A function of the other database is no nearer:

```sql fails
SELECT shop.public.total_of_today();
```

In MySQL, `shop.users` is a table in another database. The closest thing in Postgres is a schema. If your parts belong together, put them into one database with a schema for each:

```sql works
CREATE SCHEMA shop;
CREATE TABLE shop.users (id integer PRIMARY KEY, name text);
SELECT count(*) FROM shop.users;
```

## Read from the other database

`postgres_fdw` opens a connection to it in the background. After this, the table looks as if it were here:

```sql works
CREATE EXTENSION postgres_fdw;
CREATE SERVER shop_server FOREIGN DATA WRAPPER postgres_fdw OPTIONS (host '127.0.0.1', dbname 'shop');
CREATE USER MAPPING FOR current_user SERVER shop_server OPTIONS (user 'postgres');
CREATE SCHEMA other_shop;
IMPORT FOREIGN SCHEMA public LIMIT TO (users) FROM SERVER shop_server INTO other_shop;
SELECT * FROM other_shop.users;
```

Know the limits before you build on it. Each query goes over a second connection, also on the same machine. A foreign key cannot point at such a table. When the original gets a new column, you have to add it here too, with `ALTER FOREIGN TABLE ... ADD COLUMN`. A second import stops, because the table is there already. In a real setup the mapping contains a password, so keep it out of your migration files.

## Three parts by mistake

Two dots also appear where no other database was meant. With quotes in the wrong place, a tool may write a schema, a table and a column where only a table belongs:

```sql fails
CREATE TABLE shop.users.archive (id integer);
```

```sql works
CREATE TABLE shop.users_archive (id integer);
```

```sql setup hidden
DROP DATABASE shop WITH (FORCE);
```

---
title: permission denied to create database
description: The role lacks CREATEDB. Typical for migration tools and tests that make a second database. How to give the right or avoid needing it.
message: permission denied to create database
kind: access
related: permission-denied-to-create-role, permission-denied-for-database, database-already-exists
---
**Creating a database needs the attribute `CREATEDB`, and your role does not have it.** A superuser can give it, or can create the database and make your role its owner. In production the second way
is better.

```sql setup
CREATE ROLE app;
SET ROLE app;
```

```sql fails
CREATE DATABASE app_test;
```

## On your machine and in tests

Some migration tools make a second, empty database to compare the structure, and many test setups make one for each run. There the right is fine:

```sql works
RESET ROLE;
ALTER ROLE app CREATEDB;
SET ROLE app;
CREATE DATABASE app_test;
```

The role owns what it creates, so it may also drop it again:

```sql works
DROP DATABASE app_test;
```

## In production

The app does not need to create databases there. Make the database once, as an administrator:

```sql works
RESET ROLE;
ALTER ROLE app NOCREATEDB;
CREATE DATABASE shop OWNER app;
SELECT datname, pg_get_userbyid(datdba) AS owner FROM pg_database WHERE datname = 'shop';
```

If your tool asks for a second database even when it only applies migrations, look for two commands in its manual: one for development, which compares, and one for
production, which only runs the files. Or give it the address of a database that exists.

## It is an attribute and not a right

`GRANT ALL PRIVILEGES` does not include it, and a member does not get it from a group. This is a part of the role itself:

```sql works
SELECT rolname, rolcreatedb, rolcreaterole, rolsuper FROM pg_roles WHERE rolname = 'app';
```

```sql setup hidden
DROP DATABASE shop;
```

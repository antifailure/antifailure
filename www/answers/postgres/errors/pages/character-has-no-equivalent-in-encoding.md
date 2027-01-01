---
title: character with byte sequence 0xc5 0x99 in encoding "UTF8" has no equivalent in encoding "LATIN1"
description: The database is fine, but your client asked for an older encoding that lacks this letter. How to check client_encoding and switch it to UTF8.
message: character with byte sequence %s in encoding "%s" has no equivalent in encoding "%s"
kind: setting
related: invalid-byte-sequence-for-encoding-utf8, invalid-value-for-parameter
---
**Postgres has to translate a text into the encoding of your client, and that encoding has no such letter.** Your data is not damaged. Set `client_encoding` to
`UTF8`, which has all of them.

```sql setup
CREATE TABLE composers (name text);
INSERT INTO composers VALUES ('Bach'), ('Dvořák');
```

```sql fails
SET client_encoding = 'LATIN1';
SELECT name FROM composers;
```

One name is enough to stop the whole result. Everything before it worked, so such an app can run for years until the first customer with another alphabet arrives.

```sql works
SHOW client_encoding;
SET client_encoding = 'UTF8';
SELECT name FROM composers;
```

## Where the setting comes from

Look for the variable `PGCLIENTENCODING`, an `options` or `client_encoding` part in the connection address, and the settings of the driver. `psql` in a terminal takes it from
the settings of the terminal. A role or a database can have it too:

```sql works
SELECT setdatabase, setrole, setconfig FROM pg_db_role_setting WHERE setconfig::text LIKE '%client_encoding%';
```

## If the other side really needs Latin 1

Then you must decide what happens to the letters that it does not have. Find them first:

```sql works
SELECT name FROM composers WHERE name ~ '[^\u0001-\u00ff]';
```

`unaccent` replaces letters with an accent by the plain letter. It is an extension that comes with Postgres. It does not help with other scripts: a Chinese name stays as it is and
gives the same error.

```sql works
CREATE EXTENSION unaccent;
SELECT convert_from(convert_to(unaccent(name), 'LATIN1'), 'LATIN1') AS name FROM composers;
```

## A database that is not UTF8

The message can also mean the other direction. Then the app sends UTF-8, and the database itself has the old encoding and cannot store the letter. This tells
you which case you have:

```sql works
SHOW server_encoding;
```

If it says `UTF8`, the setting of the client is the reason, as above. If not, no setting helps. You need a new database with `ENCODING 'UTF8'`, and a dump and a
restore.

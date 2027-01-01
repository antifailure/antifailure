---
title: cannot execute INSERT in a read-only transaction
description: The connection is on a replica, or somebody switched writing off for the transaction, the user or the database. How to find out which one it is.
message: cannot execute %s in a read-only transaction
kind: setting
related: relation-does-not-exist, current-transaction-is-aborted, canceling-statement-due-to-statement-timeout
---
**Writing is switched off for this transaction. Either you are connected to a replica, or a setting makes the transaction
read-only.** Two questions show which one it is.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
```

```sql fails
SET default_transaction_read_only = on;
INSERT INTO users VALUES (1, 'Ada');
```

```sql works
SELECT pg_is_in_recovery() AS replica, current_setting('transaction_read_only') AS read_only;
```

## If "replica" is true

Then no setting helps. The app must talk to the main server. After a failover, an old connection or an old DNS entry can still lead
to the server that is a replica now. `psql` and the drivers that are built on `libpq` look for the right one if you give them both
addresses and `target_session_attrs=read-write`. Other drivers have their own word for it, such as `targetServerType=primary` in JDBC.

## If only "read_only" is on

See where the setting comes from:

```sql works
SELECT setting, source FROM pg_settings WHERE name = 'default_transaction_read_only';
```

`session` means that the app or a pool set it. `user` or `database` means that somebody wrote it down with `ALTER ROLE` or
`ALTER DATABASE`, which some hosts do when the disk is full. Ask for the reason before you switch it off.

```sql works
SET default_transaction_read_only = off;
INSERT INTO users VALUES (1, 'Ada');
```

## A single transaction

Frameworks often have a mark for methods that only read, and send this:

```sql fails
BEGIN READ ONLY;
UPDATE users SET name = 'Ada L.' WHERE id = 1;
```

```sql works
ROLLBACK;
BEGIN;
UPDATE users SET name = 'Ada L.' WHERE id = 1;
COMMIT;
```

## It also stops things that look like reads

`SELECT ... FOR UPDATE` takes a lock and `nextval` moves a counter, so both count as writing:

```sql fails
BEGIN READ ONLY;
SELECT * FROM users FOR UPDATE;
```

```sql works
ROLLBACK;
```

A function that you call with `SELECT` can write inside. Then the message names the statement in the function, and `CONTEXT` says where
it is.

---
title: CREATE INDEX CONCURRENTLY cannot run inside a transaction block
description: Some statements refuse to run in a transaction, and most migration tools open one for you. How to get the statement out of it.
message: %s cannot run inside a transaction block
kind: migration
related: cannot-be-executed-from-a-function, cannot-create-index-on-partitioned-table-concurrently, can-only-be-used-in-transaction-blocks
---
**This statement has to run alone, outside of any transaction. If you wrote no `BEGIN`, your migration tool did.** Put the
statement into a migration of its own and switch the transaction off for that one.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, placed_on date);
```

```sql fails
BEGIN;
CREATE INDEX CONCURRENTLY orders_placed_on ON orders (placed_on);
```

```sql works
ROLLBACK;
CREATE INDEX CONCURRENTLY orders_placed_on ON orders (placed_on);
```

`CONCURRENTLY` needs several transactions, one after the other, so that the app can go on writing between them. That is
why it cannot be a part of yours.

## Without a BEGIN

Two statements that are sent as one piece of text also share a transaction. `\;` does that in `psql`, and many database libraries
do it when you pass them a whole file:

```sql fails
SELECT 1 \; DROP INDEX CONCURRENTLY orders_placed_on;
```

Send it alone:

```sql works
DROP INDEX CONCURRENTLY orders_placed_on;
```

## Which statements

- `CREATE INDEX`, `DROP INDEX` and `REINDEX` with `CONCURRENTLY`
- `VACUUM`
- `CREATE DATABASE` and `DROP DATABASE`
- `ALTER SYSTEM`

```sql fails
BEGIN;
VACUUM orders;
```

```sql setup
ROLLBACK;
```

## In a migration

Look in the manual of your tool for the setting that turns the transaction off for one migration. Then keep only
this one statement in the file. Nothing undoes the first half if the second fails.

Leaving out `CONCURRENTLY` also removes the error, but then nobody can write to the table while the index is built.
[We measured both](/answers/postgres/create-index). On an empty or a very small table it makes no difference, so there
the short form is fine.

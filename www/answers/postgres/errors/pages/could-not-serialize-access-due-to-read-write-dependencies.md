---
title: could not serialize access due to read/write dependencies among transactions
description: SERIALIZABLE transactions read what others changed at the same time. None did anything wrong, and running the one that was stopped again solves it.
message: could not serialize access due to read/write dependencies among transactions
kind: query
related: could-not-serialize-access-due-to-concurrent-update, deadlock-detected, current-transaction-is-aborted
---
**Transactions ran at the same time, and Postgres could not be sure that the result is the same as running them one after the other. So it stopped one of them.** Run that one
again, completely. `SERIALIZABLE` only works together with code that tries again.

The rule here is that one admin must always be left. Each session checks it, and each one is right for itself:

```sql setup
CREATE TABLE admins (name text PRIMARY KEY, active boolean);
INSERT INTO admins VALUES ('ada', true), ('grace', true);
```

```sql works
BEGIN ISOLATION LEVEL SERIALIZABLE;
SELECT count(*) FROM admins WHERE active;
```

```sql works b
BEGIN ISOLATION LEVEL SERIALIZABLE;
SELECT count(*) FROM admins WHERE active;
```

Both see two admins. So each one thinks that it can switch one off:

```sql works
UPDATE admins SET active = false WHERE name = 'ada';
```

```sql works b
UPDATE admins SET active = false WHERE name = 'grace';
```

They changed different rows, so nobody had to wait. The first commit goes through, and the second one does not:

```sql works
COMMIT;
```

```sql fails b
COMMIT;
```

With any lower level both would pass, and no admin would be left.

## The error can come at any time

Here it came at the `COMMIT`. It can also hit an update or a plain `SELECT`. So put the retry around the whole transaction, with the commit inside, and
do not use a result before the commit is through.

```sql works b
BEGIN ISOLATION LEVEL SERIALIZABLE;
SELECT count(*) FROM admins WHERE active;
ROLLBACK;
```

On the second try, the session sees one admin and stops by itself.

## If it happens too often

- Keep transactions short, and do not wait for a user or another service inside.
- Mark those that only read with `READ ONLY`.
- Make sure that queries find their rows through an index. A query that reads the whole table is in conflict with every write to
  it.

## A lock instead

If there is only this one rule, lock the rows that you count. Then the normal level is enough, and the second session waits:

```sql works
BEGIN;
SELECT name FROM admins WHERE active FOR UPDATE;
COMMIT;
```

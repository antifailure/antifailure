---
title: current transaction is aborted, commands ignored until end of transaction block
description: An earlier statement in the transaction failed, and this message hides it. How to find the real error and how to go on after an expected one.
message: current transaction is aborted, commands ignored until end of transaction block
kind: query
related: deadlock-detected, duplicate-key-value-violates-unique-constraint
---
**This is not the real error. An earlier statement in the same transaction failed, and Postgres ignores
everything until you roll back.** Look further up in your log for the first error and repair that one.

```sql setup
CREATE TABLE tags (name text PRIMARY KEY);
INSERT INTO tags VALUES ('urgent');
```

Here is the whole story in one place. The second line is the real mistake. The third has nothing wrong with it:

```sql fails
BEGIN;
INSERT INTO tags VALUES ('urgent');
SELECT count(*) FROM tags;
```

`ROLLBACK` ends it, and the connection can be used again:

```sql works
ROLLBACK;
SELECT count(*) FROM tags;
```

`COMMIT` also ends it, but look at the answer. Postgres says `ROLLBACK` and gives no error, so an app that only
checks for errors believes that its work was saved:

```sql setup
BEGIN;
```

```sql fails
INSERT INTO tags VALUES ('urgent');
SELECT 1;
```

```sql works
COMMIT;
```

## Where the first error went

- The code caught it and went on. Look for an empty `catch` or `except` around a query.
- A connection pool gave you a connection on which somebody else left a broken transaction. Roll back before a
  connection goes back to the pool.
- A test runs in one transaction, and an earlier step of it failed.

## If you expect the error

Set a savepoint before the statement that may fail. After the error, go back to it with `ROLLBACK TO SAVEPOINT`. Then you lose
only what came after it:

```sql works
BEGIN;
INSERT INTO tags VALUES ('later');
SAVEPOINT before_try;
```

```sql fails
INSERT INTO tags VALUES ('urgent');
SELECT count(*) FROM tags;
```

```sql works
ROLLBACK TO SAVEPOINT before_try;
INSERT INTO tags VALUES ('soon');
COMMIT;
SELECT name FROM tags ORDER BY name;
```

Both new rows are saved, and only the one that failed is missing.

For a value that may be there already, `ON CONFLICT DO NOTHING` is simpler. There is no error at all, and the transaction goes on:

```sql works
INSERT INTO tags VALUES ('urgent') ON CONFLICT (name) DO NOTHING;
```

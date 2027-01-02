---
title: could not serialize access due to concurrent update
description: Another transaction changed a row after your first read. Retry the whole transaction, or let one UPDATE do the work.
message: could not serialize access due to concurrent update | could not serialize access due to concurrent delete
kind: query
related: could-not-serialize-access-due-to-read-write-dependencies, deadlock-detected, current-transaction-is-aborted
---
**Another transaction changed the row after yours took its snapshot.** With `REPEATABLE READ`, the first query
or data change sets that snapshot, not `BEGIN` itself. Roll back and retry the whole transaction using fresh values.

```sql setup
CREATE TABLE accounts (id integer PRIMARY KEY, balance integer);
INSERT INTO accounts VALUES (1, 100), (2, 50);
```

```sql works
BEGIN ISOLATION LEVEL REPEATABLE READ;
SELECT balance FROM accounts WHERE id = 1;
```

Another session takes 30 away in the meantime:

```sql works b
UPDATE accounts SET balance = balance - 30 WHERE id = 1;
```

```sql fails
UPDATE accounts SET balance = 100 - 20 WHERE id = 1;
```

Without the error, the 30 would be lost, because the first session still believes in 100.

## Run it again from the start

A new try inside the same transaction does not help, since it would see the same old data. Begin a new one and read again:

```sql works
ROLLBACK;
BEGIN ISOLATION LEVEL REPEATABLE READ;
SELECT balance FROM accounts WHERE id = 1;
UPDATE accounts SET balance = 70 - 20 WHERE id = 1;
COMMIT;
```

In the app, catch SQLSTATE `40001`, wait a short moment and call the whole function again, three times or so. Whatever the function did outside
of the database, such as sending an email, would happen again too. Do that after the commit.

## Often you do not need this level

The default is `READ COMMITTED`. There, an update waits for the other session and then works with the newest value:

```sql works
UPDATE accounts SET balance = balance - 20 WHERE id = 1 RETURNING balance;
```

That is only safe because the sum is worked out in the statement. If your code reads the balance and sends back a finished number, use
`SELECT ... FOR UPDATE` when you read it.

## The row was deleted

```sql works
BEGIN ISOLATION LEVEL REPEATABLE READ;
SELECT count(*) FROM accounts;
```

```sql works b
DELETE FROM accounts WHERE id = 2;
```

```sql fails
UPDATE accounts SET balance = 0 WHERE id = 2;
```

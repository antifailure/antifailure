---
title: deadlock detected
description: Two transactions each waited for a row that the other one had locked, so Postgres stopped one of them. How to read the details, and how to prevent it.
message: deadlock detected
kind: query
related: canceling-statement-due-to-lock-timeout, current-transaction-is-aborted
---
**Two transactions waited for each other, and neither could go on. Postgres ended one of them so that the other
could finish.** Run the transaction that was ended again. To stop it from coming back, change rows in the same
order everywhere.

```sql setup
CREATE TABLE accounts (id integer PRIMARY KEY, balance integer NOT NULL);
INSERT INTO accounts VALUES (1, 100), (2, 100);
```

The first session moves money from account 1 to account 2. It has done half of it:

```sql works
BEGIN;
UPDATE accounts SET balance = balance - 10 WHERE id = 1;
```

A second session moves money the other way, so it starts with account 2:

```sql works b
BEGIN;
UPDATE accounts SET balance = balance - 5 WHERE id = 2;
```

Now the second session needs account 1, which the first one has locked. It waits, and nothing is wrong yet:

```sql fails b later
UPDATE accounts SET balance = balance + 5 WHERE id = 1;
```

A moment later the first session needs account 2. That closes the circle, and the second session gets the error above.
The first one can go on:

```sql works
UPDATE accounts SET balance = balance + 10 WHERE id = 2;
```

So the session that caused the circle is not always the one that is ended. Here it was the one that had waited
longer. Postgres looks for a circle when a session has waited for `deadlock_timeout`, which is one second by default,
and ends the session that finds it. Raising that value does not prevent anything. You only find out later.

## Read the details

`DETAIL` names the two processes and what each one waited for. `CONTEXT` names the table and the place of the row.
It does not show the statement of the other session to you. The server log does, so look there for the time of the
error.

## Try it again

The transaction that was ended is gone, with everything it had done. Close it, and start from the beginning:

```sql works b
ROLLBACK;
```

The other session keeps its work:

```sql works
COMMIT;
SELECT * FROM accounts ORDER BY id;
```

Your app should catch SQLSTATE `40P01` and run the whole transaction again, not only the last statement.

## Prevent it

Lock the rows in one order, for example the lowest `id` first, no matter which way the money goes:

```sql works
BEGIN;
SELECT id FROM accounts WHERE id IN (2, 1) ORDER BY id FOR UPDATE;
UPDATE accounts SET balance = balance + 10 WHERE id = 2;
UPDATE accounts SET balance = balance - 10 WHERE id = 1;
COMMIT;
```

Two sessions that both do this wait one after the other, and never for each other.

Updates of many rows in one statement can do the same to each other, because they do not promise an order. So can a
migration that changes two tables while the app uses them the other way round.

---
title: canceling statement due to user request
description: Somebody or something asked Postgres to stop the query. Often it was your own app, because its driver has a time limit. How to find out who.
message: canceling statement due to user request
kind: query
related: canceling-statement-due-to-statement-timeout, canceling-statement-due-to-lock-timeout, current-transaction-is-aborted
---
**The statement was stopped from outside. In most cases the "user" is your own app: its driver has a time limit and sent a request to
cancel.** It can also be a person who pressed Ctrl-C or used `pg_cancel_backend`.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, total integer);
INSERT INTO orders VALUES (1, 40);
```

A slow query runs in one session. `pg_sleep` stands for the slow part:

```sql fails later
SELECT total, pg_sleep(15) FROM orders;
```

Another session looks for it and stops it:

```sql works b
SELECT pg_cancel_backend(pid) FROM pg_stat_activity
WHERE state = 'active' AND query LIKE 'SELECT total, pg_sleep%';
```

The connection itself is fine, and the next query runs:

```sql works
SELECT total FROM orders;
```

## Who was it?

The message does not say, but the time does. Compare the start and the end of the query in your log. If it is always 30 seconds, no person
did it. Look for a limit of 30 seconds in the driver, the pool or the web framework.

This is not `statement_timeout`. That is a limit in the server and has a message of its own, although both have the same SQLSTATE
`57014`. So an app that only looks at the code cannot tell the two apart.

A web request that the visitor breaks off is another source. Many frameworks then cancel the query that was running for it. That is
good, and nothing needs to be repaired.

## Cancel or terminate

`pg_cancel_backend` stops the statement and keeps the connection. `pg_terminate_backend` ends the connection as well. Try the first one
before the second.

A session that is `idle in transaction` has no statement to cancel. For that one, only the second helps.

In a transaction, all that was done before is lost as with any other error:

```sql works
BEGIN;
INSERT INTO orders VALUES (2, 25);
ROLLBACK;
SELECT count(*) FROM orders;
```

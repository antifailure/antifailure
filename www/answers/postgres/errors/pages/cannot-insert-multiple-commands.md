---
title: cannot insert multiple commands into a prepared statement
description: The driver sent two statements in one call together with values. Postgres allows that only without values. How to split them, or make one of them.
message: cannot insert multiple commands into a prepared statement
kind: query
related: bind-message-supplies-parameters, there-is-no-parameter, syntax-error-at-or-near
---
**A call with parameters may contain one statement only, and yours has two or more with a `;` between them.** Send them one by
one in a transaction, or join them into one statement with `WITH`.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, status text);
CREATE TABLE log (order_id integer, message text);
INSERT INTO orders VALUES (1, 'open');
```

`\bind` makes `psql` send the values apart, like a driver. It is there since version 16. `\;` keeps both statements in one
call:

```sql fails from=16
UPDATE orders SET status = 'paid' WHERE id = $1 \; INSERT INTO log VALUES ($1, 'paid') \bind 1 \g
```

A `;` at the very end is not the problem. Only a second statement is.

## Two calls in one transaction

```sql works
BEGIN;
PREPARE pay AS UPDATE orders SET status = 'paid' WHERE id = $1;
EXECUTE pay (1);
PREPARE note AS INSERT INTO log VALUES ($1, 'paid');
EXECUTE note (1);
COMMIT;
```

In the app, both calls must use the same connection. With a pool, take one connection out and keep it until the `COMMIT`.

## One statement

A change inside `WITH` saves a trip to the server, and both parts happen or none:

```sql works
WITH paid AS (UPDATE orders SET status = 'done' WHERE id = 1 RETURNING id)
INSERT INTO log SELECT id, 'done' FROM paid;
SELECT * FROM log;
```

If no order has this `id`, nothing is written to the log either.

## Migrations

A file with many statements has no values, so it can go to the server in one piece. If you see the message there, the tool
prepares every call. Look for a setting for "simple" queries, or let the tool split the file.

Without values, Postgres runs all statements of one call in one transaction. If the third one fails, the first two are undone
as well.

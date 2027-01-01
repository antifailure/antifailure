---
title: cursor can only scan forward
description: FETCH PRIOR or LAST needs a cursor made with SCROLL. Why it works for some queries without it, what SCROLL costs, and what apps should do.
message: cursor can only scan forward
kind: query
related: limit-comma-syntax-is-not-supported, for-update-is-not-allowed-with, current-transaction-is-aborted
---
**This cursor cannot go back. Declare it with `SCROLL` if you need `FETCH PRIOR` or `FETCH LAST`, or want to return to the first row.**

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
CREATE TABLE orders (id integer PRIMARY KEY, user_id integer);
INSERT INTO users VALUES (1, 'Ada'), (2, 'Grace');
INSERT INTO orders SELECT n, n % 2 + 1 FROM generate_series(1, 6) n;
```

```sql fails
BEGIN;
DECLARE list NO SCROLL CURSOR FOR SELECT id, user_id FROM orders ORDER BY id;
FETCH 2 FROM list;
FETCH PRIOR FROM list;
```

```sql works
ROLLBACK;
BEGIN;
DECLARE list SCROLL CURSOR FOR SELECT id, user_id FROM orders ORDER BY id;
FETCH 2 FROM list;
FETCH PRIOR FROM list;
COMMIT;
```

## Without either word

Then it depends on the plan. Postgres allows going back if the plan can do it at no extra cost. A plain read of one table can, and a join cannot:

```sql works
BEGIN;
DECLARE simple CURSOR FOR SELECT id FROM orders;
FETCH 2 FROM simple;
FETCH PRIOR FROM simple;
COMMIT;
```

```sql fails
BEGIN;
DECLARE joined CURSOR FOR SELECT o.id, u.name FROM orders o JOIN users u ON u.id = o.user_id;
FETCH 2 FROM joined;
FETCH PRIOR FROM joined;
```

```sql works
ROLLBACK;
```

So code can work for a long time and fail when somebody adds a join. If you go back, always write `SCROLL`.

## What it costs

With `SCROLL`, Postgres keeps the rows that it has shown, if the plan cannot go back by itself. For a big result this takes memory and then disk. `FETCH LAST` has to read all rows
once.

## In an app

A cursor lives on one connection, and without `WITH HOLD` only until the end of the transaction. For the pages of a website that is not a good fit, because the next page may use another connection. Ask for the next rows by the
last `id` that you showed.

If your driver makes the cursor, look for an option such as `scrollable`. If you only read from the top to the end, you do not need it.

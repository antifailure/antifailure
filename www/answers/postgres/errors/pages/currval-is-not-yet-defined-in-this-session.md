---
title: currval of sequence "orders_id_seq" is not yet defined in this session
description: currval and lastval only know numbers from your own connection. Why this fails behind a connection pool, and why RETURNING is better.
message: currval of sequence "%s" is not yet defined in this session | lastval is not yet defined in this session
kind: query
related: setval-value-is-out-of-bounds, prepared-statement-already-exists-or-does-not-exist
---
**`currval` gives the last number that this connection took from the sequence, and this connection took none yet.** To get the
`id` of a row that you just added, use `INSERT ... RETURNING`. It needs no second query.

```sql setup
CREATE TABLE orders (id serial PRIMARY KEY, total integer);
```

Another connection adds a row:

```sql works b
INSERT INTO orders (total) VALUES (20);
```

```sql fails
SELECT currval('orders_id_seq');
```

`lastval()` is the same without the name of a sequence:

```sql fails
SELECT lastval();
```

## Use RETURNING

```sql works
INSERT INTO orders (total) VALUES (35) RETURNING id;
```

From now on `currval` works here as well, and it gives your number, not the newest one of all:

```sql works
SELECT currval('orders_id_seq');
```

## Why it worked before

Behind a connection pool, the insert and the `SELECT currval` may run on two different connections. With one user on your
machine you always get the same one, so it works. Under load it fails, or it gives you the number of an older row that this
connection added for somebody else. That second case is worse, because there is no error.

`RETURNING` has neither problem.

## You want to see where the sequence is

Read it like a table. This takes no number and works in every session:

```sql works
SELECT last_value, is_called FROM orders_id_seq;
```

Do not add 1 to it and use that as a new `id`. Two sessions would get the same one. If you need a number before you
insert, ask for it with `nextval('orders_id_seq')`, which never gives the same one twice.

---
title: more than one row returned by a subquery used as an expression
description: A subquery in brackets stands for one value, but it found several. Use IN, an aggregate or a missing condition, and be careful with LIMIT 1.
message: more than one row returned by a subquery used as an expression
kind: query
related: query-returned-more-than-one-row, division-by-zero
---
**A subquery in the place of a single value may return one row at most, and yours returned more.** Decide what you meant: any of them (`IN`), all of them
as a list, or one certain row. Often a condition that links the two tables is missing.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
CREATE TABLE orders (id integer PRIMARY KEY, user_id integer, total integer);
INSERT INTO users VALUES (1, 'Ada'), (2, 'Grace'), (3, 'Alan');
INSERT INTO orders VALUES (10, 1, 5), (11, 1, 9), (12, 2, 7);
```

```sql fails
SELECT name FROM users WHERE id = (SELECT user_id FROM orders);
```

```sql works
SELECT name FROM users WHERE id IN (SELECT user_id FROM orders) ORDER BY name;
```

## One value for each row

```sql fails
SELECT name, (SELECT total FROM orders WHERE user_id = users.id) AS total FROM users;
```

This worked until Ada placed her second order. That is typical: the query is wrong from the first day, and only the data brings it out. Say what you want
from several orders:

```sql works
SELECT name,
       (SELECT sum(total) FROM orders WHERE user_id = users.id) AS all_orders,
       (SELECT total FROM orders WHERE user_id = users.id ORDER BY id DESC LIMIT 1) AS last_order
FROM users ORDER BY id;
```

`LIMIT 1` without `ORDER BY` only hides the error. You get some row, and maybe another one tomorrow.

## In an UPDATE

A forgotten link between the tables is dangerous here. With one order in the table, this statement would write its total to every user:

```sql setup
ALTER TABLE users ADD COLUMN spent integer;
```

```sql fails
UPDATE users SET spent = (SELECT sum(total) FROM orders GROUP BY user_id);
```

```sql works
UPDATE users SET spent = (SELECT sum(total) FROM orders WHERE user_id = users.id);
SELECT name, spent FROM users ORDER BY id;
```

## If there should only be one

Then let the table promise it. With a `UNIQUE` constraint on `orders (user_id)`, the second order fails when it is saved, and not weeks later in a report.

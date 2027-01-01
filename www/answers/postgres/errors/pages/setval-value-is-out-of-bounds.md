---
title: setval: value 0 is out of bounds for sequence
description: You reset a sequence to 0 or to max(id) of an empty table. The third argument of setval says whether the number was used.
message: setval: value %s is out of bounds for sequence "%s" (%s..%s)
kind: data
related: duplicate-key-value-violates-unique-constraint, nextval-reached-maximum-value-of-sequence, currval-is-not-yet-defined-in-this-session
---
**A normal sequence starts at 1, so it cannot be set to 0.** To start again at 1, tell `setval` that 1 was not used yet, with
`false` as the third argument.

```sql setup
CREATE TABLE orders (id serial PRIMARY KEY, total integer);
```

Scripts that put sequences right after an import often do this. It works until one table is empty:

```sql fails
SELECT setval('orders_id_seq', coalesce((SELECT max(id) FROM orders), 0));
```

## The version that always works

Give it the next number and `false`:

```sql works
SELECT setval('orders_id_seq', coalesce((SELECT max(id) FROM orders), 0) + 1, false);
INSERT INTO orders (total) VALUES (20) RETURNING id;
```

`false` means that this number was not given out, so the next row gets exactly it. Without the third argument the next row
gets the number after it:

```sql works
SELECT setval('orders_id_seq', 10);
INSERT INTO orders (total) VALUES (35) RETURNING id;
```

## Without coalesce nothing happens

If you leave out `coalesce`, an empty table gives no number at all. There is no error then, and the sequence stays where it
was:

```sql works
TRUNCATE orders;
SELECT setval('orders_id_seq', (SELECT max(id) FROM orders));
SELECT last_value FROM orders_id_seq;
```

That may be what you want. If not, `TRUNCATE orders RESTART IDENTITY` empties the table and the numbering in one step.

## The number is too big

The other end has a limit too. For a `serial` column it is 2147483647:

```sql fails
SELECT setval('orders_id_seq', 3000000000);
```

If your rows have such numbers, the column is a `bigint` and the sequence was left behind as `integer`:

```sql works
ALTER SEQUENCE orders_id_seq AS bigint;
SELECT setval('orders_id_seq', 3000000000);
```

`setval` is not undone by a `ROLLBACK`. If a script stops in the middle, the sequences that it changed stay changed.

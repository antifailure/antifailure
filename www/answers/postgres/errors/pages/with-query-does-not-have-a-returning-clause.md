---
title: WITH query "added" does not have a RETURNING clause
description: You read from an INSERT, UPDATE or DELETE inside WITH, but it returns nothing. Add RETURNING. How to use new ids for a second insert.
message: WITH query "%s" does not have a RETURNING clause
kind: query
related: with-clause-containing-a-data-modifying-statement, relation-does-not-exist, inconsistent-types-deduced-for-parameter
---
**An `INSERT`, `UPDATE` or `DELETE` gives no rows back unless you ask for them. Add `RETURNING` with the columns that the next part needs.**

```sql setup
CREATE TABLE orders (id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, customer text);
CREATE TABLE items (order_id integer REFERENCES orders, product text);
```

An order and its items in one statement. The items need the new `id`:

```sql fails
WITH added AS (
  INSERT INTO orders (customer) VALUES ('Ada')
)
INSERT INTO items SELECT id, product FROM added, unnest('{Lamp,Chair}'::text[]) AS product;
```

```sql works
WITH added AS (
  INSERT INTO orders (customer) VALUES ('Ada') RETURNING id
)
INSERT INTO items SELECT id, product FROM added, unnest('{Lamp,Chair}'::text[]) AS product
RETURNING *;
```

The items point at an order that was made in the same statement. That is fine, because Postgres checks foreign keys at the end of the statement.

## Reading the table instead does not work

It seems that `FROM orders` would do as well. But the second part does not see what the first one has done:

```sql works
WITH added AS (
  INSERT INTO orders (customer) VALUES ('Grace')
)
SELECT count(*) AS graces FROM orders WHERE customer = 'Grace';
```

Zero, and yet the row is there afterwards. `RETURNING` is the only way to pass it on.

```sql works
SELECT * FROM orders ORDER BY id;
```

## No row when there was a conflict

With `ON CONFLICT DO NOTHING`, `RETURNING` gives back only the rows that were really added. If the row was there already, the next part gets
nothing, and it adds nothing either. There is no error, only missing data. To get the `id` in both cases, use `DO UPDATE` with a harmless change,
or look the row up in a second statement.

## Old and new values

After an `UPDATE`, `RETURNING` gives the new values. Since Postgres 18 you can write `old.customer` and `new.customer` to get both:

```sql works from=18
UPDATE orders SET customer = 'Ada L.' WHERE id = 1 RETURNING old.customer AS before, new.customer AS after;
```

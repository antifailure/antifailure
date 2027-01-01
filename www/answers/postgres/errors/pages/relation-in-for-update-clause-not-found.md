---
title: relation "orders" in FOR UPDATE clause not found in FROM clause
description: The table after FOR UPDATE OF must be written as in the query, so use its short name if it has one, and leave out the schema.
message: relation "%s" in %s clause not found in FROM clause | %s must specify unqualified relation names
kind: query
related: for-update-cannot-be-applied-to-the-nullable-side, for-update-is-not-allowed-with, invalid-reference-to-from-clause-entry
---
**After `FOR UPDATE OF`, write the name that the table has in this query. If you gave it a short name, only that one counts.** The schema does not
belong there either.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, customer_id integer, status text);
CREATE TABLE customers (id integer PRIMARY KEY, name text);
INSERT INTO customers VALUES (1, 'Ada');
INSERT INTO orders VALUES (10, 1, 'open');
```

```sql fails
SELECT o.id, c.name FROM orders o JOIN customers c ON c.id = o.customer_id FOR UPDATE OF orders;
```

```sql works
SELECT o.id, c.name FROM orders o JOIN customers c ON c.id = o.customer_id FOR UPDATE OF o;
```

## With a schema

Here a name with a dot is not possible, even if you use one in `FROM`:

```sql fails
SELECT orders.id FROM public.orders FOR UPDATE OF public.orders;
```

```sql works
SELECT orders.id FROM public.orders FOR UPDATE OF orders;
```

If two schemas each have a table with this name in the query, give them short names.

## The table is inside a subquery

From outside you can only name the subquery as a whole. That is allowed, and it passes the lock on to the tables in it:

```sql fails
SELECT * FROM (SELECT id FROM orders WHERE status = 'open') AS waiting FOR UPDATE OF orders;
```

```sql works
SELECT * FROM (SELECT id FROM orders WHERE status = 'open') AS waiting FOR UPDATE OF waiting;
```

It is clearer to put the `FOR UPDATE` inside the brackets, next to the table.

## Where the name comes from

In an ORM, the name after `OF` is often the name of the model or of the relation, and the library gives tables short names of its own, such as `t0`.
Print the SQL and take the name that stands behind the table there.

`FOR SHARE`, `FOR NO KEY UPDATE` and `FOR KEY SHARE` follow the same rule, and the message then has their name in it.

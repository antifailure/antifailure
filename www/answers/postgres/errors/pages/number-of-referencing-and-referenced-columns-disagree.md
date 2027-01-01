---
title: number of referencing and referenced columns for foreign key disagree
description: Your foreign key has one column and the other table has a primary key of two. Name both columns, or point at another unique column.
message: number of referencing and referenced columns for foreign key disagree
kind: migration
related: there-is-no-unique-constraint-matching-given-keys, column-referenced-in-foreign-key-constraint-does-not-exist
---
**Each column of the foreign key needs a partner in the other table, and one side has more of them.** Most often you wrote
`REFERENCES orders` without a column, and the primary key of `orders` has two.

```sql setup
CREATE TABLE orders (shop_id integer, number integer, total integer, PRIMARY KEY (shop_id, number));
INSERT INTO orders VALUES (1, 1, 20), (2, 1, 35);
```

```sql fails
CREATE TABLE payments (id integer PRIMARY KEY, order_number integer REFERENCES orders);
```

See what the primary key is made of:

```sql works
SELECT pg_get_constraintdef(oid) FROM pg_constraint
WHERE conrelid = 'orders'::regclass AND contype = 'p';
```

Two shops can both have an order with number 1. A payment with only the number would belong to both.

## Point at both columns

A foreign key over two columns cannot stand behind one column. Write it as a line of its own:

```sql works
CREATE TABLE payments (
  id           integer PRIMARY KEY,
  shop_id      integer NOT NULL,
  order_number integer NOT NULL,
  FOREIGN KEY (shop_id, order_number) REFERENCES orders (shop_id, number)
);
```

The order of the columns matters, not their names: the first goes with the first and the second with the second. Two
`integer` columns in the wrong order are accepted, and then the check looks for the wrong orders.

Write `NOT NULL` for both. If one of them is empty, Postgres does not check the pair at all.

## Or give the table a short key

If many tables point at `orders`, one column is easier to live with:

```sql works
ALTER TABLE orders ADD COLUMN id bigint GENERATED ALWAYS AS IDENTITY UNIQUE;
CREATE TABLE refunds (id integer PRIMARY KEY, order_id bigint REFERENCES orders (id));
```

This happens a lot when a table becomes partitioned or gets a column for the tenant. The primary key grows by a
column then, and each foreign key that pointed at the old one needs the new column too.

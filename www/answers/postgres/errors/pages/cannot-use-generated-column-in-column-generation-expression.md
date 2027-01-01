---
title: cannot use generated column "net" in column generation expression
description: One generated column cannot be built on another one. Repeat the expression, put it into a function, or use a view.
message: cannot use generated column "%s" in column generation expression
kind: migration
related: generation-expression-is-not-immutable, column-cannot-be-cast-automatically-to-type
---
**A generated column can only use ordinary columns, not another generated one.** Write the first expression out again inside
the second. If it is long, put it into a function that both use.

```sql setup
CREATE TABLE order_lines (
  id       integer PRIMARY KEY,
  price    integer,
  quantity integer,
  net      integer GENERATED ALWAYS AS (price * quantity) STORED
);
INSERT INTO order_lines (id, price, quantity) VALUES (1, 250, 4);
```

```sql fails
ALTER TABLE order_lines ADD COLUMN gross integer GENERATED ALWAYS AS (net * 119 / 100) STORED;
```

All generated columns of a row are computed at the same time, so there is no first and second.

## Write it out

```sql works
ALTER TABLE order_lines
  ADD COLUMN gross integer GENERATED ALWAYS AS (price * quantity * 119 / 100) STORED;
SELECT id, net, gross FROM order_lines;
```

## Share it through a function

The function has to be `IMMUTABLE`, and here it really is, because it only calculates with its arguments:

```sql works
CREATE FUNCTION net_of(price integer, quantity integer) RETURNS integer
  IMMUTABLE LANGUAGE sql AS 'SELECT price * quantity';
ALTER TABLE order_lines
  ADD COLUMN tax integer GENERATED ALWAYS AS (net_of(price, quantity) * 19 / 100) STORED;
SELECT id, net, tax, gross FROM order_lines;
```

If you change the function later, the values that are already stored stay as they were. Postgres does not notice. An update
computes them again only if it sets `price` or `quantity`, and `SET price = price` is enough for that.

## Or do not store it

A view can use the generated columns freely, and the tax rate can change without a rewrite of the table:

```sql works
CREATE VIEW order_lines_with_total AS
SELECT id, net, net + net * 19 / 100 AS total FROM order_lines;
SELECT * FROM order_lines_with_total;
```

From Postgres 18 on, a generated column can also be `VIRTUAL`, which is computed when you read it. The rule is the same for
those: they cannot use each other either.

```sql fails from=18
ALTER TABLE order_lines ADD COLUMN gross_v integer GENERATED ALWAYS AS (net * 119 / 100) VIRTUAL;
```

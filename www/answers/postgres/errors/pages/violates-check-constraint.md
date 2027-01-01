---
title: new row for relation "products" violates check constraint "price_positive"
description: A value breaks a rule of the table. How to read the rule, why null passes it, and why an upsert can fail although the result would be fine.
message: new row for relation "%s" violates check constraint "%s"
kind: data
related: check-constraint-is-violated-by-some-row, value-for-domain-violates-check-constraint, violates-not-null-constraint, violates-partition-constraint
---
**The table has a rule for its values, and this row breaks it. The message names the rule, but does not say what it wants.** Look the
rule up, then repair the value in your app.

```sql setup
CREATE TABLE products (
  id    integer PRIMARY KEY,
  stock integer CONSTRAINT stock_not_negative CHECK (stock >= 0),
  price integer CONSTRAINT price_positive CHECK (price > 0)
);
INSERT INTO products VALUES (1, 5, 250);
```

```sql fails
INSERT INTO products VALUES (2, 1, 0);
```

```sql works
SELECT conname, pg_get_constraintdef(oid) AS rule
FROM pg_constraint
WHERE conrelid = 'products'::regclass AND contype = 'c' ORDER BY conname;
```

`DETAIL` shows the row in the order of the columns. If a row breaks several rules, you only hear about one of them.

## An upsert checks the row that it does not insert

Two pieces were sold, and the app wants to take them off the stock. Five minus two is three, which is allowed. It still
fails:

```sql fails
INSERT INTO products (id, stock) VALUES (1, -2)
ON CONFLICT (id) DO UPDATE SET stock = products.stock + excluded.stock;
```

Postgres checks the rules for the new row before it looks for the old one, and -2 on its own is not allowed. Use an
`UPDATE` for changes:

```sql works
UPDATE products SET stock = stock - 2 WHERE id = 1 RETURNING stock;
```

This also is the right way to stop overselling. Two buyers at once cannot take the stock below zero, because the rule is
checked on the newest value.

## Null always passes

A check is only broken when its answer is false. For an empty price, the answer is unknown:

```sql works
INSERT INTO products VALUES (3, 1, NULL);
```

If there must be a price, add `NOT NULL`.

In an app, catch SQLSTATE `23514` and use the name of the constraint to choose the text for the user. That is a good reason to give
rules clear names.

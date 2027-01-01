---
title: multiple assignments to same column "stock"
description: An UPDATE sets the same column twice, and Postgres allows it once. How to join the two into one, also for two JSON keys in one column.
message: multiple assignments to same column "%s"
kind: query
related: column-specified-more-than-once, column-of-relation-does-not-exist, on-conflict-do-update-requires-inference-specification
---
**After `SET`, the same column is there twice. Postgres does not run the two one after the other, so it refuses.** Write
one expression that does both, or remove the one that code added on top.

```sql setup
CREATE TABLE products (id integer PRIMARY KEY, stock integer, updated_at date, details jsonb);
INSERT INTO products VALUES (1, 10, '2026-01-10', '{"color": "red", "size": "S"}');
```

```sql fails
UPDATE products SET stock = stock - 2, stock = stock + 5 WHERE id = 1;
```

```sql works
UPDATE products SET stock = stock - 2 + 5 WHERE id = 1 RETURNING stock;
```

All expressions after `SET` see the row as it was before the statement. The order in which you write them makes no
difference. MySQL goes from left to right, so an update that was moved from there may need another look, even if it
gives no error.

## Added twice by code

An app sends all fields of a form, and a layer below adds `updated_at` as well. If the form already has the field, it is
there twice:

```sql fails
UPDATE products SET updated_at = '2026-01-10', stock = 12, updated_at = '2026-02-11' WHERE id = 1;
```

Take the field out of the form data. The database should not decide which one wins.

## Two keys of one JSON column

Postgres 14 and later let you write to a key. Two keys in one statement are fine, although it is the same column:

```sql works
UPDATE products SET details['color'] = '"blue"', details['size'] = '"M"' WHERE id = 1 RETURNING details;
```

With `jsonb_set`, each call returns the whole value, so two of them collide:

```sql fails
UPDATE products SET
  details = jsonb_set(details, '{color}', '"green"'),
  details = jsonb_set(details, '{size}', '"L"')
WHERE id = 1;
```

Join the new keys into one step:

```sql works
UPDATE products SET details = details || '{"color": "green", "size": "L"}' WHERE id = 1 RETURNING details;
```

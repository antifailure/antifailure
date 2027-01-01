---
title: path element at position 1 is not an integer: "qty"
description: jsonb_set met a list where your path has a name. Lists are counted from 0. How to change one entry of a list when you do not know its number.
message: path element at position %d is not an integer: "%s" | cannot delete from object using integer index
kind: query
related: cannot-set-path-in-scalar, cannot-replace-existing-key, cannot-extract-elements-from-a-scalar
---
**At this place of the path the JSON has a list, and entries of a list have numbers and no names.** Put the number into
the path, starting with 0. The position in the message counts the parts of your path from 1.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, items jsonb);
INSERT INTO orders VALUES (1, '[{"sku": "pen", "qty": 1}, {"sku": "ink", "qty": 2}]');
```

```sql fails
UPDATE orders SET items = jsonb_set(items, '{qty}', '3') WHERE id = 1;
```

```sql works
SELECT jsonb_set(items, '{1,qty}', '3') FROM orders WHERE id = 1;
```

## When you do not know the number

Usually you know the `sku` and not the place. Build the list again and change the entry that fits:

```sql works
UPDATE orders
SET items = (
  SELECT jsonb_agg(CASE item ->> 'sku' WHEN 'ink' THEN jsonb_set(item, '{qty}', '3') ELSE item END ORDER BY place)
  FROM jsonb_array_elements(items) WITH ORDINALITY AS list (item, place)
)
WHERE id = 1
RETURNING items;
```

`WITH ORDINALITY` keeps the old order. For an empty list, `jsonb_agg` gives `null`, so leave such rows out with
`WHERE items <> '[]'`.

## The other way round

An object has names and no numbers. The minus sign with a number is refused there:

```sql fails
SELECT '{"pen": 1, "ink": 2}'::jsonb - 0;
```

```sql works
SELECT '{"pen": 1, "ink": 2}'::jsonb - 'pen' AS object, '["pen", "ink"]'::jsonb - 0 AS list;
```

If you often have to change single entries like this, the list wants to be a table of its own.

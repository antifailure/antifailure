---
title: cannot get array length of a scalar
description: jsonb_array_length works on JSON arrays only. A JSON null or an object in one row stops the query. How to count safely, also for objects.
message: cannot get array length of a scalar | cannot get array length of a non-array
kind: query
related: cannot-extract-elements-from-a-scalar, cannot-call-jsonb-each-on-a-non-object
---
**`jsonb_array_length` was called for a value that is not a JSON array. "Scalar" means a single value, and "non-array"
means an object.** Count only where the type is an array, and decide what the others are worth.

```sql setup
CREATE TABLE carts (id integer PRIMARY KEY, lines jsonb);
INSERT INTO carts VALUES (1, '["pen", "ink"]'), (2, '[]'), (3, 'null'), (4, '{"pen": 1, "ink": 3}');
```

```sql fails
SELECT id, jsonb_array_length(lines) FROM carts WHERE id = 3;
```

```sql fails
SELECT id, jsonb_array_length(lines) FROM carts WHERE id = 4;
```

## Count without a surprise

```sql works
SELECT id, CASE jsonb_typeof(lines)
             WHEN 'array' THEN jsonb_array_length(lines)
             WHEN 'object' THEN (SELECT count(*) FROM jsonb_object_keys(lines))
             ELSE 0
           END AS lines
FROM carts ORDER BY id;
```

There is no function that counts the names of an object, so the query above counts the keys.

## If you only want to know whether it is empty

Then you do not need a length at all. A comparison never fails, whatever is in the row:

```sql works
SELECT id FROM carts WHERE lines <> '[]' AND jsonb_typeof(lines) = 'array';
```

`WHERE jsonb_array_length(lines) > 0` is the version that works on your computer and stops in production, because one
old row there has another form.

## A Postgres array is something else

`cardinality` and `array_length` count a column such as `text[]`. They do not read JSON, and `jsonb_array_length` does not
read a `text[]`. For an empty array, `array_length` gives `null` and not zero:

```sql works
SELECT cardinality('{}'::text[]), array_length('{}'::text[], 1), jsonb_array_length('[]');
```

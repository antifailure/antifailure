---
title: cannot extract elements from a scalar
description: jsonb_array_elements got a single value or a JSON null instead of an array. How to skip those rows, and why a column with no value does not fail.
message: cannot extract elements from a scalar | cannot extract elements from an object | cannot call json_array_elements on a scalar | cannot call json_array_elements on a non-array
kind: query
related: cannot-get-array-length-of-a-scalar, cannot-call-jsonb-each-on-a-non-object, cannot-cast-jsonb-to-type, cannot-set-path-in-scalar
---
**`jsonb_array_elements` needs an array, and one row has something else, such as a word, a number or a JSON `null`.** Look
at the type with `jsonb_typeof`, and unpack only the rows that hold an array.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, items jsonb);
INSERT INTO orders VALUES (1, '["pen", "ink"]'), (2, NULL), (3, 'null');
```

```sql fails
SELECT id, item FROM orders, jsonb_array_elements(items) AS item;
```

## The two kinds of null

Order 2 has no value in the column. That is no problem, the row just adds nothing:

```sql works
SELECT id, item FROM orders, jsonb_array_elements(items) AS item WHERE id IN (1, 2);
```

Order 3 has a value, and the value is the JSON word `null`. The type shows the difference:

```sql works
SELECT id, items IS NULL AS no_value, jsonb_typeof(items) FROM orders ORDER BY id;
```

An app writes the second kind when it turns a missing list into JSON before it sends it.

## Unpack only arrays

Do not trust a `WHERE jsonb_typeof(items) = 'array'` alone. Postgres does not promise to filter
before it unpacks. A `CASE` inside the call
is safe:

```sql works
SELECT id, item
FROM orders, jsonb_array_elements(CASE jsonb_typeof(items) WHEN 'array' THEN items END) AS item;
```

## An object in place of the array

Then the list is often one level deeper:

```sql fails
SELECT jsonb_array_elements('{"items": ["pen", "ink"]}'::jsonb);
```

```sql works
SELECT jsonb_array_elements('{"items": ["pen", "ink"]}'::jsonb -> 'items') AS item;
```

## Keep it clean

```sql works
UPDATE orders SET items = NULL WHERE jsonb_typeof(items) = 'null';
ALTER TABLE orders ADD CHECK (jsonb_typeof(items) = 'array');
```

The function for the `json` type has its own words for the same thing:

```sql fails
SELECT json_array_elements('"pen"'::json);
```

---
title: cannot call jsonb_each on a non-object
description: jsonb_each, jsonb_object_keys and jsonb_to_record need a JSON object, but got a list or a single value. How to go one level down.
message: cannot call %s on a non-object | cannot call %s on an array | cannot call jsonb_object_keys on a scalar | cannot deconstruct an array as an object | cannot deconstruct a scalar
kind: query
related: cannot-extract-elements-from-a-scalar, cannot-get-array-length-of-a-scalar, cannot-set-path-in-scalar
---
**The function needs a JSON object with names and values, `{...}`, and got a list or a single value.** If it is a list,
unpack the list first and call the function for each entry.

```sql setup
CREATE TABLE imports (id integer PRIMARY KEY, body jsonb);
INSERT INTO imports VALUES
  (1, '{"name": "pen", "price": 2}'),
  (2, '[{"name": "ink", "price": 5}, {"name": "cap", "price": 1}]');
```

```sql fails
SELECT id, key, value FROM imports, jsonb_each(body);
```

An interface that sends one object when there is one result, and a list when there are more, leaves such a column
behind. To see which rows are different:

```sql works
SELECT jsonb_typeof(body) AS type, count(*) FROM imports GROUP BY 1 ORDER BY 1;
```

## Handle both forms

Make a list of the single ones, and then there is only one case left:

```sql works
SELECT id, entry ->> 'name' AS name
FROM imports,
     jsonb_array_elements(CASE jsonb_typeof(body) WHEN 'array' THEN body ELSE jsonb_build_array(body) END) AS entry
ORDER BY id;
```

## The same for keys and columns

```sql fails
SELECT jsonb_object_keys(body) FROM imports WHERE id = 2;
```

`jsonb_to_record` makes one row of an object. For a list there is `jsonb_to_recordset`, with `set` at the end. If you mix
them up, the message names an inner function that you never called:

```sql fails
SELECT r.* FROM imports, jsonb_to_record(body) AS r (name text, price integer) WHERE id = 2;
```

```sql works
SELECT r.* FROM imports, jsonb_to_recordset(body) AS r (name text, price integer) WHERE id = 2;
```

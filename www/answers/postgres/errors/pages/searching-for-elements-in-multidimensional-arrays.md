---
title: searching for elements in multidimensional arrays is not supported
description: array_position and array_remove only work on simple lists. How to search or clean an array of arrays with unnest and ANY.
message: searching for elements in multidimensional arrays is not supported | removing elements from multidimensional arrays is not supported
kind: query
related: malformed-array-literal, cannot-accumulate-arrays-of-different-dimensionality
---
**`array_position`, `array_positions` and `array_remove` need a simple list, and your array has rows and columns.** To know
if a value is in it, use `= ANY`, which looks into every corner. To know where it is, or to remove it, unpack the
array first.

```sql setup
CREATE TABLE boards (id integer PRIMARY KEY, cells text[]);
INSERT INTO boards VALUES (1, '{a,b,c}'), (2, '{{a,b},{c,d}}');
```

The type of the column does not help you. `text[]` allows both forms, and one row is enough to stop the query:

```sql fails
SELECT id, array_position(cells, 'c') FROM boards;
```

```sql fails
SELECT id, array_remove(cells, 'c') FROM boards;
```

## Is it in there

```sql works
SELECT id, 'c' = ANY (cells) AS has_c FROM boards ORDER BY id;
```

## Where is it

`generate_subscripts` gives the numbers of the rows and columns:

```sql works
SELECT x, y
FROM boards, generate_subscripts(cells, 1) AS x, generate_subscripts(cells, 2) AS y
WHERE id = 2 AND cells[x][y] = 'c';
```

## Keep the wrong form out

If the column should only hold simple lists, say so. First find the rows that are different:

```sql works
SELECT id, array_dims(cells) FROM boards WHERE array_ndims(cells) > 1;
```

```sql works
DELETE FROM boards WHERE id = 2;
ALTER TABLE boards ADD CHECK (array_ndims(cells) = 1);
INSERT INTO boards VALUES (3, '{}');
SELECT id, array_position(cells, 'c') FROM boards ORDER BY id;
```

An empty array has no dimension at all, so `array_ndims` gives `null` for it. A check only refuses
what is false, so the empty list of board 3 is still allowed.

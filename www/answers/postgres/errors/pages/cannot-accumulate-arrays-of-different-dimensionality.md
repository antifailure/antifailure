---
title: cannot accumulate arrays of different dimensionality
description: array_agg over an array column needs arrays of one size. To join the lists of many rows into one, unpack them first or use JSON.
message: cannot accumulate arrays of different dimensionality | cannot accumulate empty arrays | cannot accumulate null arrays
kind: query
related: malformed-array-literal, searching-for-elements-in-multidimensional-arrays, cannot-extract-elements-from-a-scalar
---
**When you pass arrays to `array_agg`, Postgres adds a dimension. The inputs must be nonempty arrays with matching dimensions
and bounds.** For one flat list of tags, use `unnest` first and collect the individual tags.

```sql setup
CREATE TABLE posts (id integer PRIMARY KEY, tags text[]);
INSERT INTO posts VALUES (1, '{news,urgent}'), (2, '{sport}'), (3, '{}'), (4, NULL);
```

```sql fails
SELECT array_agg(tags) FROM posts WHERE id IN (1, 2);
```

The query is fine as long as all arrays happen to have the same length. That is why it can run for months and then stop
on one new row. An empty or a missing array stops it too, with its own message:

```sql fails
SELECT array_agg(tags) FROM posts WHERE id = 3;
```

```sql fails
SELECT array_agg(tags) FROM posts WHERE id = 4;
```

## One flat list

```sql works
SELECT array_agg(DISTINCT tag ORDER BY tag) AS all_tags
FROM posts, unnest(tags) AS tag;
```

Rows without tags simply add nothing.

## One list for each row

If you need to keep them apart, use JSON. There, lists of different lengths can stand next to each other, and an empty
one is no problem:

```sql works
SELECT jsonb_agg(to_jsonb(tags) ORDER BY id) FROM posts;
```

## Test data hides it

Test rows often all have two tags, or one. Put a row without any and a row with more than the others into your test
data, and this error shows up before a customer finds it.

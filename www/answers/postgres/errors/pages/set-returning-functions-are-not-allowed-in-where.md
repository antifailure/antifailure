---
title: set-returning functions are not allowed in WHERE
description: unnest or generate_series gives many rows, and a condition needs one answer. Use ANY or EXISTS, or move the function to FROM. Also for CASE.
message: set-returning functions are not allowed in %s
kind: query
related: op-any-all-requires-array-on-right-side, aggregate-functions-are-not-allowed-in-where, column-definition-list-is-required
---
**A function such as `unnest` or `jsonb_array_elements` returns many rows, and here only one value fits.** To test whether a list
contains something, use `= ANY` or `EXISTS`. To work with each entry, put the function into `FROM`.

```sql setup
CREATE TABLE posts (id integer PRIMARY KEY, title text, tags text[], comments jsonb);
INSERT INTO posts VALUES
  (1, 'Hello', '{news,home}', '[{"by": "Ada", "stars": 5}, {"by": "Alan", "stars": 2}]'),
  (2, 'Again', '{home}', '[]'),
  (3, 'Empty', NULL, NULL);
```

```sql fails
SELECT title FROM posts WHERE unnest(tags) = 'news';
```

```sql works
SELECT title FROM posts WHERE 'news' = ANY (tags);
```

## A condition on the entries of a JSON list

```sql fails
SELECT title FROM posts WHERE (jsonb_array_elements(comments) ->> 'stars')::integer > 4;
```

```sql works
SELECT title FROM posts
WHERE EXISTS (
  SELECT 1 FROM jsonb_array_elements(comments) AS c WHERE (c ->> 'stars')::integer > 4
);
```

A post is in the result once, even if several comments fit. With the function in `FROM` of the outer query, it would be there once
for each of them.

## In CASE and coalesce

The wish is often "if there is no list, use an empty one":

```sql fails
SELECT title, CASE WHEN tags IS NULL THEN 'none' ELSE unnest(tags) END FROM posts;
```

A `CASE` gives one value for each row. A join that keeps posts without tags does the job:

```sql works
SELECT title, coalesce(tag, 'none') AS tag
FROM posts LEFT JOIN LATERAL unnest(tags) AS tag ON true
ORDER BY id, tag;
```

## Without LEFT JOIN, rows are lost

In the list after `SELECT`, the function is allowed. But a row with an empty list then disappears, and nothing tells you:

```sql works
SELECT title, unnest(tags) AS tag FROM posts ORDER BY id, tag;
```

The post "Empty" is gone. So prefer the join, where you can see what happens to such rows.

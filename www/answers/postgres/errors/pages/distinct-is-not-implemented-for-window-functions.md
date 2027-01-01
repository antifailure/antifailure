---
title: DISTINCT is not implemented for window functions
description: count(DISTINCT x) OVER (...) does not exist in Postgres. Two ways to get the number for each group, and one for a running count of new values.
message: DISTINCT is not implemented for window functions
kind: query
related: window-function-requires-an-over-clause, window-functions-are-not-allowed-in-where, in-an-aggregate-with-distinct-order-by
---
**Postgres cannot do `count(DISTINCT x) OVER (...)`. No version up to 19 can.** For a number per group, count in a subquery
and join it. For a running count, mark the first time that each value appears and count the marks.

```sql setup
CREATE TABLE visits (id integer PRIMARY KEY, page text, visitor text);
INSERT INTO visits VALUES (1, 'home', 'Ada'), (2, 'home', 'Ada'), (3, 'home', 'Grace'), (4, 'about', 'Ada');
```

```sql fails
SELECT id, page, count(DISTINCT visitor) OVER (PARTITION BY page) FROM visits;
```

## A number for each group

```sql works
SELECT v.id, v.page, c.visitors
FROM visits v
JOIN (SELECT page, count(DISTINCT visitor) AS visitors FROM visits GROUP BY page) AS c USING (page)
ORDER BY v.id;
```

If one row for each page is enough, you do not need a window at all. The subquery alone is the answer.

There is also a trick with `dense_rank`. The highest rank in a group is the number of different values:

```sql works
SELECT id, page, max(rank) OVER (PARTITION BY page) AS visitors
FROM (SELECT *, dense_rank() OVER (PARTITION BY page ORDER BY visitor) AS rank FROM visits) AS ranked
ORDER BY id;
```

It counts `NULL` as a value of its own, and `count(DISTINCT ...)` does not. Leave out empty visitors first if there are
any.

## A running count

How many different visitors had we seen after each visit?

```sql works
SELECT id, visitor, count(*) FILTER (WHERE first_time) OVER (ORDER BY id) AS visitors_so_far
FROM (SELECT *, row_number() OVER (PARTITION BY visitor ORDER BY id) = 1 AS first_time FROM visits) AS marked
ORDER BY id;
```

The counts are 1, 1, 2, 2. Ada’s visit to the about page adds nothing because this query counts visitors across all pages.
If visitors can be null, use `WHERE first_time AND visitor IS NOT NULL` inside `FILTER` to skip anonymous visits. This works from the first row on. It does not work
for "the last 7 days", because a visitor can be new again in each window. For that, use a subquery for each day.

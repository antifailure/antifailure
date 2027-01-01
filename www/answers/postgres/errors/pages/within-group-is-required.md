---
title: WITHIN GROUP is required for ordered-set aggregate percentile_cont
description: percentile_cont, percentile_disc and mode take the column after WITHIN GROUP, not in the brackets. How to write a median, also for each group.
message: WITHIN GROUP is required for ordered-set aggregate %s | function percentile_cont(numeric) does not exist
kind: query
related: window-function-requires-an-over-clause, function-does-not-exist, aggregate-functions-are-not-allowed-in-where
---
**`percentile_cont`, `percentile_disc` and `mode` need their values in order. So the column goes into `WITHIN GROUP (ORDER BY
...)`, and not into the first brackets.** Only the fraction stays there: 0.5 for the median.

```sql setup
CREATE TABLE requests (id integer PRIMARY KEY, path text, ms integer);
INSERT INTO requests VALUES (1, '/', 10), (2, '/', 12), (3, '/', 14), (4, '/', 900), (5, '/login', 30), (6, '/login', 50);
```

```sql fails
SELECT percentile_cont(0.5, ms) FROM requests;
```

```sql works
SELECT percentile_cont(0.5) WITHIN GROUP (ORDER BY ms) AS median, avg(ms)::integer AS average FROM requests;
```

One slow request moves the average a lot and the median hardly at all. That is the reason to use it.

If you leave the column out completely, the message is another one. It sounds as if the function were missing:

```sql fails
SELECT percentile_cont(0.5) FROM requests;
```

## The two kinds

`percentile_cont` may give a value between two rows. `percentile_disc` always gives a value that is in the table:

```sql works
SELECT percentile_cont(0.5) WITHIN GROUP (ORDER BY ms) AS between_rows,
       percentile_disc(0.5) WITHIN GROUP (ORDER BY ms) AS from_a_row
FROM requests WHERE path = '/login';
```

## Many at once, and for each group

```sql works
SELECT path, percentile_cont(ARRAY[0.5, 0.95]) WITHIN GROUP (ORDER BY ms) AS median_and_p95
FROM requests GROUP BY path ORDER BY path;
```

The array gives all of them in one column. Two calls with the same `ORDER BY` are not slower, because Postgres sorts the values once for both.

The most frequent value has its own function. It has nothing in the first brackets:

```sql works
SELECT mode() WITHIN GROUP (ORDER BY path) FROM requests;
```

These functions do not work with `OVER`. For a median next to each row, count it in a subquery with `GROUP BY` and join the
result.

---
title: RANGE with offset PRECEDING/FOLLOWING is not supported for column type date and offset type integer
description: A window over the last 7 days needs an interval and one column to sort by. What to write for dates, and how RANGE and ROWS differ when days are missing.
message: RANGE with offset PRECEDING/FOLLOWING is not supported for column type %s and offset type %s | RANGE with offset PRECEDING/FOLLOWING is not supported for column type %s | RANGE with offset PRECEDING/FOLLOWING requires exactly one ORDER BY column
kind: query
related: window-function-requires-an-over-clause, distinct-is-not-implemented-for-window-functions, operator-does-not-exist
---
**With `RANGE`, the number before `PRECEDING` is a distance in the sorted column, so it needs a type that fits. For a date, write `'6 days'` and not `6`.** There may be only
one column in `ORDER BY`.

```sql setup
CREATE TABLE sales (sold_on date, shop text, amount integer);
INSERT INTO sales VALUES ('2026-01-01', 'north', 10), ('2026-01-02', 'north', 20), ('2026-01-09', 'north', 40), ('2026-01-10', 'north', 5);
```

The sum of the last seven days, for each day:

```sql fails
SELECT sold_on, sum(amount) OVER (ORDER BY sold_on RANGE 6 PRECEDING) FROM sales;
```

```sql works
SELECT sold_on, sum(amount) OVER (ORDER BY sold_on RANGE '6 days' PRECEDING) AS week FROM sales ORDER BY sold_on;
```

Six days before and the day itself make seven.

## ROWS is not the same

`ROWS 6 PRECEDING` runs without an error, and that makes it a tempting wrong fix. It counts rows and not days:

```sql works
SELECT sold_on, sum(amount) OVER (ORDER BY sold_on ROWS 6 PRECEDING) AS seven_rows FROM sales ORDER BY sold_on;
```

On 9 January, this still adds the first two days, although they are more than a week ago. The two forms only agree when there is exactly one row for each day.

## More than one column

```sql fails
SELECT sold_on, sum(amount) OVER (ORDER BY shop, sold_on RANGE '6 days' PRECEDING) FROM sales;
```

A distance makes sense in one column only. If each shop should have its own sum, the shop belongs into `PARTITION BY`:

```sql works
SELECT shop, sold_on, sum(amount) OVER (PARTITION BY shop ORDER BY sold_on RANGE '6 days' PRECEDING) AS week
FROM sales ORDER BY shop, sold_on;
```

## A text has no distance

```sql fails
SELECT shop, count(*) OVER (ORDER BY shop RANGE 1 PRECEDING) FROM sales;
```

For such a column, use `ROWS`, or `GROUPS` if equal values should count as one step.

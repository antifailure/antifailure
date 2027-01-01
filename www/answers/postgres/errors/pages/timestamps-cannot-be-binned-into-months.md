---
title: timestamps cannot be binned into intervals containing months or years
description: date_bin needs steps of one fixed length, and months are not. Use date_trunc for a month, and a little arithmetic for two or six of them.
message: timestamps cannot be binned into intervals containing months or years | timestamps cannot be binned into infinite intervals
kind: query
related: unit-not-recognized-for-type, invalid-input-syntax-for-type-interval, step-size-cannot-equal-zero
---
**`date_bin` cuts time into pieces of the same length, and a month has 28 to 31 days.** Use `date_trunc` for months, quarters and
years. `date_bin` is for minutes, hours, days and weeks.

```sql setup
CREATE TABLE sales (at timestamp, total integer);
INSERT INTO sales VALUES ('2026-01-15 10:00', 5), ('2026-02-03 09:00', 7), ('2026-03-20 18:00', 2), ('2026-08-01 12:00', 4);
```

```sql fails
SELECT date_bin('1 month', at, '2026-01-01') AS month, sum(total) FROM sales GROUP BY 1 ORDER BY 1;
```

```sql works
SELECT date_trunc('month', at) AS month, sum(total) FROM sales GROUP BY 1 ORDER BY 1;
```

## Do not take 30 days for a month

It runs, and the borders move away from the calendar. The sale of February 3 lands in a period that starts on
January 31:

```sql works
SELECT at, date_bin('30 days', at, '2026-01-01') AS thirty_days, date_trunc('month', at) AS month FROM sales ORDER BY at;
```

## Two or six months

`date_trunc` knows the quarter. For half years, take the start of the year and add six months where needed:

```sql works
SELECT date_trunc('year', at) + CASE WHEN extract(month FROM at) > 6 THEN interval '6 months' ELSE '0' END AS half,
       sum(total)
FROM sales GROUP BY 1 ORDER BY 1;
```

## Months without a sale

Neither function invents rows. April has no sale, so it is missing above. Make the list of months first and join the sales
to it:

```sql works
SELECT month::date, coalesce(sum(total), 0) AS total
FROM generate_series(timestamp '2026-02-01', '2026-05-01', '1 month') AS month
LEFT JOIN sales ON date_trunc('month', at) = month
GROUP BY month ORDER BY month;
```

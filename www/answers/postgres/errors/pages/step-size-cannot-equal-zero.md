---
title: step size cannot equal zero
description: generate_series was asked to walk in steps of zero, which never ends. Where the zero comes from, and why a wrong sign gives an empty result.
message: step size cannot equal zero
kind: query
related: timestamps-cannot-be-binned-into-months, division-by-zero, for-loop-bound-cannot-be-null
---
**The third argument of `generate_series` is zero, so the series would never reach its end.** The zero is rarely written by hand. It
comes from a calculation or from a setting, so protect it there with `greatest` or a check.

For ten equal steps from 0 to 7, the step should be 0.7. Integer division drops the fraction and gives zero:

```sql fails
SELECT * FROM generate_series(0, 7, 7 / 10);
```

```sql works
SELECT * FROM generate_series(0, 7, greatest(7 / 10, 1)) AS point LIMIT 3;
```

The minimum step of 1 avoids the error but changes the spacing. Keep the decimal to get ten steps and 11 points, including both 0 and 7:

```sql works
SELECT count(*), max(point) FROM generate_series(0, 7, 7 / 10.0) AS point;
```

## Dates

The same happens with an interval, for example when both ends are the same day:

```sql fails
SELECT * FROM generate_series(
  timestamp '2026-03-01', timestamp '2026-03-01', (timestamp '2026-03-01' - timestamp '2026-03-01') / 10);
```

```sql works
SELECT * FROM generate_series(timestamp '2026-03-01', timestamp '2026-03-03', interval '1 day') AS day;
```

## The wrong direction does not fail

If you count down and forget the minus, you get no rows and no error:

```sql works
SELECT count(*) AS forgotten FROM generate_series(5, 1);
SELECT count(*) AS counted FROM generate_series(5, 1, -1);
```

A `null` as the step gives no rows as well:

```sql works
SELECT count(*) FROM generate_series(1, 5, NULL::integer);
```

So when a report is suddenly empty, look at the three arguments before you
look at the data.

---
title: date/time field value out of range: "31/12/2026"
description: The date does not exist, or day and month are the wrong way round for your server. Why 05/06 is worse than an error, and how to be safe.
message: date/time field value out of range: "%s" | date field value out of range: %d-%d-%d | time field value out of range: %s
kind: data
related: invalid-input-syntax-for-type-timestamp, invalid-value-for-date-format, timestamp-out-of-range
---
**Postgres could read the parts, but they do not make a date or a time. Either the day or the hour does not exist, or day
and month are in another order than your server expects.** Send dates as `2026-12-31`, which every setting reads in the same way.

```sql setup
SET datestyle = 'ISO, MDY';
CREATE TABLE invoices (id integer PRIMARY KEY, due date);
```

```sql fails
INSERT INTO invoices VALUES (1, '31/12/2026');
```

The setting `MDY` means month, day, year, so Postgres looked for month 31. The hint speaks of `DateStyle`, but read
on before you change it.

## The dates that do not fail

June 5 went in without an error, as May 6:

```sql works
INSERT INTO invoices VALUES (2, '05/06/2026') RETURNING to_char(due, 'DD Month YYYY') AS due;
```

So if one row of an import fails, the rows before it may already be wrong. Import again from the start, and say which
order the file has:

```sql works
INSERT INTO invoices VALUES
  (1, to_date('31/12/2026', 'DD/MM/YYYY')),
  (3, to_date('05/06/2026', 'DD/MM/YYYY'))
RETURNING *;
```

## Seconds since 1970

A long number in quotes gets the same message. Postgres looks for a year, a month and a day in it:

```sql fails
SELECT '1772375400'::timestamptz;
```

```sql works
SELECT to_timestamp(1772375400) AT TIME ZONE 'UTC' AS at;
```

## A day that does not exist

```sql fails
SELECT date '2026-02-29';
```

It often comes from code that adds one to the month or the year of a date. Let Postgres do that. It takes the last
day of a shorter month:

```sql works
SELECT (date '2024-02-29' + interval '1 year')::date AS next_year,
       (date '2026-01-31' + interval '1 month')::date AS next_month;
```

`make_date` has its own words for the same mistake:

```sql fails
SELECT make_date(2026, 2, 29);
```

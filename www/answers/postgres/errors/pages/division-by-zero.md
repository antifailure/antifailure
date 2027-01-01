---
title: division by zero
description: One row had a zero under the line, and the whole query stopped. Use NULLIF. Why WHERE and CASE do not always protect you.
message: division by zero
kind: query
related: cannot-take-logarithm-of-zero, integer-out-of-range, more-than-one-row-returned-by-a-subquery
---
**A number was divided by zero in at least one row, and that stops the whole query.** Write `a / NULLIF(b, 0)`. Then
the result for that row is empty, and all other rows are fine.

```sql setup
CREATE TABLE campaigns (name text, clicks integer, views integer);
INSERT INTO campaigns VALUES ('spring', 30, 1200), ('summer', 0, 0), ('autumn', 12, 400);
```

```sql fails
SELECT name, 100.0 * clicks / views AS percent FROM campaigns;
```

`NULLIF(views, 0)` gives `null` when `views` is zero, and dividing by `null` gives `null`:

```sql works
SELECT name, round(100.0 * clicks / NULLIF(views, 0), 1) AS percent FROM campaigns;
```

If you want to show a zero, put `coalesce(..., 0)` around it. But "no views" and "no clicks" are not the same, so an
empty value is often more honest.

## CASE is not a guard around an aggregate

This looks safe, since it only divides if no view count is zero:

```sql fails
SELECT CASE WHEN min(views) > 0 THEN sum(100 * clicks / views) END FROM campaigns;
```

Postgres works out `min` and `sum` for all rows first and looks at the `CASE` afterwards. Put the guard inside:

```sql works
SELECT sum(100 * clicks / NULLIF(views, 0)) FROM campaigns;
```

A condition in `WHERE` is no promise either. Postgres decides itself in which order it checks the conditions, so
`WHERE views > 0 AND clicks / views > 0.1` may divide first. `NULLIF` is safe wherever it stands.

## Not only for whole numbers

In many languages, a decimal number divided by zero gives infinity. In Postgres it is an error for every type, and for
the rest of a division as well:

```sql fails
SELECT 1::double precision / 0;
```

```sql fails
SELECT 10 % 0;
```

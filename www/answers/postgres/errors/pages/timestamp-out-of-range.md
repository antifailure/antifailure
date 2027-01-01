---
title: timestamp out of range
description: The moment lies after the year 294276 or before 4713 BC. Nearly always a number in microseconds or milliseconds was read as seconds.
message: timestamp out of range | timestamp out of range: "%s" | date out of range: "%s"
kind: data
related: date-time-field-value-out-of-range, integer-out-of-range, invalid-input-syntax-for-type-timestamp
---
**The date is so far away that Postgres cannot store it. Nobody means the year 294277, so look for a wrong unit.**
`to_timestamp` wants seconds. If you give it microseconds, you land here. Divide first.

```sql setup
SET timezone = 'UTC';
```

```sql fails
SELECT to_timestamp(1772375400000000);
```

```sql works
SELECT to_timestamp(1772375400000000 / 1000000.0);
```

## Milliseconds do not fail

This is the dangerous neighbour. Milliseconds are a thousand times too much as well, but the result still fits:

```sql works
SELECT to_timestamp(1772375400000);
```

If your table has dates with a five digit year, that is what happened. JavaScript counts in milliseconds, so divide
what comes from `Date.now()`:

```sql works
SELECT to_timestamp(1772375400000 / 1000.0);
```

## Protect the column

A rule catches such values on the day the bug is made, and not months later:

```sql works
CREATE TABLE visits (at timestamptz CHECK (at < '2100-01-01'));
INSERT INTO visits VALUES (to_timestamp(1772375400));
```

## Calculations

A big interval can also push a normal date over the end:

```sql fails
SELECT timestamp '2026-03-01' + interval '300000 years';
```

For "never ends", do not invent a far date. Postgres has a value for it, which is later than every other:

```sql works
SELECT 'infinity'::timestamptz > '9999-12-31' AS later;
```

Check that your driver can read `infinity` first, because many languages have no such date.

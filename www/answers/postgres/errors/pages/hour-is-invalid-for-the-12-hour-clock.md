---
title: hour "14" is invalid for the 12-hour clock
description: In to_timestamp, HH means 1 to 12. Use HH24 for 14:30. The same formats hide two more traps, MM for minutes and a T without quotes.
message: hour "%d" is invalid for the 12-hour clock | conflicting values for "%s" field in formatting string
kind: query
related: invalid-value-for-date-format, date-time-field-value-out-of-range, invalid-input-syntax-for-type-timestamp
---
**`HH` in a format means the 12-hour clock, and your time has an hour above 12.** Write `HH24`. The error is a lucky one,
because in the morning the same format gives the right answer and nobody notices.

```sql setup
SET timezone = 'UTC';
```

```sql fails
SELECT to_timestamp('2026-03-01 14:30', 'YYYY-MM-DD HH:MI');
```

```sql works
SELECT to_timestamp('2026-03-01 14:30', 'YYYY-MM-DD HH24:MI');
```

## The hour that is wrong without an error

Shortly after noon is worse. For the 12-hour clock, 12 means the start of the day, so a lunch becomes midnight:

```sql works
SELECT to_timestamp('2026-03-01 12:15', 'YYYY-MM-DD HH:MI') AS wrong,
       to_timestamp('2026-03-01 12:15', 'YYYY-MM-DD HH24:MI') AS right;
```

If your text does use the 12-hour clock, the format needs `AM` or `PM` as well:

```sql works
SELECT to_timestamp('03/01/2026 02:30 PM', 'MM/DD/YYYY HH:MI PM');
```

## MM is never minutes

Minutes are `MI`. With `MM` in both places, Postgres reads two different months:

```sql fails
SELECT to_timestamp('2026-03-01 14:30', 'YYYY-MM-DD HH24:MM');
```

Here too, the mistake is only found when the two numbers differ. `to_char` never complains at all. It prints the month
where you wanted the minutes:

```sql works
SELECT to_char(timestamp '2026-03-01 14:30', 'HH24:MM') AS wrong, to_char(timestamp '2026-03-01 14:30', 'HH24:MI') AS right;
```

## The T in the middle

`THH24` contains `TH`, which is a format of its own. Put the letter in quotes, or the time is lost:

```sql works
SELECT to_timestamp('2026-03-01T14:30', 'YYYY-MM-DDTHH24:MI') AS lost,
       to_timestamp('2026-03-01T14:30', 'YYYY-MM-DD"T"HH24:MI') AS kept;
```

For text in this ISO form you need no format. `'2026-03-01T14:30'::timestamp` reads it.

---
title: invalid value "N/A" for "YYYY"
description: to_date or to_timestamp found text that does not fit the format. How to read the message, and the empty string that becomes the year 1 before Christ.
message: invalid value "%s" for "%s" | source string too short for "%s" formatting field
kind: data
related: hour-is-invalid-for-the-12-hour-clock, date-time-field-value-out-of-range, invalid-input-syntax-for-type-timestamp
---
**At this place of the text, the format asks for one thing and the text has another.** The first quotes show what was found, and
the second ones show the part of the format. Fix the format, or take the bad rows out first.

```sql setup
CREATE TABLE imports (line integer, day text);
INSERT INTO imports VALUES (1, '01.03.2026'), (2, '2026-03-02'), (3, 'N/A'), (4, '');
```

```sql fails
SELECT to_date(day, 'YYYY-MM-DD') FROM imports WHERE line = 3;
```

## One column, two forms

Look at each form of the text and give it the format that belongs to it. What fits nowhere becomes `null`:

```sql works
SELECT line, CASE
    WHEN day ~ '^\d{2}\.\d{2}\.\d{4}$' THEN to_date(day, 'DD.MM.YYYY')
    WHEN day ~ '^\d{4}-\d{2}-\d{2}$' THEN to_date(day, 'YYYY-MM-DD')
  END AS day
FROM imports ORDER BY line;
```

## The empty string does not fail

`to_date` stops at the end of the text and is content. So an empty field becomes a day in the year 1 before Christ:

```sql works
SELECT to_date('', 'YYYY-MM-DD');
```

If you see such dates in a table, this is where they come from. `NULLIF(day, '')` prevents it.

## Digits that run into each other

Without a separator, each part needs all its digits:

```sql fails
SELECT to_date('20263', 'YYYYMMDD');
```

```sql works
SELECT to_date('20260301', 'YYYYMMDD') AS fixed_width, to_date('2026-3-1', 'YYYY-MM-DD') AS with_separator;
```

## Month names

`Mon` and `Month` only know English names. For others, put `TM` in front, as in `TMMonth`. Then the names come from
the setting `lc_time`, which the server has to support.

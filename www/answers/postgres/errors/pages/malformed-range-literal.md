---
title: malformed range literal: "2026-03-01 - 2026-03-05"
description: A range as text needs brackets and a comma. How to write it, what the kinds of brackets mean, and why the function is the safer way.
message: malformed range literal: "%s" | malformed multirange literal: "%s"
kind: query
related: range-lower-bound-must-be-less-than-or-equal, malformed-array-literal, date-time-field-value-out-of-range
---
**A range as text has a bracket at each end and a comma in the middle, as in `[2026-03-01,2026-03-05)`.** Better, do not write it as
text at all. `daterange(start, end)` takes the two values, and you cannot forget a sign.

```sql setup
CREATE TABLE prices (id integer PRIMARY KEY, valid daterange);
```

```sql fails
INSERT INTO prices VALUES (1, '2026-03-01 - 2026-03-05');
```

`DETAIL` says what was missing. Here is the same with a forgotten last bracket:

```sql fails
INSERT INTO prices VALUES (1, '[2026-03-01,2026-03-05');
```

```sql works
INSERT INTO prices VALUES
  (1, '[2026-03-01,2026-03-05)'),
  (2, daterange('2026-03-01', '2026-03-05', '[]')),
  (3, daterange('2026-03-01', NULL))
RETURNING *;
```

## The brackets have a meaning

A square one includes the value, and a round one leaves it out. So the first price ends on March 4, and the second one is
good on March 5 as well. The third has no end.

## Searching with a single date

This is another way to get the error. The operator `@>` can compare a range with a range or with a date, and for plain text
Postgres guesses the range:

```sql fails
SELECT id FROM prices WHERE valid @> '2026-03-05';
```

Say that it is a date:

```sql works
SELECT id FROM prices WHERE valid @> '2026-03-05'::date ORDER BY id;
```

With a driver that sends parameters without a type, write `$1::date` in the query.

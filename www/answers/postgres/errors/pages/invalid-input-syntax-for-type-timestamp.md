---
title: invalid input syntax for type timestamp: "Invalid Date"
description: Postgres could not read the text as a date or time. Often it is empty or comes from a JavaScript date that failed. What to send instead.
message: invalid input syntax for type timestamp: "%s" | invalid input syntax for type timestamp with time zone: "%s" | invalid input syntax for type date: "%s" | invalid input syntax for type time: "%s"
kind: data
related: date-time-field-value-out-of-range, time-zone-not-recognized, invalid-input-syntax-for-type-interval
---
**The text does not look like a date or a time to Postgres.** The value is in quotes at the end of the message. Send
dates as `2026-03-01` and times as `2026-03-01T14:30:00Z`, and send `null` when there is none.

```sql setup
SET timezone = 'UTC';
CREATE TABLE orders (id integer PRIMARY KEY, shipped_at timestamptz, due date);
```

`Invalid Date` is what JavaScript writes when it could not read a date itself. So the real mistake came earlier:

```sql fails
INSERT INTO orders VALUES (1, 'Invalid Date', NULL);
```

An empty field of a form is the other usual case:

```sql fails
INSERT INTO orders VALUES (1, NULL, '');
```

```sql works
INSERT INTO orders VALUES (1, '2026-03-01T14:30:00Z', NULLIF('', '')::date);
SELECT * FROM orders;
```

## The long form of JavaScript

A `Date` that becomes text by accident has the name of the time zone in brackets, and Postgres cannot read that:

```sql fails
SELECT 'Sun Mar 01 2026 14:30:00 GMT+0100 (Central European Standard Time)'::timestamptz;
```

Use `date.toISOString()` in your code. Do not cut the brackets off and keep the rest. Then there is no error, and the time is wrong by days, because Postgres
reads `GMT+0100` as a zone that is 100 hours away:

```sql works
SELECT 'Sun Mar 01 2026 14:30:00 GMT+0100'::timestamptz AS wrong, '2026-03-01T13:30:00Z'::timestamptz AS meant;
```

## Seconds since 1970

Those are a number and not a timestamp. Use `to_timestamp`, which takes seconds and not milliseconds:

```sql works
SELECT to_timestamp(1772375400) AS seconds, to_timestamp(1772375400000 / 1000.0) AS milliseconds;
```

## Dates in another form

If you cannot change the sender, say which form it uses:

```sql works
SELECT to_timestamp('01 Mar 2026, 14h30', 'DD Mon YYYY, HH24hMI') AS shipped_at;
```

If the parts are readable but in an order that makes no date, such as `31/12/2026`, the message is another one:
`date/time field value out of range`.

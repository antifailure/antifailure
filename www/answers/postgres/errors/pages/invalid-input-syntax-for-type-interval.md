---
title: invalid input syntax for type interval: ":days days"
description: Postgres could not read a length of time. If the message shows a placeholder, it stands inside the quotes. How to pass the number correctly.
message: invalid input syntax for type interval: "%s" | interval field value out of range: "%s"
kind: query
related: invalid-input-syntax-for-type-timestamp, timestamps-cannot-be-binned-into-months, unit-not-recognized-for-type
---
**Postgres cannot read the text as a length of time. If you see a placeholder such as `:days` or `?` in the message, it
stands inside quotes, so nothing replaced it.** Take the number out of the quotes and multiply it with
`interval '1 day'`.

```sql fails
SELECT date '2026-03-01' - interval ':days days';
```

Inside quotes, a placeholder is only text. Both of these take a real number:

```sql works
PREPARE since (integer) AS
  SELECT timestamp '2026-03-01' - $1 * interval '1 day' AS a,
         timestamp '2026-03-01' - make_interval(days => $1) AS b;
EXECUTE since(7);
```

Do not paste the number into the text of the query instead. If it comes from a user, that opens the door to SQL
injection.

## The placeholder that does not fail

With `$1` it is worse, because there is no error. Postgres skips the dollar sign and reads what is left. So the first
parameter always means one day, whatever number you send, and the second means two:

```sql works
SELECT interval '$1 days' AS first, interval '$2 days' AS second;
```

Search your code for `interval '$`. A report about the last 30 days may show only one.

## A unit that Postgres does not know

```sql fails
SELECT interval '3 workdays';
```

Short forms work, but look closely at `m`. It means minutes, and a number without a unit means seconds:

```sql works
SELECT interval '5 m' AS m, interval '5 mon' AS mon, interval '90' AS plain, interval '1.5 h' AS h;
```

So `10` from a settings page can mean ten seconds, where you thought of ten days. Always write the unit.

## Too much for one field

```sql fails
SELECT interval '3000000000 days';
```

An interval keeps months, days and the time apart, and the days have to fit into an integer.

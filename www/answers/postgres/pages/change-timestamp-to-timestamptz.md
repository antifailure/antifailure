---
title: Change timestamp to timestamptz in Postgres without a rewrite
description: For timestamps recorded in UTC, a UTC session can avoid a rewrite. Compare the same change in Berlin and check the result against a known order.
change: Change timestamp to timestamptz
compare: timestamptz-utc, timestamptz-local
related: change-integer-to-bigint, change-varchar-length, add-column-with-default
---
**Use the UTC shortcut only if the old timestamps already mean UTC.** Both paths lock the table. With the session
in UTC, 10 million rows took {{took timestamptz-utc}}. The same statement with the session in
`Europe/Berlin` took {{took timestamptz-local}}, and nobody could read the table in that time.

{{chart timestamptz-utc timestamptz-using timestamptz-local}}

## What we measured

{{measured timestamptz-utc timestamptz-using timestamptz-local timestamptz-indexed}}

## The fast way

If your old values are in UTC, set the session to UTC and change the type, with no `USING`:

{{sql timestamptz-utc}}

{{lock timestamptz-utc}} It is held for a moment only.

A `timestamptz` does not store a time zone. It stores the moment in UTC, in the same 8 bytes as a
`timestamp`. In a UTC session both mean the same, so Postgres changes the catalog and leaves the rows
alone. It has done so since version 12.

## USING makes it slow

Many guides tell you to write `USING created_at AT TIME ZONE 'UTC'`:

{{sql timestamptz-using}}

The result is right, but Postgres does not see that nothing changes. It wrote the whole table again, on
every version that we tried. It took {{took timestamptz-using}}, also with the session in UTC.

## If your values are not in UTC

Then the values really have to change, and no setting avoids that. Name the zone that they were written
in:

```sql
ALTER TABLE orders ALTER COLUMN created_at TYPE timestamptz
  USING created_at AT TIME ZONE 'Europe/Berlin';
```

On a big table do it in steps: add a second column, fill it in batches, and swap the names, as in
[Change integer to bigint](/answers/postgres/change-integer-to-bigint). Times in the hour that is repeated
when summer time ends cannot be told apart. Postgres takes the later one.

## An index is built again

The table is left alone in a UTC session, but an index on the column is not. With one index the change
took {{took timestamptz-indexed}}, and reads waited for it. If that is too long and the index does not
enforce a rule, consider dropping it first and [building it again](/answers/postgres/create-index) with `CONCURRENTLY`.
Queries that used the index may be slower until it is back.

## Check what your migration tool does

A driver or a server can set the zone of the session, so do not trust that it is UTC. Ask in the
migration itself:

```sql
SHOW timezone;
```

## Did the order time move?

Pick an order whose time you can verify from a receipt. Suppose order 1 was placed at 00:00:05 UTC
on January 1, 2024. After the conversion, compare the actual instant, not the time your session displays:

```sql
SELECT created_at =
       timestamptz
       '2024-01-01 00:00:05+00'
       AS matches_receipt
FROM orders
WHERE id = 1;
```

Expect `true` even in a Berlin session. If it is `false`, check the original time zone before
converting other tables. For a region with daylight saving, check a winter and a summer receipt.

## Find out before you merge

Your laptop, your build server and your production server can each have another time zone. So this
migration can be instant in a test and slow on the day. Antifailure runs it on a masked copy of your data
and reports [a table that was written again](/docs/concepts/insights).

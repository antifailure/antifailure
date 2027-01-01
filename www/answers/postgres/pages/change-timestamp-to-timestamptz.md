---
title: Change timestamp to timestamptz in Postgres without a rewrite
description: With the session in UTC the change is instant. In any other time zone, or with USING AT TIME ZONE, Postgres rewrites the table. Measured on Postgres 15 to 19.
change: Change timestamp to timestamptz
compare: timestamptz-utc, timestamptz-local
related: change-integer-to-bigint, change-varchar-length, add-column-with-default
---
**The time zone of your session decides whether this takes a moment or locks the table.** With the session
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
took {{took timestamptz-indexed}}, and reads waited for it. If that is too long, drop the index first
and [build it again](/answers/postgres/create-index) with `CONCURRENTLY`. Your queries are slower until it is
back.

## Check what your migration tool does

A driver or a server can set the zone of the session, so do not trust that it is UTC. Ask in the
migration itself:

```sql
SHOW timezone;
```

And look at a few values before and after. If they moved by an hour or two, the session was in the wrong
zone:

```sql
SELECT id, created_at, created_at AT TIME ZONE 'UTC' AS in_utc FROM orders ORDER BY id DESC LIMIT 5;
```

## Find out before you merge

Your laptop, your build server and your production server can each have another time zone. So this
migration can be instant in a test and slow on the day. Antifailure runs it on a masked copy of your data
and reports [a table that was written again](/docs/concepts/insights).

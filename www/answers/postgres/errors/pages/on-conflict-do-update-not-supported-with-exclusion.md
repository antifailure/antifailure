---
title: ON CONFLICT DO UPDATE not supported with exclusion constraints
description: With a rule against overlapping times, one new row can collide with several old ones, so Postgres cannot choose which to update. What works instead.
message: ON CONFLICT DO UPDATE not supported with exclusion constraints
kind: query
related: on-conflict-do-update-requires-inference-specification, no-unique-constraint-matching-on-conflict
---
**An exclusion constraint can be hit by several rows at once, so there is no single old row for `DO UPDATE` to change.** `DO
NOTHING` is allowed. To replace the old rows, delete them first in the same transaction.

```sql setup
CREATE TABLE bookings (
  id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
  guest text,
  days daterange,
  CONSTRAINT no_overlap EXCLUDE USING gist (days WITH &&)
);
INSERT INTO bookings (guest, days) VALUES ('Ada', '[2026-01-01,2026-01-05)'), ('Grace', '[2026-01-05,2026-01-10)');
```

Alan wants the days from 3 to 7. That collides with both:

```sql fails
INSERT INTO bookings (guest, days) VALUES ('Alan', '[2026-01-03,2026-01-07)')
ON CONFLICT ON CONSTRAINT no_overlap DO UPDATE SET guest = excluded.guest;
```

Should Ada's row become Alan's, or Grace's, or both? Postgres does not decide this for you.

## Skip the new one

```sql works
INSERT INTO bookings (guest, days) VALUES ('Alan', '[2026-01-03,2026-01-07)')
ON CONFLICT ON CONSTRAINT no_overlap DO NOTHING RETURNING id;
```

No `id` came back, so the app knows that the days were taken. This is the right answer for most bookings.

## Replace the old ones

```sql works
BEGIN;
DELETE FROM bookings WHERE days && '[2026-01-03,2026-01-07)';
INSERT INTO bookings (guest, days) VALUES ('Alan', '[2026-01-03,2026-01-07)');
COMMIT;
SELECT guest, days FROM bookings;
```

If somebody else books at the same moment, the insert can still fail with an error about the exclusion constraint. That is good,
because the rule holds. Run the transaction again.

Do not put both into one statement with `WITH`. It is not promised which of the two comes first. When we tried it, the insert ran
first and failed, because the old rows were still there.

## In Postgres 18

A primary key can have a time range with `WITHOUT OVERLAPS`. It is an exclusion constraint inside, so the same limit counts for it.

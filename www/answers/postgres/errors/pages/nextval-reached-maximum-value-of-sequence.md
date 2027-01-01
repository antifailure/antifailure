---
title: nextval: reached maximum value of sequence
description: The sequence has no number left, usually 2147483647 for a serial column. Why CYCLE is the wrong way out, and what to change instead.
message: nextval: reached maximum value of sequence "%s" (%s)
kind: data
related: setval-value-is-out-of-bounds, duplicate-key-value-violates-unique-constraint
---
**The sequence gave out its last number, so no new row gets an `id`. For a `serial` column that is 2147483647.** Make the
sequence and the column `bigint`. Changing only the sequence is not enough.

```sql setup
CREATE TABLE events (id serial PRIMARY KEY, name text);
INSERT INTO events (id, name) VALUES (2147483647, 'last one');
SELECT setval('events_id_seq', 2147483647);
```

```sql fails
INSERT INTO events (name) VALUES ('one more');
```

## Repair it

```sql works
ALTER TABLE events ALTER COLUMN id TYPE bigint;
ALTER SEQUENCE events_id_seq AS bigint;
INSERT INTO events (name) VALUES ('one more') RETURNING id;
```

`AS bigint` also moves the maximum, because it was the maximum of the old type. The change of the column writes the whole
table again, and a table with two billion numbers is seldom small.
[Change integer to bigint](/answers/postgres/change-integer-to-bigint) measures that and shows a way without the long wait.

## While you prepare that

An `integer` can also be negative, and that half is unused. This gives you time, if nothing in your app expects positive or
growing numbers:

```sql setup
CREATE TABLE clicks (id serial PRIMARY KEY);
SELECT setval('clicks_id_seq', 2147483647);
```

```sql works
ALTER SEQUENCE clicks_id_seq MINVALUE -2147483648 RESTART WITH -2147483648;
INSERT INTO clicks DEFAULT VALUES RETURNING id;
```

Sorting by `id` then no longer sorts by age. The columns of other tables that point at this one are `integer` too, and
they need the same change to `bigint`.

## Do not use CYCLE

`CYCLE` makes the sequence start again from the beginning. The old rows still have those numbers, so the next insert fails with a
duplicate key.

## See it coming

```sql works
SELECT sequencename, data_type, last_value,
       round(100.0 * last_value / max_value, 1) AS percent_used
FROM pg_sequences ORDER BY percent_used DESC NULLS LAST;
```

`events` is safe now. `clicks` is below zero, because it counts up from the lowest number. Look at anything above 70.

Numbers are also used up by inserts that fail and by `ON CONFLICT`, so the sequence can be far ahead of the number of rows.

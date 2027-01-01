---
title: conflicting key value violates exclusion constraint "no_double_booking"
description: The new row overlaps with an old one, for example two bookings of one room. How to find the other row and what to do about old overlaps.
message: conflicting key value violates exclusion constraint "%s" | could not create exclusion constraint "%s"
kind: data
related: duplicate-key-value-violates-unique-constraint, range-lower-bound-must-be-less-than-or-equal, on-conflict-does-not-support-deferrable-constraints
---
**An old row already covers part of the same time, place or range. `DETAIL` shows both, first the new one and then the old one.** Choose
another range, or remove the old row first.

```sql setup
CREATE EXTENSION btree_gist;
CREATE TABLE bookings (
  id integer PRIMARY KEY, room integer, during tsrange,
  CONSTRAINT no_double_booking EXCLUDE USING gist (room WITH =, during WITH &&)
);
INSERT INTO bookings VALUES (1, 101, '[2026-03-01 10:00, 2026-03-01 12:00)');
```

```sql fails
INSERT INTO bookings VALUES (2, 101, '[2026-03-01 11:00, 2026-03-01 13:00)');
```

## One after the other is fine

It depends on the bracket at the end. With a round one, 12:00 is free again. With a square one, two bookings that only touch
are in conflict:

```sql fails
INSERT INTO bookings VALUES (2, 101, '[2026-03-01 09:00, 2026-03-01 10:00]');
```

```sql works
INSERT INTO bookings VALUES (2, 101, '[2026-03-01 09:00, 2026-03-01 10:00)');
```

## In an app

Do not look first and insert afterwards. Two people can look at the same moment. Try the insert, and tell the second one that the
room is taken:

```sql works
INSERT INTO bookings VALUES (3, 101, '[2026-03-01 11:00, 2026-03-01 13:00)') ON CONFLICT DO NOTHING;
SELECT id, during FROM bookings WHERE room = 101 AND during && '[2026-03-01 11:00, 2026-03-01 13:00)';
```

`ON CONFLICT DO UPDATE` does not work with this kind of rule, because one new row can be in conflict with several old ones.

## Adding the rule to an old table

If there are overlaps already, you get the second message:

```sql fails
CREATE TABLE old_bookings (id integer, room integer, during tsrange);
INSERT INTO old_bookings VALUES (1, 7, '[2026-03-01, 2026-03-03)'), (2, 7, '[2026-03-02, 2026-03-04)');
ALTER TABLE old_bookings ADD CONSTRAINT no_overlap EXCLUDE USING gist (room WITH =, during WITH &&);
```

```sql works
SELECT a.id AS first, b.id AS second, a.during * b.during AS overlap
FROM old_bookings a JOIN old_bookings b ON a.room = b.room AND a.during && b.during AND a.id < b.id;
```

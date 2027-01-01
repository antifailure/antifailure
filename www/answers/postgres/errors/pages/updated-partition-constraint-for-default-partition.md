---
title: updated partition constraint for default partition "orders_rest" would be violated by some row
description: The default partition holds rows that belong in the partition you want to add. How to move them out without losing any.
message: updated partition constraint for default partition "%s" would be violated by some row
kind: migration
related: partition-constraint-is-violated-by-some-row, partition-would-overlap-partition
---
**Rows for the new partition arrived before it existed, and they are in the default partition now.** Postgres does not move them for you. Take them
out, make the partition and put them back, all in one transaction.

```sql setup
CREATE TABLE orders (id integer, placed_on date) PARTITION BY RANGE (placed_on);
CREATE TABLE orders_2026_01 PARTITION OF orders FOR VALUES FROM ('2026-01-01') TO ('2026-02-01');
CREATE TABLE orders_rest PARTITION OF orders DEFAULT;
INSERT INTO orders VALUES (1, '2026-01-10'), (2, '2026-02-03'), (3, '2026-02-04'), (4, '2027-01-01');
```

The job that should have made the partition for February did not run, and nobody noticed. The default partition hid it:

```sql fails
CREATE TABLE orders_2026_02 PARTITION OF orders FOR VALUES FROM ('2026-02-01') TO ('2026-03-01');
```

## See what is in there

```sql works
SELECT date_trunc('month', placed_on)::date AS month, count(*)
FROM orders_rest GROUP BY month ORDER BY month;
```

## Move the rows

```sql works
BEGIN;
CREATE TABLE orders_2026_02 (LIKE orders INCLUDING ALL);
WITH moved AS (
  DELETE FROM orders_rest
  WHERE placed_on >= '2026-02-01' AND placed_on < '2026-03-01'
  RETURNING *
)
INSERT INTO orders_2026_02 SELECT * FROM moved;
ALTER TABLE orders ATTACH PARTITION orders_2026_02 FOR VALUES FROM ('2026-02-01') TO ('2026-03-01');
COMMIT;
SELECT tableoid::regclass AS partition, id, placed_on FROM orders ORDER BY id;
```

If the app writes a new row for February between the `DELETE` and the `ATTACH`, it lands in the default partition again, and the
`ATTACH` stops. Then nothing is lost, because the transaction is undone. Run it again, or lock the default partition at the start with
`LOCK TABLE orders_rest`.

## The next time

Every time you add a partition, Postgres locks the default partition and reads it, to make sure that it holds none of the new rows. If it is
big, that takes long, and nobody can read or write it until then. So it should be empty:

```sql works
SELECT count(*) FROM orders_rest;
```

Watch that number. More than zero means that a partition is missing. Some teams have no default partition at all. Then a missing partition gives an
error at once, which is loud, but the row is not stored.

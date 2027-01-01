---
title: could not drop replication slot on publisher
description: DROP SUBSCRIPTION wants to clean up on the other server and cannot. How to drop the subscription alone, and why the slot there must not stay.
message: could not connect to publisher when attempting to drop replication slot "%s": %s | could not drop replication slot "%s" on publisher: %s
kind: setting
related: cannot-run-inside-a-transaction-block, database-is-being-accessed-by-other-users
---
**`DROP SUBSCRIPTION` also removes the replication slot on the other server. If that server or the slot is gone, the command stops.** Cut the link to the slot first, then drop the subscription. If the other server still exists, remove the slot there by hand.

A typical case is a copy of production. The subscription came along, but the server behind it cannot be reached from here:

```sql setup
CREATE SUBSCRIPTION orders_copy
  CONNECTION 'host=127.0.0.1 port=1 dbname=shop'
  PUBLICATION orders WITH (connect = false);
```

```sql fails
DROP SUBSCRIPTION orders_copy;
```

## Drop it without the other server

```sql works
ALTER SUBSCRIPTION orders_copy DISABLE;
ALTER SUBSCRIPTION orders_copy SET (slot_name = NONE);
DROP SUBSCRIPTION orders_copy;
```

The order is important. Postgres refuses to remove the name of the slot while the subscription is enabled.

## The server answers, but the slot is gone

Then the message is another one. This subscription was never enabled. If yours is, run `DISABLE` first, as above:

```sql setup
CREATE SUBSCRIPTION orders_copy
  CONNECTION 'host=127.0.0.1 dbname=work user=postgres'
  PUBLICATION orders WITH (connect = false, slot_name = 'orders_slot');
```

```sql fails
DROP SUBSCRIPTION orders_copy;
```

```sql works
ALTER SUBSCRIPTION orders_copy SET (slot_name = NONE);
DROP SUBSCRIPTION orders_copy;
```

## Do not leave the slot behind

If the old server still runs, a slot that nobody reads makes it keep its log for ever, unless `max_slot_wal_keep_size` sets a limit. The disk fills up, and in the end that server stops. So look there too:

```sql setup
SELECT pg_create_logical_replication_slot('orders_slot', 'pgoutput');
```

```sql works
SELECT slot_name, active FROM pg_replication_slots;
SELECT pg_drop_replication_slot('orders_slot');
```

If you make copies of production for tests, take the subscriptions out of them right after the restore. A copy that connects to the real server can take over its slot, and then the real subscriber misses changes.

---
title: all replication slots are in use
description: The server has as many slots as max_replication_slots allows. First drop the ones that nobody reads, because raising the limit needs a restart.
message: all replication slots are in use
kind: setting
related: replication-slot-already-exists, cannot-execute-in-a-read-only-transaction
---
**The number of slots has reached `max_replication_slots`. Look for slots that nobody uses and drop them first.** If all are needed, raise the limit. That takes a restart of the
server.

```sql fails
SELECT count(pg_create_physical_replication_slot('reader_' || n)) FROM generate_series(1, 100) n;
```

```sql works
SHOW max_replication_slots;
```

## Look for dead ones

```sql works
SELECT count(*) AS slots, count(*) FILTER (WHERE active) AS active FROM pg_replication_slots;
```

The statement above failed, and still the slots are there. Making a slot is not undone by an error or by a `ROLLBACK`. So a job that fails and starts again, each time with a new
name, fills the list by itself.

In your own server, look at the names, the database and `active`. A slot for a tool that you removed months ago does not go away with the tool. Until you drop it, it also keeps old
files on the disk.

```sql works
SELECT count(pg_drop_replication_slot(slot_name)) AS dropped FROM pg_replication_slots
WHERE NOT active AND slot_name LIKE 'reader_%';
```

Be careful with such a statement on a real server. A replica that is only restarting is not active for a moment either.

## Raise the limit

```sql works
ALTER SYSTEM SET max_replication_slots = 20;
SELECT name, setting, context FROM pg_settings WHERE name = 'max_replication_slots';
```

```sql setup hidden
ALTER SYSTEM RESET max_replication_slots;
```

The old value still counts. `postmaster` means that the new one is used after the next start. With a hosted database, change it in the settings of the provider.

`max_wal_senders` is the limit for connections that read at the same time. If you raise one, look at the other.
Raise `max_wal_senders` on the replicas first and on the main server last. Otherwise a replica stops applying changes, and it does not start again until its own value is high enough.

## How many you need

One for each replica that uses a slot and one for each subscription. While a subscription copies its tables for the first time, it needs some more for a short while. That is why the
message may come when you add a subscription with many tables, although there seemed to be room.

---
title: replication slot "backup" already exists
description: A slot with this name is left from an earlier try, or still in use. How to see who uses it, what it holds back on the disk, and how to drop it.
message: replication slot "%s" already exists
kind: setting
related: all-replication-slots-are-in-use, canceling-statement-due-to-user-request
---
**There is a slot with this name on the server already. Look whether somebody uses it. If not, drop it, or use it again instead of making a new one.** Names count for the whole
server, and not for one database.

```sql setup
SELECT pg_create_physical_replication_slot('backup', true);
```

```sql fails
SELECT pg_create_physical_replication_slot('backup', true);
```

## Who uses it?

```sql works
SELECT slot_name, slot_type, active, restart_lsn IS NOT NULL AS holds_files FROM pg_replication_slots;
```

`active` is false, so nobody is connected. But a slot does its work without a reader too. It tells the server to keep all changes since `restart_lsn`, in case the reader comes
back. If it never does, the files grow until the disk is full.

See how much it is:

```sql works
SELECT slot_name, pg_wal_lsn_diff(pg_current_wal_lsn(), restart_lsn) < 100000000 AS less_than_100_mb FROM pg_replication_slots;
```

In your own query, leave out the comparison and put `pg_size_pretty` around the difference.

## Drop it

Only do this if the reader is really gone. A replica that still needs the slot can fall behind for good:

```sql works
SELECT pg_drop_replication_slot('backup');
SELECT pg_create_physical_replication_slot('backup', true) IS NOT NULL AS made;
```

For a slot that is active, the drop fails. Stop the reader first.

## Where it comes from

- `pg_basebackup -C` or `CREATE SUBSCRIPTION` broke off after it had made the slot.
- A subscription was removed while the other server could not be reached, so the slot stayed there.
- A tool that follows changes was set up a second time under the same name.

`max_slot_wal_keep_size` sets a limit for what a slot may hold back. It has none by default. With a limit, a forgotten slot becomes useless instead of filling your disk.

```sql works
SELECT pg_drop_replication_slot('backup');
```

---
title: database "shop" is being accessed by other users
description: A database cannot be dropped, renamed or copied while somebody is connected. How to see who it is and how to close the connections.
message: database "%s" is being accessed by other users | source database "%s" is being accessed by other users
kind: migration
related: cannot-drop-the-currently-open-database, database-already-exists
---
**Somebody is connected to the database, so it cannot be dropped, renamed or used as a template.** Often it is your own app, a pool or a database tool on another screen. Close those, or let Postgres end the connections.

```sql setup
CREATE DATABASE shop;
```

Another session is connected and does nothing at all:

```sql setup b
\c shop
```

```sql fails
DROP DATABASE shop;
```

```sql fails
ALTER DATABASE shop RENAME TO shop_old;
```

Here the word is "source", because you want to copy from it:

```sql fails
CREATE DATABASE shop_copy TEMPLATE shop;
```

## Who is it

```sql works
SELECT datname, usename, application_name, state FROM pg_stat_activity WHERE datname = 'shop';
```

Add `pid` and `client_addr` to find the machine.

## Close the connections

To rename or copy, end them yourself. A pool opens new ones within a second, so close the door first:

```sql works
ALTER DATABASE shop ALLOW_CONNECTIONS false;
SELECT count(pg_terminate_backend(pid)) AS ended FROM pg_stat_activity WHERE datname = 'shop';
SELECT pg_sleep(0.5);
ALTER DATABASE shop RENAME TO shop_old;
ALTER DATABASE shop_old ALLOW_CONNECTIONS true;
```

`pg_terminate_backend` only sends the signal, and that is why there is a short pause. Queries that were running are lost, and their transactions are rolled back.

## Drop it with FORCE

For `DROP DATABASE` there is a shorter way, which ends the connections itself:

```sql works
DROP DATABASE shop_old WITH (FORCE);
```

There is no way back from this. Look twice at the name, and at which server you are connected to.

`FORCE` cannot end everything. A prepared transaction, a subscription or an active logical replication slot in that database still stops it.

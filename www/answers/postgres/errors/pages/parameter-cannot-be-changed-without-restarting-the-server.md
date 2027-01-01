---
title: parameter "shared_buffers" cannot be changed without restarting the server
description: SET does not work for this setting. Write it with ALTER SYSTEM and restart. How to see which settings wait for a restart, and which do not need one.
message: parameter "%s" cannot be changed without restarting the server | parameter "%s" cannot be changed now | parameter "%s" cannot be set after connection start | parameter "%s" cannot be changed
kind: setting
related: permission-denied-to-set-parameter, invalid-value-for-parameter, unrecognized-configuration-parameter
---
**This setting belongs to the whole server and is only read when it starts. `SET` in a session cannot change it.** Write it with `ALTER SYSTEM`, and restart the server when it suits you.

```sql fails
SET shared_buffers = '256MB';
```

```sql works
ALTER SYSTEM SET shared_buffers = '256MB';
SHOW shared_buffers;
```

`ALTER SYSTEM` gave no error, and still nothing has changed. The value waits in a file for the next start.

## Which kind is it

`context` in `pg_settings` says when a setting can change:

```sql works
SELECT name, context FROM pg_settings
WHERE name IN ('shared_buffers', 'max_connections', 'autovacuum', 'work_mem', 'server_version') ORDER BY name;
```

- `postmaster` needs a restart.
- `sighup` needs only a reload of the files, and no connection is lost.
- `user` and `superuser` can be changed with `SET`.
- `internal` cannot be changed at all.

A setting of the second kind has another message, although it needs less:

```sql fails
SET autovacuum = off;
```

```sql works
ALTER SYSTEM SET log_checkpoints = off;
SELECT pg_reload_conf();
```

## Before you restart

Look into the file as the server would read it. A value that is wrong there stops the server from starting:

```sql works
SELECT name, setting, error FROM pg_file_settings WHERE name = 'shared_buffers';
```

The first line comes from `postgresql.conf`, the second from `ALTER SYSTEM`. The later one counts. "setting could not be applied" looks bad, but here it only says that the value has to wait for the restart. A value that makes
no sense gets the same note, so check the number yourself.

A restart ends all connections. Your app has to connect again by itself, and work that was not committed is lost.

## Take it back

```sql works
ALTER SYSTEM RESET shared_buffers;
ALTER SYSTEM RESET log_checkpoints;
SELECT pg_reload_conf();
```

Both lines are gone from the file, and the next start uses the old value.

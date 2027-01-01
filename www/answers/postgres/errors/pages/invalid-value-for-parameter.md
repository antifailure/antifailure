---
title: invalid value for parameter "work_mem": "1 gb"
description: The setting is right, but the value is not. Units are strict about capital letters, and a number without a unit can mean something else.
message: invalid value for parameter "%s": "%s" | %s is outside the valid range for parameter "%s" (%s .. %s) | parameter "%s" requires a Boolean value
kind: setting
related: unrecognized-configuration-parameter, parameter-cannot-be-changed-without-restarting-the-server, time-zone-not-recognized
---
**Postgres knows the setting and cannot use the value. If there is a hint, it lists what is allowed.** For sizes and times, look at the capital letters: `GB`, `MB` and `kB`, but `ms`, `s` and `min`.

```sql fails
SET work_mem = '1 gb';
```

```sql works
SET work_mem = '1 GB';
SHOW work_mem;
```

## A number without a unit

It is read in the unit of the setting, and that is not the same everywhere. For `work_mem` it is kilobytes. Who thinks in megabytes and writes 32 asks for far too little:

```sql fails
SET work_mem = 32;
```

You were lucky here, because 32 is below the smallest value that is allowed. For `statement_timeout`, 5 means five milliseconds, and there is no error until the first query needs longer:

```sql works
SET statement_timeout = 5000;
SHOW statement_timeout;
```

```sql works
SELECT name, unit, min_val, max_val FROM pg_settings WHERE name IN ('work_mem', 'statement_timeout', 'checkpoint_timeout') ORDER BY name;
```

Always write the unit, and you never need to look this up.

## Words

Some settings take only certain words:

```sql fails
SET default_transaction_isolation = 'repeatable_read';
```

```sql works
SET default_transaction_isolation = 'repeatable read';
```

And for a switch, `on`, `off`, `true`, `false`, `yes`, `no`, `1` and `0` work:

```sql fails
SET enable_seqscan = 'enabled';
```

## On the way through a connection address

The same message at the start of a connection means that the value stands in the address or in the options of the driver. Special signs have to be escaped there, so a space in `repeatable read` can get lost. Try the value with `SET` in psql first, as above.

---
title: integer out of range
description: A result or a new value is bigger than 2147483647, the most that an integer can hold. How to calculate with bigint and when the column has to change.
message: integer out of range | bigint out of range | smallint out of range
kind: data
related: value-is-out-of-range-for-type-integer, numeric-field-overflow, value-out-of-range-overflow
---
**The number does not fit. An `integer` ends at 2147483647, a `smallint` at 32767, and a `bigint` at about 9.2
quintillion.** Either the column is too small for the value, or a calculation passed the limit on its way.

```sql setup
CREATE TABLE files (id integer PRIMARY KEY, blocks integer, block_size integer);
INSERT INTO files VALUES (1, 600000, 8192);
```

```sql fails
SELECT blocks * block_size AS bytes FROM files;
```

Two integers give an integer. It does not matter how big the column is where you want to put the result.

## Make one side bigger, and do it early

A cast around the whole calculation comes too late, because the multiplication ran already:

```sql fails
SELECT (blocks * block_size)::bigint AS bytes FROM files;
```

```sql works
SELECT blocks::bigint * block_size AS bytes FROM files;
```

`sum` does not have this problem. The sum of an integer column is a bigint. But `sum(blocks * block_size)` fails, because the
multiplication comes first:

```sql works
SELECT pg_typeof(sum(blocks)) FROM files;
```

## The column is too small

```sql fails
INSERT INTO files VALUES (3000000000, 1, 8192);
```

```sql works
ALTER TABLE files ALTER COLUMN id TYPE bigint;
INSERT INTO files VALUES (3000000000, 1, 8192);
```

On a big table this statement writes every row again, and nobody can use the table until it is done.
[There is a way without the long stop](/answers/postgres/change-integer-to-bigint). Look at the columns that point at
this one as well, because a foreign key column that stays an `integer` gets the same error next. If the column is a `serial`, its sequence
still ends at 2147483647. Change it too, with `ALTER SEQUENCE files_id_seq AS bigint`.

A time in milliseconds is a common guest here. It has thirteen digits, so it needs a `bigint` or, better, a
`timestamptz`.

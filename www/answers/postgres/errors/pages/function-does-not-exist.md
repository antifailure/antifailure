---
title: function round(double precision, integer) does not exist
description: The function may exist, but not for the types in the brackets of the message. How to see which types it takes, and which cast to add.
message: function %s does not exist
kind: query
related: operator-does-not-exist, function-is-not-unique, procedure-does-not-exist, is-a-procedure
---
**Postgres knows no function with this name for these types. Read the types in the brackets: often the function is there
and one of them is wrong.** Cast that value. If the name itself is unknown, an extension or a migration is missing.

```sql setup
CREATE TABLE readings (id integer PRIMARY KEY, celsius double precision, taken timestamptz);
INSERT INTO readings VALUES (1, 21.4567, '2026-01-10 09:00+00');
```

## The types do not fit

```sql fails
SELECT round(celsius, 2) FROM readings;
```

Ask which forms there are:

```sql works
SELECT oid::regprocedure AS form FROM pg_proc WHERE proname = 'round' ORDER BY 1::text, oid;
```

With a number of digits, `round` only takes `numeric`:

```sql works
SELECT round(celsius::numeric, 2) FROM readings;
```

The same thing happens with your own functions, when you give a `bigint` and the function wants an `integer`. Postgres
makes a number bigger by itself, but never smaller:

```sql setup
CREATE FUNCTION double_it(n integer) RETURNS integer LANGUAGE sql AS 'SELECT n * 2';
```

```sql fails
SELECT double_it(count(*)) FROM readings;
```

```sql works
SELECT double_it(count(*)::integer) FROM readings;
```

## The name is unknown

Postgres 19 tells the two cases apart. It says `There is no function of that name` here, and for the cases above that no
function of that name accepts the types. Older versions print the same hint for both.

Functions of other databases have other names here. `ifnull` is `coalesce`, `getdate` is `now`, and `len` is `length`:

```sql fails
SELECT ifnull(celsius, 0) FROM readings;
```

```sql works
SELECT coalesce(celsius, 0) FROM readings;
```

Some functions come with an extension, for example `uuid_generate_v4` with `uuid-ossp` and `similarity` with `pg_trgm`.
The extension has to be created in each database, not once per server:

```sql fails
SELECT similarity('lamp', 'lamps');
```

```sql works
CREATE EXTENSION pg_trgm;
SELECT similarity('lamp', 'lamps');
```

If the extension is there and the message stays, its schema is not in the `search_path` of the user who asks. That also
happens inside functions that set their own `search_path`.

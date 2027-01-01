---
title: could not determine data type of parameter $1
description: Nothing in the query says what type the parameter has, often in an optional filter with IS NULL. One cast solves it, and it matters where it stands.
message: could not determine data type of parameter $%d
kind: query
related: inconsistent-types-deduced-for-parameter, syntax-error-at-or-near-parameter, there-is-no-parameter, could-not-determine-polymorphic-type
---
**Postgres works out the type of a parameter from what stands next to it, and here nothing gives it a type.** Add a cast to
the first place where it is used, for example `$1::text`.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, city text);
INSERT INTO users VALUES (1, 'Ada', 'London'), (2, 'Grace', 'New York');
```

## An optional filter

This is the usual case. If the app sends no city, all users should come back:

```sql fails
PREPARE by_city AS SELECT name FROM users WHERE $1 IS NULL OR city = $1;
```

Postgres reads from left to right. `$1 IS NULL` is possible for any type, so at this point nothing is known. That
`city = $1` follows does not help any more. With a cast it works:

```sql works
PREPARE by_city AS SELECT name FROM users WHERE $1::text IS NULL OR city = $1 ORDER BY id;
EXECUTE by_city ('London');
EXECUTE by_city (NULL);
```

The other order works without a cast, because now the column comes first:

```sql works
PREPARE by_city_2 AS SELECT name FROM users WHERE city = $1 OR $1 IS NULL ORDER BY id;
EXECUTE by_city_2 (NULL);
```

The cast is still the better way. It does not depend on the order, and it tells the reader what is meant.

## A parameter that is never used

```sql fails
PREPARE one_user AS SELECT name FROM users WHERE id = $2;
```

The query starts at `$2`, so Postgres knows that there has to be a `$1`, but not what it is. This happens when code removes
a filter and leaves the numbers as they were. Count again from 1.

## In a function that takes anything

`jsonb_build_object`, `concat` and `format` accept every type, so they give no help either:

```sql fails
PREPARE as_json AS SELECT jsonb_build_object('name', $1);
```

```sql works
PREPARE as_json AS SELECT jsonb_build_object('name', $1::text);
EXECUTE as_json ('Ada');
```

Some drivers always send a type with a value, and others send none. That is why the same query can run with one library and
fail with another.

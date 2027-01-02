---
title: invalid input syntax for type uuid: "42"
description: A value that is not a UUID was compared with a uuid column or saved in one. Check it before the query, and do not cast the column to text.
message: invalid input syntax for type uuid: "%s"
kind: query
related: invalid-input-syntax-for-type-integer, invalid-input-syntax-for-type-json, invalid-input-value-for-enum
---
**A uuid column was compared with text that is not a UUID.** Postgres does not answer "no such row". It stops, because
it cannot read the value at all. Check the value in your app and answer "not found" there.

```sql setup
CREATE TABLE users (id uuid PRIMARY KEY, name text);
INSERT INTO users SELECT md5(n::text)::uuid, 'user ' || n FROM generate_series(1, 10000) n;
ANALYZE users;
```

A typical way to get here is an address such as `/users/42` or `/users/undefined`:

```sql fails
SELECT name FROM users WHERE id = '42';
```

An empty string fails in the same way. It is not the same as `null`:

```sql fails
SELECT name FROM users WHERE id = '';
```

## Do not cast the column

`id::text = '42'` makes the error go away. But the ordinary UUID index cannot look up the converted text. In this example Postgres scans all 10,000 rows. Compare the two plans:

```sql works
EXPLAIN (COSTS OFF) SELECT name FROM users WHERE id::text = 'c4ca4238-a0b9-2382-0dcc-509a6f75849b';
EXPLAIN (COSTS OFF) SELECT name FROM users WHERE id = 'c4ca4238-a0b9-2382-0dcc-509a6f75849b';
```

## What counts as a UUID

Capital letters are fine, and so are braces or no hyphens at all. These are all the same value:

```sql works
SELECT 'C4CA4238-A0B9-2382-0DCC-509A6F75849B'::uuid AS a,
       '{c4ca4238a0b923820dcc509a6f75849b}'::uuid AS b;
```

So a strict pattern in your app may refuse values that Postgres takes. That is fine, as long as you always write them
in one form.

## Text that only sometimes is a UUID

A search box may get a name or an id. Look at the form first, and cast only then:

```sql works
SELECT name FROM users
WHERE id = CASE WHEN 'ada' ~* '^[0-9a-f]{8}(-[0-9a-f]{4}){3}-[0-9a-f]{12}$' THEN 'ada'::text::uuid END;
```

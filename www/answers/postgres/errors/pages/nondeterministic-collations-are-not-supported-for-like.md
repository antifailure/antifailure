---
title: nondeterministic collations are not supported for ILIKE
description: The column ignores capital letters by its collation, and ILIKE or LIKE refuse such a column. What works on which version, and what to write.
message: nondeterministic collations are not supported for ILIKE | nondeterministic collations are not supported for LIKE | nondeterministic collations are not supported for regular expressions
kind: query
related: like-pattern-must-not-end-with-escape-character, invalid-regular-expression
---
**The column has a collation that treats different texts as equal, for example `Ada` and `ada`, and this search does not support it.** Name another collation for this
one comparison, with `COLLATE "default"`. With `COLLATE "C"`, `ILIKE` does not know that `É` and `é` belong together.

```sql setup
CREATE COLLATION ignore_case (provider = icu, locale = 'und-u-ks-level2', deterministic = false);
CREATE TABLE users (id integer PRIMARY KEY, name text COLLATE ignore_case);
INSERT INTO users VALUES (1, 'Ada'), (2, 'Grace');
```

A comparison with an equals sign is what the collation is made for:

```sql works
SELECT name FROM users WHERE name = 'ada';
```

```sql fails
SELECT name FROM users WHERE name ILIKE 'a%';
```

```sql works
SELECT name FROM users WHERE name COLLATE "default" ILIKE 'a%';
```

## Plain LIKE depends on the version

Postgres 15, 16 and 17 refuse it as well:

```sql fails to=17
SELECT name FROM users WHERE name LIKE 'a%';
```

From 18 on it works, and it ignores capital letters because the column does:

```sql works from=18
SELECT name FROM users WHERE name LIKE 'a%';
```

So on 18 and later you do not need `ILIKE` for such a column at all.

## Patterns

Regular expressions are refused, too. The way around is the same:

```sql fails
SELECT name FROM users WHERE name ~ '^a';
```

```sql works
SELECT name FROM users WHERE name COLLATE "default" ~* '^a';
```

## Is this collation a good idea

It is good for an address or a user name that must be unique in any spelling. A unique constraint on the column then refuses `ADA`:

```sql works
ALTER TABLE users ADD UNIQUE (name);
INSERT INTO users VALUES (3, 'ADA') ON CONFLICT DO NOTHING;
```

For a column that people mainly search in, a normal one with an index on `lower(name)` gives you less trouble.

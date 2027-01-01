---
title: trailing junk after numeric literal at or near "2fa_enabled"
description: A name or value that starts with a digit was written without quotes, so Postgres read a number with letters behind it. How to quote it.
message: trailing junk after numeric literal at or near "%s" | trailing junk after parameter at or near "%s"
kind: query
related: syntax-error-at-or-near, column-does-not-exist, zero-length-delimited-identifier
---
**Letters stand directly behind a number. Postgres read a name or a value that starts with a digit as a number.** Put
double quotes around it if it is a name, and single quotes if it is a value.

```sql setup
CREATE TABLE users (id text PRIMARY KEY, "2fa_enabled" boolean);
INSERT INTO users VALUES ('7c9e66', true);
```

## A column that starts with a digit

```sql fails
SELECT 2fa_enabled FROM users;
```

```sql works
SELECT "2fa_enabled" FROM users;
```

A name may not start with a digit unless it is in quotes. The quotes are needed in every query, so a name such as
`two_factor_enabled` is less work.

## A value without quotes

This is typical for ids that are part number and part letters. It is also a reason why such a bug hides: an id that has
digits only does not give this message.

```sql fails
SELECT "2fa_enabled" FROM users WHERE id = 7c9e66;
```

```sql works
SELECT "2fa_enabled" FROM users WHERE id = '7c9e66';
```

If an app sent this, the value was glued into the SQL. Use a parameter.

## A missing space

```sql fails
SELECT id FROM users LIMIT 10OFFSET 0;
```

```sql works
SELECT id FROM users LIMIT 10 OFFSET 0;
```

SQL from code often loses its spaces where two lines are joined.

## Why it may be new

Up to Postgres 14 the same text was cut in two. `SELECT 123abc` was a number with the column name `abc`, and gave no
error. `LIMIT 10OFFSET 0` worked as well. From 15 on Postgres refuses both. If the message appears after an upgrade, look which
case you have. A missing space only needs the space. A name without quotes was wrong before too, and returned a
number that nobody asked for.

---
title: column "user_id" named in key does not exist
description: PRIMARY KEY, UNIQUE or an index constraint names a column that the table does not have. Often the capital letters differ. How to compare the names.
message: column "%s" named in key does not exist
kind: migration
related: column-does-not-exist, column-of-relation-does-not-exist, constraints-cannot-be-marked-not-valid
---
**The key names a column that is not in this table.** Compare the name in the brackets with the list of columns, and mind the capital letters. A key can only use columns of
its own table.

```sql fails
CREATE TABLE memberships (team_id integer, member_id integer, PRIMARY KEY (team_id, user_id));
```

```sql works
CREATE TABLE memberships (team_id integer, member_id integer, PRIMARY KEY (team_id, member_id));
```

## Capital letters

A name in quotes keeps its capital letters, and a name without quotes loses them. If only one of the two places has quotes, they do not match:

```sql fails
CREATE TABLE sessions ("userId" integer, token text, UNIQUE (userId, token));
```

```sql works
CREATE TABLE sessions ("userId" integer, token text, UNIQUE ("userId", token));
```

The message helps here. It shows `userid` in small letters, and that is how Postgres read it.

## You wanted an expression

A `UNIQUE` constraint takes columns only, and no functions. That gives a syntax error, not this message. Use a unique index for it:

```sql works
CREATE TABLE users (id integer PRIMARY KEY, email text);
CREATE UNIQUE INDEX users_email_lower ON users (lower(email));
```

## In a migration

With `ALTER TABLE`, the usual reason is the order of the steps. The key comes before the column, or an earlier migration renamed the column:

```sql fails
ALTER TABLE users ADD CONSTRAINT one_login UNIQUE (login);
```

```sql works
ALTER TABLE users ADD COLUMN login text, ADD CONSTRAINT one_login UNIQUE (login);
```

Both can stand in one statement, as here. Old rows all have `NULL` in the new column, and that is no conflict, because `NULL` does not count as equal to `NULL` in a unique
rule. Since Postgres 15 you can ask for the opposite with `UNIQUE NULLS NOT DISTINCT`.

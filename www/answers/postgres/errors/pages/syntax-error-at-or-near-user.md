---
title: syntax error at or near "user"
description: user, order, group and some other words are reserved in Postgres, so they cannot be a plain name. How to quote them, and why another name is better.
message: syntax error at or near "user" | syntax error at or near "order" | syntax error at or near "group" | syntax error at or near "table"
kind: query
related: syntax-error-at-or-near, relation-does-not-exist, column-does-not-exist
---
**`user` is a reserved word in Postgres, so it cannot be the name of a table or column unless you put it in double
quotes.** The same goes for `order`, `group` and `table`. Write `"user"` everywhere, or better, choose a name such
as `users`.

```sql fails
CREATE TABLE user (id integer, name text);
```

```sql fails
CREATE TABLE order (id integer, total integer);
```

## Quote the name

```sql works
CREATE TABLE "user" (id integer, name text);
INSERT INTO "user" VALUES (1, 'Ada');
SELECT id, name FROM "user";
```

From now on every query needs the quotes. Use double quotes. Single quotes make a text, not a name.

## The query that gives no error

Leave the quotes out in a `SELECT` and Postgres does not complain. `user` alone is a built-in value: the name of the
role that you are working as, usually the one that you logged in with.

```sql works
SELECT * FROM user;
```

That is one row, and it is not your table. An app that reads its users this way gets a strange answer and no error.

## Use another name

The plurals `users`, `orders` and `groups` are not reserved. `groups` is a keyword, but it works as a name. Nobody has to think about quotes again:

```sql works
ALTER TABLE "user" RENAME TO users;
SELECT id, name FROM users;
```

Many frameworks name tables after a class and quote every name, so `User` and `Order` work until somebody writes SQL
by hand. If you cannot rename the table, set the table name in the model and keep the quotes in your own queries.

## Which words are reserved

Your server can tell you:

```sql works
SELECT word, catdesc FROM pg_get_keywords()
WHERE word IN ('user', 'order', 'group', 'table', 'name', 'status', 'date') ORDER BY word;
```

`reserved` means that the word needs quotes. `name` is `unreserved`, so you can use it as it is. `status` and `date`
are not in the answer, because they are no keywords at all.

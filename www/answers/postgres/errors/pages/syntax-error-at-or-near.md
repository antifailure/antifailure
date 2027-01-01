---
title: syntax error at or near
description: Postgres could not read the statement and names the word where it gave up. The mistake is usually just before that word. The common cases with fixes.
message: syntax error at or near "%s"
kind: query
related: syntax-error-at-or-near-user, syntax-error-at-end-of-input, syntax-error-at-or-near-parameter, syntax-error-from-mysql-or-sql-server
---
**Postgres could not read the statement and stopped at the word in quotes. The mistake is most often just before
that word, not in it.** Look at the `LINE` part of the message. The `^` points at the place, so read what stands to
the left of it. If the word is a name such as `user` or `order`, the word itself is the problem, because it is
[reserved](/answers/postgres/errors/syntax-error-at-or-near-user).

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, email text, active boolean DEFAULT true);
INSERT INTO users VALUES (1, 'Ada', 'ada@example.com', true);
```

## One comma too many

This is common after somebody removed the last column of a list:

```sql fails
SELECT id, name, FROM users;
```

`FROM` is fine. The comma in front of it promised one more column.

```sql works
SELECT id, name FROM users;
```

## A comma too few

A missing comma does not always give an error, and that is worse. Here Postgres reads `email` as a new name for the
column `name`:

```sql works
SELECT id, name email FROM users;
```

With one more word it cannot be a name any longer, and you get the message:

```sql fails
SELECT id name email FROM users;
```

## The clauses are in the wrong order

`WHERE` comes after all the joins and before `GROUP BY`, `ORDER BY` and `LIMIT`:

```sql fails
SELECT name FROM users ORDER BY name WHERE active;
```

```sql works
SELECT name FROM users WHERE active ORDER BY name;
```

## An empty list

Code that builds `IN (...)` from a list makes this when the list is empty:

```sql fails
SELECT name FROM users WHERE id IN ();
```

Send the list as one array instead. An empty array is allowed and finds nothing:

```sql works
SELECT name FROM users WHERE id = ANY ('{}'::integer[]);
```

## The statement before it has no end

In a file with many statements, a forgotten `;` joins two of them. The error then names the first word of the second
statement, which may be correct:

```sql fails
UPDATE users SET active = false WHERE id = 1
UPDATE users SET active = true WHERE id = 1;
```

If the SQL comes from an app, log the text that was really sent. The mistake is often in the part that the code put
together.

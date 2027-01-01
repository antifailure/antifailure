---
title: bind message supplies 1 parameters, but prepared statement "" requires 2
description: The query has a different number of placeholders than you sent values. How to count them, and what to do when a list is one of the values.
message: bind message supplies %d parameters, but prepared statement "%s" requires %d
kind: query
related: there-is-no-parameter, syntax-error-at-or-near-parameter, cannot-insert-multiple-commands
---
**You sent more or fewer values than the query has parameters.** The first number is what you sent, and the second is what the
query needs. Postgres takes the highest number in the text. Do not skip one: with `$1` and `$3` but no `$2`, it stops earlier and says `could not determine data type of parameter $2`.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, city text);
INSERT INTO users VALUES (1, 'Ada', 'London'), (2, 'Grace', 'New York'), (3, 'Alan', 'London');
```

`psql` can send values apart from the SQL since version 16, just as a driver does. Here one is missing:

```sql fails from=16
SELECT name FROM users WHERE city = $1 AND id > $2 \bind 'London' \g
```

```sql works from=16
SELECT name FROM users WHERE city = $1 AND id > $2 \bind 'London' 1 \g
```

## One value in two places

The same number may be used twice, and then you send the value once:

```sql works from=16
SELECT name FROM users WHERE city = $1 OR name = $1 \bind 'Ada' \g
```

If your driver uses `?`, each `?` is a parameter of its own, and you do have to send it twice.

## A list of values

Code that hands over a list often sends each item as a value, while the query has only one place for it:

```sql fails from=16
SELECT name FROM users WHERE id IN ($1) \bind 1 3 \g
```

Send the list as one array:

```sql works from=16
SELECT name FROM users WHERE id = ANY ($1::integer[]) ORDER BY id \bind '{1,3}' \g
```

This has one more advantage. The text of the query stays the same for lists of any length.

## No values, but a $1 in a text

A `$1` inside of quotes is only a text and does not count. `'%$1%'` is a frequent case. Then the query needs none, and you send
one:

```sql fails from=16
SELECT name FROM users WHERE name LIKE '%$1%' \bind 'a' \g
```

```sql works from=16
SELECT name FROM users WHERE name LIKE '%' || $1 || '%' ORDER BY id \bind 'a' \g
```

The name in the quotes is empty for a statement without a name. If there is a name, the statement was prepared
in an earlier call, and it is the text of that call that counts.

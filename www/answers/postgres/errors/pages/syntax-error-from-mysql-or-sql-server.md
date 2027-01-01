---
title: syntax error at or near "AUTO_INCREMENT"
description: The SQL was written for MySQL or SQL Server. Backticks, square brackets, AUTO_INCREMENT, INT(11) and TOP with what Postgres wants instead.
message: syntax error at or near "AUTO_INCREMENT" | syntax error at or near "`" | syntax error at or near "[" | syntax error at or near "UNSIGNED" | syntax error at or near "(" | syntax error at or near "10"
kind: migration
related: syntax-error-at-or-near, limit-comma-syntax-is-not-supported, type-modifier-is-not-allowed, column-does-not-exist
---
**This SQL was written for another database, such as MySQL or SQL Server, and Postgres does not know the word.**
There is an equal for each one. Change them in the order in which they fail, because Postgres stops at the first.

## Numbers that count up

```sql fails
CREATE TABLE users (id integer AUTO_INCREMENT PRIMARY KEY, name text);
```

```sql works
CREATE TABLE users (id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, name text);
INSERT INTO users (name) VALUES ('Ada') RETURNING id;
```

## Backticks and square brackets

MySQL puts names in backticks, and SQL Server puts them in square brackets. Postgres uses double quotes, and only needs them for a reserved word, for capital letters, or for signs such as a space:

```sql fails
SELECT * FROM `users`;
```

```sql fails
SELECT [name] FROM users;
```

```sql works
SELECT name, "name" FROM users;
```

Backticks around a column may give another word in the message, such as `FROM`, because Postgres notices the mistake
later. The cause is the same.

Do not turn backticks into single quotes. That gives you the word instead of the column:

```sql works
SELECT 'name' FROM users;
```

## Widths and signs of whole numbers

`INT(11)` and `UNSIGNED` do not exist here:

```sql fails
CREATE TABLE products (id INT(11), stock integer);
```

```sql fails
CREATE TABLE products (id integer, stock integer UNSIGNED);
```

Leave the width out. For a number that must not be negative, say so in a rule. An `INT UNSIGNED` column that uses its whole range needs `bigint`, because `integer` ends at 2147483647:

```sql works
CREATE TABLE products (id integer PRIMARY KEY, stock bigint CHECK (stock >= 0));
```

## The first rows

```sql fails
SELECT TOP 10 name FROM users;
```

```sql works
SELECT name FROM users ORDER BY id LIMIT 10;
```

For a whole database, use a tool that knows both sides instead of changing a dump by hand. Dumps also differ in how
they write dates, bytes and quotes, and not all of that ends in an error.

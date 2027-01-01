---
title: INSERT has more expressions than target columns
description: The number of values does not fit the number of columns in the INSERT. How to find the odd one, and why an INSERT without a column list breaks later.
message: INSERT has more expressions than target columns | INSERT has more target columns than expressions
kind: query
related: column-of-relation-does-not-exist, values-lists-must-all-be-the-same-length, column-is-of-type-but-expression-is-of-type
---
**The list of columns and the list of values do not have the same length.** Count them side by side. "More expressions"
means a value too many, and "more target columns" means a value too few. The `^` shows the first one that has no partner.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, email text);
```

```sql fails
INSERT INTO users (id, name) VALUES (1, 'Ada', 'ada@example.com');
```

```sql fails
INSERT INTO users (id, name, email) VALUES (1, 'Ada');
```

```sql works
INSERT INTO users (id, name, email) VALUES (1, 'Ada', 'ada@example.com');
```

A comma inside a number is a hidden cause. `1,50` is two values, and the decimal sign in SQL is always a point.

## Without a column list

Then the values go into the columns from left to right, and too few of them is allowed. The rest gets its default:

```sql works
INSERT INTO users VALUES (2, 'Grace');
SELECT * FROM users ORDER BY id;
```

So this form hides a missing value, and it fails on the day when a column is removed:

```sql fails
ALTER TABLE users DROP COLUMN email;
INSERT INTO users VALUES (3, 'Alan', 'alan@example.com');
```

Name the columns in all code that stays. Then a new column in the table does not change what the statement does.

## Brackets around the columns of a SELECT

This looks right and counts as one single value:

```sql fails
INSERT INTO users (id, name) SELECT (id + 10, name) FROM users;
```

The hint asks whether the brackets are there by accident. They are. Without them there are two values again:

```sql works
INSERT INTO users (id, name) SELECT id + 10, name FROM users;
SELECT * FROM users ORDER BY id;
```

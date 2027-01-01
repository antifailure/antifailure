---
title: source for a multiple-column UPDATE item must be a sub-SELECT or ROW() expression
description: UPDATE with SET (a, b) = needs a subquery or a full row of values. Brackets around one column cause it too. How to write both forms.
message: source for a multiple-column UPDATE item must be a sub-SELECT or ROW() expression | number of columns does not match number of values
kind: query
related: subquery-has-too-many-columns, multiple-assignments-to-same-column, insert-has-more-expressions-than-target-columns
---
**With brackets after `SET`, as in `SET (a, b) = ...`, the right side has to be a row or a subquery with as many values.** For a
single column, remove the brackets.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, city text);
CREATE TABLE imports (user_id integer, name text, city text);
INSERT INTO users VALUES (1, 'Ada', 'Paris'), (2, 'Grace', 'Boston');
INSERT INTO imports VALUES (1, 'Ada', 'London');
```

## One column in brackets

Code that builds updates puts brackets around the list of columns. With two columns it works. With one it does not:

```sql works
UPDATE users SET (name, city) = ('Ada L.', 'London') WHERE id = 1;
```

```sql fails
UPDATE users SET (city) = ('London') WHERE id = 1;
```

Brackets around one value are just brackets, and not a row. The word `ROW` makes it one:

```sql works
UPDATE users SET (city) = ROW ('London') WHERE id = 1;
```

If you write such code, use `ROW` always, or do not use brackets at all: `SET city = 'London'`.

## The numbers differ

```sql fails
UPDATE users SET (name, city) = ('Ada', 'London', 'UK') WHERE id = 1;
```

Compare the two lists from left to right, as you would for an `INSERT`.

## With a subquery, watch the other rows

This form is good for several columns from another table:

```sql works
UPDATE users SET (name, city) = (SELECT name, city FROM imports WHERE user_id = users.id);
SELECT * FROM users ORDER BY id;
```

Grace had no line in `imports`, and now her data is gone. A subquery that finds nothing sets the columns to `NULL`. With `FROM`,
only the rows that have a partner are changed:

```sql works
UPDATE users SET (name, city) = (imports.name, imports.city) FROM imports WHERE imports.user_id = users.id;
```

`UPDATE 1` says that it was one row this time.

---
title: non-integer constant in ORDER BY
description: The column name after ORDER BY or GROUP BY is in single quotes, so Postgres reads a text. Remove the quotes, or use double ones.
message: non-integer constant in %s
kind: query
related: position-is-not-in-select-list, column-does-not-exist, for-select-distinct-order-by-expressions
---
**`ORDER BY 'name'` sorts by the text `name`, which is the same for each row, and Postgres refuses it as a mistake.** Remove
the single quotes. If the name has capital letters or spaces, put it in double quotes.

```sql setup
CREATE TABLE products (id integer PRIMARY KEY, name text, "Unit Price" integer);
INSERT INTO products VALUES (1, 'Lamp', 40), (2, 'Chair', 90), (3, 'Desk', 25);
```

```sql fails
SELECT id, name FROM products ORDER BY 'name';
```

```sql works
SELECT id, name FROM products ORDER BY name;
```

```sql works
SELECT id, name FROM products ORDER BY "Unit Price";
```

## The same after GROUP BY

A new name made with `AS` is a frequent case, because MySQL accepts single quotes around such a name:

```sql fails
SELECT length(name) AS letters, count(*) FROM products GROUP BY 'letters';
```

```sql works
SELECT length(name) AS letters, count(*) FROM products GROUP BY letters ORDER BY letters;
```

## The app puts the name in as a value

Then you usually do not see this message, and that is a trap. The value arrives as a parameter, Postgres takes it as a
value that is not known yet, and does not sort:

```sql works
PREPARE listed (text) AS SELECT id, name FROM products ORDER BY $1, id DESC;
EXECUTE listed ('name');
```

This is the order of `id DESC`. If your list ignores the column that a user clicked, look for this. A column name has to be
part of the SQL text. Take it from a fixed list of names in your code, never straight from the request.

Some drivers put the values into the text on their own side before they send it. With those you do get the error, and the
fix is the same.

---
title: ORDER BY position 3 is not in select list
description: A number after ORDER BY or GROUP BY means a column of the result, and there are not that many. Also why sorting by a parameter does nothing.
message: %s position %d is not in select list
kind: query
related: non-integer-constant-in-order-by, limit-comma-syntax-is-not-supported, invalid-union-order-by-clause
---
**A number after `ORDER BY` or `GROUP BY` is the position of a column in the result, and the result has fewer columns.** Use
the name of the column. Then the query does not depend on how many columns stand before it.

```sql setup
CREATE TABLE products (id integer PRIMARY KEY, name text, price integer);
INSERT INTO products VALUES (1, 'Lamp', 40), (2, 'Chair', 90), (3, 'Desk', 25);
```

```sql fails
SELECT id, name FROM products ORDER BY 3;
```

The table has three columns, but the result has two. The list is counted, not the table.

```sql works
SELECT id, name FROM products ORDER BY price;
```

You may sort by a column that is not in the result.

## Zero is no position

Counting starts at 1. A `0` often comes from an app that numbers its columns from zero:

```sql fails
SELECT id, name FROM products ORDER BY 0;
```

## It can go wrong without an error

Remove or move a column in the list, and `ORDER BY 2` sorts by something else. Only when the number is too high do you hear
about it. `GROUP BY 1` has the same weakness.

Only a bare number is a position. As soon as you calculate with it, it is a value, and it is the same for each row. So this
does not sort at all:

```sql works
SELECT id, name FROM products ORDER BY 1 + 1, id DESC;
```

The rows are in the order of `id DESC`, and `1 + 1` was not read as column 2. A parameter is a value too, so
`ORDER BY $1` never chooses a column.

## Let the user choose the order

Compare the wish with names that you know, in the app or in the query:

```sql works
PREPARE listed (text) AS
SELECT id, name, price FROM products
ORDER BY CASE WHEN $1 = 'price' THEN price END, CASE WHEN $1 = 'name' THEN name END, id;
EXECUTE listed ('price');
EXECUTE listed ('name');
```

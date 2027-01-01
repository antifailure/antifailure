---
title: column "email" specified more than once
description: The same column is there twice in an INSERT, a CREATE TABLE or a view made from a join. How to find the second one and give it another name.
message: column "%s" specified more than once
kind: query
related: multiple-assignments-to-same-column, column-reference-is-ambiguous, table-name-specified-more-than-once
---
**The list has the same column name twice.** Remove one of them. If the list comes from `SELECT *` over two tables, both
tables have a column with this name, so write the columns out and rename one.

```sql setup
CREATE TABLE customers (id integer PRIMARY KEY, name text);
CREATE TABLE orders (id integer PRIMARY KEY, customer_id integer, total integer);
INSERT INTO customers VALUES (1, 'Ada');
INSERT INTO orders VALUES (10, 1, 40);
```

## A view or a table from a join

This is the case that surprises, because the query itself runs without an error:

```sql works
SELECT * FROM orders JOIN customers ON customers.id = orders.customer_id;
```

A result may have two columns called `id`. A table or a view may not:

```sql fails
CREATE VIEW order_list AS
SELECT * FROM orders JOIN customers ON customers.id = orders.customer_id;
```

```sql works
CREATE VIEW order_list AS
SELECT orders.*, customers.name AS customer_name
FROM orders JOIN customers ON customers.id = orders.customer_id;
SELECT * FROM order_list;
```

The app has the same trouble with the first query. Many drivers return a row as an object, and then the second `id`
replaces the first one without a word.

## In an INSERT

```sql fails
INSERT INTO customers (id, name, name) VALUES (2, 'Grace', 'Grace');
```

This often comes from code that adds a field, such as a date or a tenant, to a list that has it already.

## Capital letters do not make a difference

```sql fails
CREATE TABLE contacts (id integer, email text, Email text);
```

Both are `email` for Postgres. A table that comes from a program where the two are different needs a new name for one:

```sql works
CREATE TABLE contacts (id integer, email text, other_email text);
```

`"Email"` in quotes would work too, but then every query needs the quotes, and the two are easy to mix up.

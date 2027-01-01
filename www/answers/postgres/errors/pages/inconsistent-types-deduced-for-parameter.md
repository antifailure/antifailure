---
title: inconsistent types deduced for parameter $1
description: The same parameter goes into two columns of different types, such as an integer and a text. Cast it in both places, or send the value twice.
message: inconsistent types deduced for parameter $%d
kind: query
related: could-not-determine-data-type-of-parameter, operator-does-not-exist, column-is-of-type-but-expression-is-of-type
---
**You use one parameter in two places, and the places need different types. A parameter can only have one.** Cast it in both
places, or send the value twice as `$1` and `$2`. `DETAIL` names the two types.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, order_number text, total integer);
```

The number of an order should also be its label:

```sql fails
PREPARE add_order AS INSERT INTO orders VALUES ($1, $1, $2);
```

For `id` Postgres made `$1` an `integer`. Then came `order_number`, which is a `text`, and `$1` could not be both.

```sql works
PREPARE add_order AS INSERT INTO orders VALUES ($1::integer, $1::text, $2);
EXECUTE add_order (11, 90);
SELECT * FROM orders;
```

Now the first cast says that the parameter is an `integer`. The second one turns that number into a text.

## varchar and text count as different

Two columns that look alike to you can cause this. It is common after some columns were changed from `varchar` to `text`, and
others were not:

```sql setup
CREATE TABLE people (id integer PRIMARY KEY, email varchar(200), login text);
```

```sql fails
PREPARE add_person AS INSERT INTO people VALUES ($1, $2, $2);
```

```sql works
PREPARE add_person AS INSERT INTO people VALUES ($1, $2::text, $2::text);
EXECUTE add_person (1, 'ada@example.com');
SELECT * FROM people;
```

So a migration that changes the type of one column can break an insert that nobody touched.

## Not every double use fails

If the two places are in different parts of the statement, the first part gives the type and the second one takes it over:

```sql works
CREATE TABLE log (order_number text);
PREPARE add_both AS
WITH added AS (INSERT INTO orders VALUES ($1, 'none', $2))
INSERT INTO log VALUES ($1);
EXECUTE add_both (12, 40);
SELECT * FROM log;
```

You do not have to remember where the line is. With a cast at each place, all of these work.

An ORM or a query builder with names such as `:email` may send the value once for each place. Then its query runs, and the same
query with numbers does not.

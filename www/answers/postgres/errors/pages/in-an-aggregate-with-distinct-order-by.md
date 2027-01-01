---
title: in an aggregate with DISTINCT, ORDER BY expressions must appear in argument list
description: string_agg or array_agg with DISTINCT can only sort by what it collects. How to sort by something else, with the separator in the right place.
message: in an aggregate with DISTINCT, ORDER BY expressions must appear in argument list
kind: query
related: for-select-distinct-order-by-expressions, distinct-is-not-implemented-for-window-functions, function-does-not-exist
---
**With `DISTINCT` inside `string_agg` or `array_agg`, you can only sort by the value itself.** Equal values become one, and
that one has no single date or number to sort by. Do the `DISTINCT` in a subquery if you need another order.

```sql setup
CREATE TABLE sales (id integer PRIMARY KEY, product text, sold_on date);
INSERT INTO sales VALUES (1, 'Lamp', '2026-01-10'), (2, 'Chair', '2026-02-11'), (3, 'Lamp', '2026-03-12');
```

```sql fails
SELECT string_agg(DISTINCT product, ', ' ORDER BY sold_on) FROM sales;
```

Lamp was sold twice, once before the chair and once after. Which place should it get? You have to decide.

## By the value

```sql works
SELECT string_agg(DISTINCT product, ', ' ORDER BY product) FROM sales;
```

The expression must be the same as the first argument. If you write `product::text` in one place and `product` in the
other, it may fail for a column that is not `text`:

```sql fails
SELECT string_agg(DISTINCT id::text, ', ' ORDER BY id) FROM sales;
```

```sql works
SELECT string_agg(DISTINCT id::text, ', ' ORDER BY id::text) FROM sales;
```

Numbers are sorted as texts then, so 10 comes before 9. Use the way below if that matters.

## By something else

Make the values unique first, and keep one date for each:

```sql works
SELECT string_agg(product, ', ' ORDER BY last_sold)
FROM (SELECT product, max(sold_on) AS last_sold FROM sales GROUP BY product) AS products;
```

With `min` instead of `max`, the lamp comes first.

## A comma in the wrong place

`ORDER BY` stands after all arguments, and there is no comma in front of it. If you put the separator after it, Postgres
reads the separator as a second thing to sort by. For `string_agg`, you then get the message that the function does not
exist, because only one argument is left.

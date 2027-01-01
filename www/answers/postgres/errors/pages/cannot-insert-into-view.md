---
title: cannot insert into view "order_totals"
description: A view with GROUP BY, DISTINCT or a join has no single row in a table behind it. Write to the table, or tell Postgres what to do with a trigger.
message: cannot insert into view "%s" | cannot update view "%s" | cannot delete from view "%s"
kind: query
related: cannot-insert-into-column-of-view, invalid-reference-to-from-clause-entry, infinite-recursion-detected-in-policy
---
**A row of this view is not one row of one table, so Postgres does not know what to change.** Write to the table behind it. If the
view has to be writable, give it an `INSTEAD OF` trigger. `DETAIL` says what stands in the way.

```sql setup
CREATE TABLE orders (id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, customer text, total integer);
INSERT INTO orders (customer, total) VALUES ('Ada', 40), ('Ada', 25), ('Grace', 90);
CREATE VIEW order_totals AS SELECT customer, sum(total) AS total FROM orders GROUP BY customer;
```

```sql fails
UPDATE order_totals SET total = 70 WHERE customer = 'Ada';
```

```sql fails
INSERT INTO order_totals VALUES ('Alan', 10);
```

```sql fails
DELETE FROM order_totals WHERE customer = 'Ada';
```

Ada has two orders. Which one should be 5 higher, so that the sum is 70?

```sql works
UPDATE orders SET total = total + 5 WHERE id = 2;
SELECT * FROM order_totals ORDER BY customer;
```

## Which views can be written to

A view on one table works by itself, if it has no `GROUP BY`, `DISTINCT`, `LIMIT`, `UNION` or join, and no `sum` or `row_number`
in its columns:

```sql works
CREATE VIEW big_orders AS SELECT id, customer, total FROM orders WHERE total > 30;
UPDATE big_orders SET customer = 'Grace H.' WHERE id = 3;
SELECT * FROM big_orders ORDER BY id;
```

So a view that was writable for years can stop being so, when somebody adds a join to it.

## A view that you make writable

The trigger runs in place of the insert and does what you decide:

```sql works
CREATE FUNCTION add_from_view() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO orders (customer, total) VALUES (new.customer, new.total);
  RETURN new;
END $$;
CREATE TRIGGER add_from_view INSTEAD OF INSERT ON order_totals FOR EACH ROW EXECUTE FUNCTION add_from_view();
INSERT INTO order_totals VALUES ('Alan', 10);
SELECT * FROM order_totals ORDER BY customer;
```

This one is only for `INSERT`. An `UPDATE` or a `DELETE` still gives the error until you write a trigger for it. It is useful when an old app still writes to a
table that you have split or renamed.

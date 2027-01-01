---
title: check constraint "price_positive" of relation "products" is violated by some row
description: You added a CHECK, or validated one, and an old row breaks it. How to find the rows, and how to add the rule for new rows today.
message: check constraint "%s" of relation "%s" is violated by some row
kind: migration
related: contains-null-values, could-not-create-unique-index
---
**The rule itself is fine, but a row that is already in the table breaks it, so Postgres did not add it.** Repair
that row and try again, or add the rule for new rows now and repair the old ones later.

```sql setup
CREATE TABLE products (id integer PRIMARY KEY, price integer);
INSERT INTO products VALUES (1, 250), (2, 0), (3, NULL);
```

```sql fails
ALTER TABLE products ADD CONSTRAINT price_positive CHECK (price > 0);
```

## Find the rows

The message says "some row" and not which one. Put your condition in brackets and turn it around:

```sql works
SELECT id, price FROM products WHERE NOT (price > 0);
```

Product 3 has no price and is not in the list. That is right: a rule is only broken when its answer is false, and
for an empty value the answer is unknown. If every product needs a price, you need `NOT NULL` as well.

## Protect new rows today

`NOT VALID` adds the rule without looking at the old rows:

```sql works
ALTER TABLE products ADD CONSTRAINT price_positive CHECK (price > 0) NOT VALID;
```

From now on nobody can add a product for nothing. Once the old ones are repaired, check them:

```sql fails
ALTER TABLE products VALIDATE CONSTRAINT price_positive;
```

Still one left. After the repair it works:

```sql works
UPDATE products SET price = 1 WHERE id = 2;
ALTER TABLE products VALIDATE CONSTRAINT price_positive;
```

While old rows still break the rule, you cannot update them either, not even in another column. So do not leave them
for long.

`VALIDATE` also lets reads and writes go on, which a plain `ADD CONSTRAINT` does not.
[We measured both on 10 million rows](/answers/postgres/add-check-constraint).

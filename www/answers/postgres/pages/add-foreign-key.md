---
title: Add a foreign key to a big Postgres table with a shorter write lock
description: ADD FOREIGN KEY blocks writes to both tables during the scan. Commit NOT VALID before the scan to let writes continue during validation. Tested on 10 million rows.
change: Add a foreign key
compare: fk-direct, fk-not-valid
related: add-check-constraint, create-index, add-unique-constraint
---
**Adding a foreign key blocks writes to two tables, not one.** On 10 million rows writes to `orders`
waited {{write fk-direct}} while Postgres checked every row. Add the key with `NOT VALID` and validate
it afterwards. Our longest write took {{write fk-not-valid}}.

{{chart fk-direct fk-not-valid}}

## What we measured

{{measured fk-direct fk-not-valid}}

## Why it blocks

{{sql fk-direct}}

{{lock fk-direct}}

That lock lets `SELECT` through and stops `INSERT`, `UPDATE` and `DELETE`. People often forget the second
table. While you add a key to `orders`, nobody can sign up as a new customer either.

## Release the write lock before checking old orders

{{steps fk-not-valid}}

After step 1 the key already works for new rows. You cannot insert an order for a customer who does not
exist, and you cannot delete a customer who has a new order. Only the old rows are unchecked.

Run the two steps in two transactions. In one transaction the lock of step 1 stays until step 2 is done.

## If a row points at nothing

{{refused fk-orphan}}

Postgres stops at the first missing customer with SQLSTATE `{{code fk-orphan}}`. This query finds orders
with a customer ID that does not match any customer:

```sql
SELECT o.id, o.customer_id
FROM orders o
LEFT JOIN customers c
  ON c.id = o.customer_id
WHERE c.id IS NULL
  AND o.customer_id
      IS NOT NULL;
```

With `NOT VALID`, the key goes in although such rows exist, and only `VALIDATE` fails. So you can stop new
bad rows today and repair the old ones tomorrow.

## Give the column an index

The key needs an existing unique key or suitable unique index on `customers.id`. It does not create
an index on `orders.customer_id`. Without one, deleting a customer with no orders can require a scan
of all orders. If the index is missing, build it first,
[with `CONCURRENTLY`](/answers/postgres/create-index).

## Partitioned tables

Postgres 17 and older refuse a `NOT VALID` foreign key on a partitioned table. There you have to add the
key to each partition first, or upgrade.

## Which tables did the key connect?

```sql
SELECT confrelid::regclass
         AS parent,
       convalidated
FROM pg_constraint
WHERE conrelid =
      'orders'::regclass
  AND conname =
      'orders_customer_fk'
  AND contype = 'f';
```

Expect `customers` and `true` after step 2. This tells you which table the key points to and whether
Postgres validated it. If the flag is `false`, use the join above to find unmatched IDs. Restore the
missing customers or correct the IDs, then repeat validation.

## Does every order have a customer?

In our test table, yes. We defined `orders.customer_id` as `NOT NULL`, so every order needs an ID.
The validated foreign key makes sure each non-null ID matches a row in `customers`.

If your column allows nulls, an order with no customer ID passes validation. The join above skips
those orders too. Count them separately:

```sql
SELECT count(*) FROM orders
WHERE customer_id IS NULL;
```

A count of zero only describes the rows you have now. If every order must have a customer, fill any
missing IDs and [set NOT NULL](/answers/postgres/set-not-null) as well as keeping the foreign key.

## Find out before you merge

A small test may miss an order whose customer was deleted. Antifailure adds your foreign key on a
[masked copy of your database](/docs/concepts/masking). Masking keeps keys that match matching, so an
order without a customer shows up there as it would in production.

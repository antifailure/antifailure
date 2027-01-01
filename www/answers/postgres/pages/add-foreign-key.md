---
title: Add a foreign key to a big Postgres table without blocking writes
description: ADD FOREIGN KEY blocks writes to both tables while it checks every row. NOT VALID and then VALIDATE does not. Measured on 10 million rows.
change: Add a foreign key
compare: fk-direct, fk-not-valid
related: add-check-constraint, create-index, add-unique-constraint
---
**Adding a foreign key blocks writes to two tables, not one.** On 10 million rows writes to `orders`
waited {{write fk-direct}} while Postgres checked every row. Add the key with `NOT VALID` and validate
it afterwards, and no write waited longer than {{write fk-not-valid}}.

{{chart fk-direct fk-not-valid}}

## What we measured

{{measured fk-direct fk-not-valid}}

## Why it blocks

{{sql fk-direct}}

{{lock fk-direct}}

That lock lets `SELECT` through and stops `INSERT`, `UPDATE` and `DELETE`. People often forget the second
table. While you add a key to `orders`, nobody can sign up as a new customer either.

## The two steps that do not

{{steps fk-not-valid}}

After step 1 the key already works for new rows. You cannot insert an order for a customer who does not
exist, and you cannot delete a customer who has a new order. Only the old rows are unchecked.

Run the two steps in two transactions. In one transaction the lock of step 1 stays until step 2 is done.

## If a row points at nothing

{{refused fk-orphan}}

Postgres names the first one it finds and stops, with SQLSTATE `{{code fk-orphan}}`. This query finds all
of them:

```sql
SELECT o.id, o.customer_id
FROM orders o
LEFT JOIN customers c ON c.id = o.customer_id
WHERE c.id IS NULL AND o.customer_id IS NOT NULL;
```

With `NOT VALID`, the key goes in although such rows exist, and only `VALIDATE` fails. So you can stop new
bad rows today and repair the old ones tomorrow.

## Give the column an index

Postgres makes an index for the column that the key points at, but not for `orders.customer_id`. Without
one, each `DELETE` of a customer reads all of `orders`. Build it first,
[with `CONCURRENTLY`](/answers/postgres/create-index).

## Partitioned tables

Postgres 17 and older refuse a `NOT VALID` foreign key on a partitioned table. There you have to add the
key to each partition first, or upgrade.

## Find out before you merge

Orphans are in real data, not in test data. Antifailure adds your foreign key on a
[masked copy of your database](/docs/concepts/masking). Masking keeps keys that match matching, so an
order without a customer shows up there as it would in production.

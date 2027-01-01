---
title: policy "own_orders" for table "orders" already exists
description: CREATE POLICY has no OR REPLACE and no IF NOT EXISTS. How to change a policy without a moment in which nobody sees a row.
message: policy "%s" for table "%s" already exists
kind: migration
related: trigger-or-policy-does-not-exist, trigger-already-exists
---
**The table has a policy with this name, and `CREATE POLICY` can neither replace nor skip it.** Change the old one with
`ALTER POLICY`, or drop it and create it again in one transaction.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, customer text, total integer);
INSERT INTO orders VALUES (1, 'ada', 20), (2, 'grace', 35);
ALTER TABLE orders ENABLE ROW LEVEL SECURITY;
CREATE POLICY own_orders ON orders FOR SELECT USING (customer = current_user);
```

```sql fails
CREATE POLICY own_orders ON orders FOR SELECT
  USING (customer = current_setting('app.customer', true));
```

## See what is there

```sql works
SELECT policyname, cmd, roles, qual FROM pg_policies WHERE tablename = 'orders';
```

## Only the condition changed

```sql works
ALTER POLICY own_orders ON orders
  USING (customer = current_setting('app.customer', true));
```

`ALTER POLICY` can change the condition, the roles and the name. It cannot turn a policy for `SELECT` into one for
`UPDATE`.

## Everything changed

```sql works
BEGIN;
DROP POLICY IF EXISTS own_orders ON orders;
CREATE POLICY own_orders ON orders FOR ALL
  USING (customer = current_setting('app.customer', true));
COMMIT;
```

The transaction is important. A table with row level security and no policy shows nobody a row, except the owner and
those who are above the rules. Without `BEGIN` and `COMMIT`, a query between the two statements gets an empty answer and
no error.

## Do not add a second one next to it

A new name also gets rid of the message, but it does something else. Two policies are joined with `OR`, so a row is
visible when one of them allows it. If the old one was too wide, it still is. If you meant both to hold, write
`AS RESTRICTIVE` for the second one.

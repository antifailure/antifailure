---
title: cannot change return type of existing function
description: CREATE OR REPLACE FUNCTION can change the body, but not the result or a parameter name, and it cannot take a default away. What to do when something uses it.
message: cannot change return type of existing function | cannot change name of input parameter "%s" | cannot remove parameter defaults from existing function
kind: migration
related: function-already-exists-with-same-argument-types, cannot-drop-columns-from-view, cannot-drop-because-other-objects-depend-on-it
---
**`CREATE OR REPLACE FUNCTION` changes the code of a function, but not how it looks from the outside.** For another result, another parameter
name or one default less, drop the function first. Do both in one transaction.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, customer text, total integer);
INSERT INTO orders VALUES (1, 'ada', 20), (2, 'ada', 35);
CREATE FUNCTION total_of(customer_name text, min_total integer DEFAULT 0) RETURNS integer LANGUAGE sql AS
  'SELECT sum(total)::integer FROM orders WHERE customer = customer_name AND total >= min_total';
```

```sql fails
CREATE OR REPLACE FUNCTION total_of(customer_name text, min_total integer DEFAULT 0) RETURNS bigint LANGUAGE sql AS
  'SELECT sum(total) FROM orders WHERE customer = customer_name AND total >= min_total';
```

A new name for a parameter could break a call such as `total_of(customer_name => 'ada')`, so that is refused as well:

```sql fails
CREATE OR REPLACE FUNCTION total_of(customer text, min_total integer DEFAULT 0) RETURNS integer LANGUAGE sql AS
  'SELECT sum(total)::integer FROM orders o WHERE o.customer = $1 AND total >= $2';
```

And a call that leaves out the second value needs the default:

```sql fails
CREATE OR REPLACE FUNCTION total_of(customer_name text, min_total integer) RETURNS integer LANGUAGE sql AS
  'SELECT sum(total)::integer FROM orders WHERE customer = customer_name AND total >= min_total';
```

## Drop and create

The hint contains the exact `DROP`, with the types of the parameters. Use it like that:

```sql works
BEGIN;
DROP FUNCTION total_of(text, integer);
CREATE FUNCTION total_of(customer_name text, min_total integer DEFAULT 0) RETURNS bigint LANGUAGE sql AS
  'SELECT sum(total) FROM orders WHERE customer = customer_name AND total >= min_total';
COMMIT;
SELECT total_of('ada');
```

Rights that you gave with `GRANT EXECUTE` are gone after this, and so is a `REVOKE`. Everybody may run a new function until you take that right from `PUBLIC`. Set both again in the same transaction.

## Something uses the function

A view, a trigger or a policy can depend on it, and then the `DROP` is refused. Do not reach for `CASCADE`. It deletes the view, the trigger or the policy together with the function. Give the new function a new name, move the users over one by one, and drop the old one at the end:

```sql works
CREATE FUNCTION total_of_v2(customer_name text) RETURNS numeric LANGUAGE sql AS
  'SELECT sum(total) FROM orders WHERE customer = customer_name';
```

That is also the safe way when an old version of your app still calls the function during a deploy.

## RETURNS TABLE

A function that returns a table has its columns as a part of the result. So one more column in `RETURNS TABLE` is a new return type,
and you get this error for a change that looks harmless.

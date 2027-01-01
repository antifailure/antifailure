---
title: permission denied for function refund
description: Normally everybody may run a function, so somebody took that right away. How to give it back to one role, and what SECURITY DEFINER changes.
message: permission denied for function %s | permission denied for procedure %s
kind: access
related: permission-denied-for-table, cannot-change-return-type-of-existing-function
---
**Everybody may run a new function by default, so here somebody took the right away, or it is one that Postgres itself keeps closed.** Find out why before you give it back. Then grant `EXECUTE` to the one role that needs it, not
to everybody.

```sql setup
CREATE ROLE app;
CREATE ROLE support;
CREATE TABLE orders (id integer PRIMARY KEY, status text);
INSERT INTO orders VALUES (1, 'paid');
CREATE FUNCTION refund(order_id integer) RETURNS void LANGUAGE sql SECURITY DEFINER
  SET search_path = public, pg_temp
  AS 'UPDATE orders SET status = ''refunded'' WHERE id = order_id';
REVOKE EXECUTE ON FUNCTION refund(integer) FROM PUBLIC;
SET ROLE app;
```

```sql fails
SELECT refund(1);
```

```sql works
RESET ROLE;
GRANT EXECUTE ON FUNCTION refund(integer) TO support;
SET ROLE support;
SELECT refund(1);
```

`support` has no right on the table `orders` at all. `refund` still changed it, because it is `SECURITY DEFINER`. It works with the rights of its owner. That is why it must not be open to everybody.

For a procedure the message has that word, and the fix is `GRANT EXECUTE ON PROCEDURE`:

```sql setup
RESET ROLE;
CREATE PROCEDURE close_month() LANGUAGE sql AS 'DELETE FROM orders WHERE false';
REVOKE EXECUTE ON PROCEDURE close_month() FROM PUBLIC;
SET ROLE support;
```

```sql fails
CALL close_month();
```

## After a migration

`CREATE OR REPLACE` keeps the rights. `DROP` and `CREATE` do not. The new function is open to everybody again, and no error tells you:

```sql works
RESET ROLE;
DROP FUNCTION refund(integer);
CREATE FUNCTION refund(order_id integer) RETURNS void LANGUAGE sql SECURITY DEFINER
  SET search_path = public, pg_temp
  AS 'UPDATE orders SET status = ''refunded'' WHERE id = order_id';
SELECT has_function_privilege('app', 'refund(integer)', 'EXECUTE') AS app_may_run_it;
```

So put the `REVOKE` and the `GRANT` into the same migration and the same transaction:

```sql works
BEGIN;
REVOKE EXECUTE ON FUNCTION refund(integer) FROM PUBLIC;
GRANT EXECUTE ON FUNCTION refund(integer) TO support;
COMMIT;
```

## It names a function that you did not call

A view or the default of a column can call it for you. Some built in functions are also closed to normal roles, such as those that read files:

```sql setup
SET ROLE app;
```

```sql fails
SELECT pg_read_file('/etc/hostname');
```

```sql works
RESET ROLE;
SELECT proname, proacl FROM pg_proc WHERE proname = 'refund';
```

---
title: SAVEPOINT can only be used in transaction blocks
description: The statement only makes sense after BEGIN, and there is no open transaction. Also for LOCK TABLE and DECLARE CURSOR, and the silent SET LOCAL.
message: %s can only be used in transaction blocks
kind: query
related: savepoint-does-not-exist, cannot-run-inside-a-transaction-block
---
**There is no open transaction, and without one this statement would have no effect. Send `BEGIN` first, on the same
connection.** A lock, a savepoint and a cursor all end with the transaction. Without `BEGIN` that is right after the statement.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, total integer);
INSERT INTO orders VALUES (1, 20), (2, 35);
```

```sql fails
SAVEPOINT before_import;
```

```sql fails
LOCK TABLE orders IN SHARE MODE;
```

```sql fails
DECLARE all_orders CURSOR FOR SELECT * FROM orders;
```

```sql works
BEGIN;
LOCK TABLE orders IN SHARE MODE;
SAVEPOINT before_import;
INSERT INTO orders VALUES (3, 50);
ROLLBACK TO SAVEPOINT before_import;
COMMIT;
SELECT count(*) FROM orders;
```

## You did send BEGIN

Then it went somewhere else, or the transaction has ended since:

- `BEGIN` and this statement ran on two connections of a pool. Take one connection and use it for all of them.
- A `COMMIT` or `ROLLBACK` came in between, maybe in a helper function.
- The library commits after each statement until you turn that off.

## A cursor without a transaction

`WITH HOLD` keeps the cursor after the transaction. Postgres stores the whole answer for that, so close it when you
are done:

```sql works
DECLARE all_orders CURSOR WITH HOLD FOR SELECT * FROM orders ORDER BY id;
FETCH 1 FROM all_orders;
CLOSE all_orders;
```

## SET LOCAL does not stop you

For `SET LOCAL` the same mistake gives only a warning, and the setting is not used:

```sql works
SET LOCAL statement_timeout = '2s';
SHOW statement_timeout;
```

That is easy to miss in a migration. You think that a `lock_timeout` protects you, and there is none.

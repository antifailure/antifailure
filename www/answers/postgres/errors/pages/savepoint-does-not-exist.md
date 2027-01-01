---
title: savepoint "before_try" does not exist
description: The savepoint was released, rolled back with an earlier one, or its transaction is over. How to keep the names in order.
message: savepoint "%s" does not exist
kind: query
related: current-transaction-is-aborted, can-only-be-used-in-transaction-blocks
---
**This transaction has no savepoint with this name any more. It was released, or a rollback to an earlier one removed
it.** The error also breaks the transaction, but you can still go back to a savepoint that exists.

```sql setup
CREATE TABLE orders (id integer PRIMARY KEY, total integer);
```

`RELEASE` keeps the work and forgets the name:

```sql fails
BEGIN;
SAVEPOINT before_try;
INSERT INTO orders VALUES (1, 20);
RELEASE SAVEPOINT before_try;
ROLLBACK TO SAVEPOINT before_try;
```

```sql works
ROLLBACK;
```

## An earlier savepoint takes the later ones with it

```sql fails
BEGIN;
SAVEPOINT first;
INSERT INTO orders VALUES (1, 20);
SAVEPOINT second;
INSERT INTO orders VALUES (2, 35);
ROLLBACK TO SAVEPOINT first;
ROLLBACK TO SAVEPOINT second;
```

`first` itself is still there after a rollback to it. So the transaction can be saved:

```sql works
ROLLBACK TO SAVEPOINT first;
INSERT INTO orders VALUES (3, 50);
COMMIT;
SELECT id, total FROM orders;
```

## The right order

One savepoint for each try. Release it when the try worked, and roll back to it when it failed. After a release you cannot roll back to it any more. The other
order is fine: a savepoint is still there after the rollback, and you can release it then:

```sql works
BEGIN;
SAVEPOINT try_1;
INSERT INTO orders VALUES (4, 10);
RELEASE SAVEPOINT try_1;
SAVEPOINT try_2;
INSERT INTO orders VALUES (5, 15);
ROLLBACK TO SAVEPOINT try_2;
COMMIT;
```

## When a library makes them

Most libraries turn a transaction inside a transaction into a savepoint. The error then means that the two were closed in
the wrong order. Often two pieces of code run at the same time on one connection, and each believes that the
savepoint is its own. Give each of them a connection, or let one wait for the other.

A plain `COMMIT` or `ROLLBACK` that you send past the library ends the transaction with all its savepoints. The library does
not know that and asks for them later.

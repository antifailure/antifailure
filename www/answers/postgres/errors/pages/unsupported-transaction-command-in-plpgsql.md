---
title: unsupported transaction command in PL/pgSQL
description: SAVEPOINT, ROLLBACK TO and START TRANSACTION do not exist in PL/pgSQL. A block with EXCEPTION does the job of a savepoint. Before and after.
message: unsupported transaction command in PL/pgSQL | EXECUTE of transaction commands is not implemented
kind: query
related: cannot-commit-while-a-subtransaction-is-active, invalid-transaction-termination, current-transaction-is-aborted
---
**PL/pgSQL knows only `COMMIT` and `ROLLBACK`, and those only in procedures and `DO` blocks. `SAVEPOINT`, `ROLLBACK TO` and `START TRANSACTION` are refused.** `ROLLBACK TO` gives a plain syntax error at `TO`. To undo a part of the work, use a block with `EXCEPTION`.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
INSERT INTO users VALUES (1, 'Ada');
```

```sql fails
DO $$
BEGIN
  SAVEPOINT before_insert;
  INSERT INTO users VALUES (1, 'Grace');
END $$;
```

A block with `EXCEPTION` sets a savepoint at its `BEGIN`, and goes back to it when there is an error:

```sql works
DO $$
BEGIN
  INSERT INTO users VALUES (2, 'Grace');
  BEGIN
    INSERT INTO users VALUES (1, 'Alan');
  EXCEPTION WHEN unique_violation THEN
    RAISE NOTICE 'number 1 is taken';
  END;
END $$;
SELECT * FROM users ORDER BY id;
```

The first insert is still there. Only the inner block was undone.

Such a block costs something each time, so do not put one around every row of a million if `ON CONFLICT DO NOTHING` would do.

## BEGIN is another word here

In plain SQL, `BEGIN` starts a transaction. In PL/pgSQL it starts a block and has no semicolon. There is no need for a command that starts a transaction. After `COMMIT`, the next one begins by itself.

## EXECUTE is no way around it

```sql fails
DO $$
BEGIN
  EXECUTE 'COMMIT';
END $$;
```

Without the quotes and the `EXECUTE`, it works in a `DO` block:

```sql works
DO $$
BEGIN
  INSERT INTO users VALUES (3, 'Alan');
  COMMIT;
  RAISE NOTICE 'saved';
END $$;
```

If you move code over from Oracle, `AUTONOMOUS_TRANSACTION` has no counterpart either. A log entry that should survive an error has to be written by the app, or over a second connection.

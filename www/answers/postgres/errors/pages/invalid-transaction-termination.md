---
title: invalid transaction termination
description: COMMIT inside a function or a procedure is not allowed here, because somebody outside has the transaction. Which calls work and what to change.
message: invalid transaction termination
kind: query
related: cannot-commit-while-a-subtransaction-is-active, unsupported-transaction-command-in-plpgsql, current-transaction-is-aborted
---
**A `COMMIT` or `ROLLBACK` ran in a place where the code does not own the transaction. A function never does, and a procedure only does when it is called with `CALL`, outside of a transaction block.** Make it a procedure, and call
it without `BEGIN` around it.

```sql setup
CREATE TABLE logs (id integer);
INSERT INTO logs SELECT * FROM generate_series(1, 5);
```

```sql fails
CREATE FUNCTION clean_logs() RETURNS void LANGUAGE plpgsql AS $$
BEGIN
  DELETE FROM logs WHERE id < 3;
  COMMIT;
END $$;
SELECT clean_logs();
```

```sql works
CREATE PROCEDURE clean_in_parts() LANGUAGE plpgsql AS $$
BEGIN
  LOOP
    DELETE FROM logs WHERE id IN (SELECT id FROM logs LIMIT 2);
    EXIT WHEN NOT FOUND;
    COMMIT;
  END LOOP;
END $$;
CALL clean_in_parts();
SELECT count(*) FROM logs;
```

## The procedure works in psql and not in the app

Then the app has opened a transaction before the `CALL`. Many drivers and frameworks do that for you:

```sql setup
INSERT INTO logs SELECT * FROM generate_series(1, 5);
```

```sql fails
BEGIN;
CALL clean_in_parts();
```

```sql works
ROLLBACK;
```

Look for a switch with the name autocommit, and turn it on for this one call. In a migration tool, look for the option that runs a file without a transaction.

## Procedures that call each other

`CALL` inside a procedure is fine. But if there is a function in the middle, the right to commit ends there. The same happens when the procedure is `SECURITY DEFINER` or has a `SET` of its own:

```sql fails
CREATE PROCEDURE with_setting() LANGUAGE plpgsql SET search_path = public AS $$
BEGIN
  COMMIT;
END $$;
CALL with_setting();
```

Do you need the commit at all? If you only want all or nothing, leave it out. A function already runs as a whole or not at all. Commits are for long work in small parts, so that locks do not stay until the end.

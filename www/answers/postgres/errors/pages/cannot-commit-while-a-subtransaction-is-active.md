---
title: cannot commit while a subtransaction is active
description: A COMMIT stands in a block that has an EXCEPTION part. How to move it out, so that each round of a loop is saved and errors are still caught.
message: cannot commit while a subtransaction is active | cannot roll back while a subtransaction is active
kind: query
related: invalid-transaction-termination, unsupported-transaction-command-in-plpgsql, current-transaction-is-aborted
---
**A block with `EXCEPTION` runs in a small transaction of its own, so that it can be undone. There is no `COMMIT` in the middle of that.** Put the `COMMIT` after the `END` of this block.

```sql setup
CREATE TABLE jobs (id integer PRIMARY KEY, value text, result integer);
INSERT INTO jobs VALUES (1, '10'), (2, '20'), (3, '30');
```

```sql fails
CREATE PROCEDURE run_jobs() LANGUAGE plpgsql AS $$
BEGIN
  UPDATE jobs SET result = value::integer;
  COMMIT;
EXCEPTION WHEN OTHERS THEN
  RAISE;
END $$;
CALL run_jobs();
```

## One block inside, the commit outside

This is the pattern for a loop that saves each round and goes on after a mistake:

```sql works
UPDATE jobs SET value = 'ten' WHERE id = 2;
CREATE OR REPLACE PROCEDURE run_jobs() LANGUAGE plpgsql AS $$
DECLARE job record;
BEGIN
  FOR job IN SELECT * FROM jobs ORDER BY id LOOP
    BEGIN
      UPDATE jobs SET result = value::integer WHERE id = job.id;
    EXCEPTION WHEN invalid_text_representation THEN
      RAISE NOTICE 'job % failed: %', job.id, SQLERRM;
    END;
    COMMIT;
  END LOOP;
END $$;
CALL run_jobs();
SELECT * FROM jobs ORDER BY id;
```

Job 2 failed, and only its own work was undone. The two others are saved.

## The exception block already rolls back

People often want a `ROLLBACK` in the handler. In the handler, the changes of the block are gone already, and you need nothing for it:

```sql works
DO $$
BEGIN
  BEGIN
    DELETE FROM jobs;
    RAISE EXCEPTION 'stop';
  EXCEPTION WHEN OTHERS THEN
    RAISE NOTICE 'jobs left: %', (SELECT count(*) FROM jobs);
  END;
END $$;
```

In the part above the word `EXCEPTION`, a `ROLLBACK` gives the second message:

```sql fails
DO $$
BEGIN
  ROLLBACK;
EXCEPTION WHEN OTHERS THEN
  RAISE;
END $$;
```

Do not write `WHEN OTHERS` without a `RAISE` or a notice. Then this very error disappears too, and the procedure looks as if it had worked.

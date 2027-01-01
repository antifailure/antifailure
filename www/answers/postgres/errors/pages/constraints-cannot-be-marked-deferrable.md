---
title: CHECK constraints cannot be marked DEFERRABLE
description: Only UNIQUE, PRIMARY KEY, EXCLUDE and foreign keys can wait until COMMIT. For a check at the end of a transaction, use a constraint trigger.
message: %s constraints cannot be marked DEFERRABLE
kind: migration
related: constraints-cannot-be-marked-not-valid, check-constraint-is-violated-by-some-row, cannot-use-subquery-in-check-constraint
---
**A `CHECK` is always tested at once, for each row. It cannot wait until the end of the transaction.** If the rule may be broken for a moment in between, use a
constraint trigger, which can wait.

```sql setup
CREATE TABLE entries (transfer integer, account text, amount integer);
```

Say the amounts of a transfer have to add up to zero. That cannot be true after the first of two inserts:

```sql fails
ALTER TABLE entries ADD CONSTRAINT not_zero CHECK (amount <> 0) DEFERRABLE INITIALLY DEFERRED;
```

This rule is about one row, and one row can be right from the start. So just leave the word out:

```sql works
ALTER TABLE entries ADD CONSTRAINT not_zero CHECK (amount <> 0);
```

## A rule about several rows

Here waiting makes sense, and a `CHECK` could not see the other rows anyway:

```sql works
CREATE FUNCTION transfer_adds_up() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF (SELECT sum(amount) FROM entries WHERE transfer = new.transfer) <> 0 THEN
    RAISE EXCEPTION 'transfer % does not add up to zero', new.transfer;
  END IF;
  RETURN NULL;
END $$;
CREATE CONSTRAINT TRIGGER transfer_adds_up AFTER INSERT OR UPDATE ON entries
DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION transfer_adds_up();
```

```sql works
BEGIN;
INSERT INTO entries VALUES (1, 'savings', -50);
INSERT INTO entries VALUES (1, 'daily', 50);
COMMIT;
SELECT * FROM entries;
```

The trigger waited until `COMMIT`. If the second half is missing, the first `INSERT` still says
nothing, and the error "transfer 2 does not add up to zero" comes from `COMMIT`. Many programs do not expect an error from `COMMIT`, so check that yours looks at it. This version does not look at deletes, nor at the old transfer
when an update moves an entry to another one.

## Which rules can wait

`UNIQUE`, `PRIMARY KEY`, `EXCLUDE` and foreign keys can. Postgres does not do it unless you ask for it. A foreign key can be changed later with `ALTER CONSTRAINT`, the others have to be made again. A foreign key that waits is what you need for two
rows that point at each other.

A `UNIQUE` that can wait has a price. `ON CONFLICT` does not work with it, and a foreign key cannot point at it.

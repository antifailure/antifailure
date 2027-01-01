---
title: cannot change owner of sequence "orders_id_seq"
description: The sequence belongs to a column, so its owner and schema follow the table. Change the table, or cut the link first.
message: cannot change owner of sequence "%s" | cannot move an owned sequence into another schema
kind: access
related: must-be-owner-of-table, permission-denied-for-sequence
---
**This sequence belongs to a column, so it always has the owner and the schema of the table.** Change the table, and the
sequence comes along. You do not need a statement for the sequence.

```sql setup
CREATE ROLE app;
CREATE SCHEMA shop;
CREATE TABLE orders (id serial PRIMARY KEY, total integer);
```

```sql fails
ALTER SEQUENCE orders_id_seq OWNER TO app;
```

```sql fails
ALTER SEQUENCE orders_id_seq SET SCHEMA shop;
```

## Change the table

```sql works
ALTER TABLE orders OWNER TO app;
ALTER TABLE orders SET SCHEMA shop;
SELECT schemaname, sequencename, sequenceowner FROM pg_sequences;
```

## A script that changes everything

A loop over all sequences meets this message at the first `serial` column. Do the tables first. After that only the sequences
that stand alone are left, and you find them like this:

```sql works
CREATE SEQUENCE invoice_numbers;
SELECT c.oid::regclass AS sequence_name
FROM pg_class c
WHERE c.relkind = 'S'
  AND NOT EXISTS (
    SELECT FROM pg_depend d
    WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype IN ('a', 'i')
  );
```

```sql works
ALTER SEQUENCE invoice_numbers OWNER TO app;
```

If all that you want is to hand over everything of one role, `REASSIGN OWNED BY old_role TO app` does it for the current
database without a loop. It also hands over whole databases that belong to this role. For the role that the server was set up with, often
`postgres`, it is refused.

## If the sequence should be on its own

For example, two tables take their numbers from it. Then cut the link to the column:

```sql works
ALTER SEQUENCE shop.orders_id_seq OWNED BY NONE;
ALTER SEQUENCE shop.orders_id_seq OWNER TO postgres;
```

From then on, dropping the table leaves the sequence behind. Also give the owner of the table the right to use it, or
the next insert is refused. This does not work for an identity column, whose sequence cannot be separated.

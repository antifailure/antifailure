---
title: cannot update table "logs" because it does not have a replica identity and publishes updates
description: The table is in a publication and has no primary key, so Postgres cannot tell the other side which row changed. Three ways to fix it.
message: cannot update table "%s" because it does not have a replica identity and publishes updates | cannot delete from table "%s" because it does not have a replica identity and publishes deletes
kind: migration
related: violates-not-null-constraint, could-not-create-unique-index
---
**The table is published for logical replication and has no primary key. The other server would not know which row to change, so Postgres refuses the
update.** Give the table a primary key. That is the best repair in nearly every case.

```sql setup
CREATE TABLE logs (id integer NOT NULL, line text);
INSERT INTO logs VALUES (1, 'started'), (2, 'stopped');
CREATE PUBLICATION feed FOR ALL TABLES;
```

```sql fails
UPDATE logs SET line = 'ended' WHERE id = 2;
```

Inserts go on as before, because a new row needs no name. So this can wait unseen until somebody runs the first update or delete:

```sql fails
DELETE FROM logs WHERE id = 1;
```

`FOR ALL TABLES` also takes every table that is made later. Tools that copy your data to another place often set it up like that, and then a new
table without a key breaks the app and not the tool.

## Give it a primary key

```sql works
ALTER TABLE logs ADD PRIMARY KEY (id);
UPDATE logs SET line = 'ended' WHERE id = 2;
```

On a big table, `ADD PRIMARY KEY` locks out reads and writes while it builds the index.
[Build the index first](/answers/postgres/errors/constraints-cannot-be-marked-not-valid) in that case.

## Or name a unique index

The columns have to be `NOT NULL`:

```sql works
CREATE TABLE visits (token text NOT NULL, page text);
CREATE UNIQUE INDEX visits_token ON visits (token);
ALTER TABLE visits REPLICA IDENTITY USING INDEX visits_token;
DELETE FROM visits WHERE token = 'x';
```

## Or send the whole row

```sql works
CREATE TABLE raw_lines (line text);
ALTER TABLE raw_lines REPLICA IDENTITY FULL;
DELETE FROM raw_lines WHERE line = 'x';
```

This needs no key, but every update and delete writes the complete old row to the log, and the other side may have to search for it. Keep it for small tables.

## Find all tables without a key

```sql works
SELECT c.oid::regclass AS table_name FROM pg_class c
WHERE c.relkind = 'r' AND c.relnamespace = 'public'::regnamespace
  AND (c.relreplident = 'n' OR c.relreplident = 'd'
       AND NOT EXISTS (SELECT FROM pg_index i WHERE i.indrelid = c.oid AND i.indisprimary));
```

No rows means that no table in `public` is left in this state. If you have other schemas, ask for them too.

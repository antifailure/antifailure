---
title: cannot insert into column "full_name" of view "people"
description: The view can be written to, but not this column, because it is calculated. How to see which columns are writable, and how an app should save.
message: cannot insert into column "%s" of view "%s" | cannot update column "%s" of view "%s"
kind: query
related: cannot-insert-into-view, cannot-insert-a-non-default-value, column-of-relation-does-not-exist
---
**This column of the view is worked out from other columns, and Postgres cannot work backwards.** Leave it out of the insert or
update, and write the columns that it is made of.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, first_name text, last_name text);
CREATE VIEW people AS
SELECT id, first_name, last_name, first_name || ' ' || last_name AS full_name FROM users;
```

```sql fails
INSERT INTO people (id, full_name) VALUES (1, 'Ada Lovelace');
```

Where does the first name end? For most calculations there is no way back.

```sql works
INSERT INTO people (id, first_name, last_name) VALUES (1, 'Ada', 'Lovelace');
SELECT * FROM people;
```

```sql fails
UPDATE people SET full_name = 'Ada King' WHERE id = 1;
```

```sql works
UPDATE people SET last_name = 'King' WHERE id = 1;
SELECT full_name FROM people;
```

## Ask which columns can be written

```sql works
SELECT column_name, is_updatable FROM information_schema.columns
WHERE table_name = 'people' ORDER BY ordinal_position;
```

An ORM that treats the view as a table wants to write all columns. Tell it that the ones with `NO` are read only.

## After a migration

This error is typical when a view takes the place of a table, so that an old version of the app can go on. A column that was moved or
turned into another type is now an expression in the view, and the first write of the old app fails. Reads go well, so a test that only
reads does not find it.

A plain rename is fine, because `last_name AS surname` is still the same column:

```sql works
CREATE VIEW people_v2 AS SELECT id, first_name, last_name AS surname FROM users;
UPDATE people_v2 SET surname = 'Lovelace' WHERE id = 1 RETURNING *;
```

For anything else, an `INSTEAD OF` trigger can take the row apart and write it where it belongs.

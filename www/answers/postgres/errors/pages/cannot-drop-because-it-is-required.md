---
title: cannot drop index users_email_key because constraint users_email_key on table users requires it
description: The index or sequence is a part of something else, so it cannot go alone. Which statement removes it, and why CASCADE does not help.
message: cannot drop %s because %s requires it
kind: migration
related: cannot-drop-because-other-objects-depend-on-it, constraint-does-not-exist, extension-already-exists
---
**What you want to drop is an inner part of something else, here the index of a `UNIQUE` constraint.** Drop the thing that
owns it. The hint names it, but read it as a question: the rule goes away together with the index.

```sql setup
CREATE TABLE users (id integer GENERATED ALWAYS AS IDENTITY PRIMARY KEY, email text UNIQUE);
```

```sql fails
DROP INDEX users_email_key;
```

`CASCADE` changes nothing here. It removes things that need the index, not the thing that the index belongs to:

```sql fails
DROP INDEX users_email_key CASCADE;
```

```sql works
ALTER TABLE users DROP CONSTRAINT users_email_key;
```

After this the table accepts the same address twice. If you only wanted a fresh index, because the old one had grown, do
not drop it at all:

```sql works
REINDEX TABLE CONCURRENTLY users;
```

Without `CONCURRENTLY`, nobody can write to the table until it is done, and reads that need the index wait as well.

## The sequence of an identity column

```sql fails
DROP SEQUENCE users_id_seq;
```

Do not follow the hint here. Dropping the column `id` would remove the sequence, but all the numbers in it as well.
Take away the numbering instead:

```sql works
ALTER TABLE users ALTER COLUMN id DROP IDENTITY;
```

The sequence goes, and the column and its values stay. New rows then need an `id` from somewhere else.

A `serial` column gives a different message, that other objects depend on the sequence, because there the default of the
column uses it.

## Swap the index without losing the rule

You can build a new unique index next to the old one and give it to the constraint. Then the table is protected all the
time:

```sql setup
ALTER TABLE users ADD CONSTRAINT users_email_key UNIQUE (email);
```

```sql works
CREATE UNIQUE INDEX CONCURRENTLY users_email_new ON users (email);
ALTER TABLE users
  DROP CONSTRAINT users_email_key,
  ADD CONSTRAINT users_email_key UNIQUE USING INDEX users_email_new;
```

The notice says that the index gets the name of the constraint. If a foreign key of another table uses the constraint, the
`DROP` is refused, so change that key first.

---
title: UNIQUE constraints cannot be marked NOT VALID
description: NOT VALID works for CHECK and foreign keys, not for UNIQUE or PRIMARY KEY. How to add those to a big table without a long stop.
message: %s constraints cannot be marked NOT VALID
kind: migration
related: cannot-make-a-constraint-from-this-index, could-not-create-unique-index, check-constraint-is-violated-by-some-row, constraints-cannot-be-marked-deferrable
---
**`NOT VALID` means "do not look at the old rows yet", and a unique rule cannot do without them: it lives in an index that has to hold every row.** Build the index
with `CONCURRENTLY` first, and turn it into the constraint afterwards.

```sql setup
CREATE TABLE users (id integer NOT NULL, email text);
INSERT INTO users SELECT n, 'user' || n || '@example.com' FROM generate_series(1, 1000) n;
```

```sql fails
ALTER TABLE users ADD CONSTRAINT users_email_key UNIQUE (email) NOT VALID;
```

```sql fails
ALTER TABLE users ADD PRIMARY KEY (id) NOT VALID;
```

## The two steps

The first one takes as long as the table is big, but reads and writes go on. The second one is over in a moment:

```sql works
CREATE UNIQUE INDEX CONCURRENTLY users_email_key ON users (email);
ALTER TABLE users ADD CONSTRAINT users_email_key UNIQUE USING INDEX users_email_key;
```

```sql works
CREATE UNIQUE INDEX CONCURRENTLY users_pkey ON users (id);
ALTER TABLE users ADD CONSTRAINT users_pkey PRIMARY KEY USING INDEX users_pkey;
```

For the primary key, `id` should be `NOT NULL` already. If it is not, the second step has to read the whole table to find out, and the table is locked while it does.

`CREATE INDEX CONCURRENTLY` cannot run in a transaction. Many migration tools open one for each file, so look for the setting that turns this off. If the build
breaks off, drop the index that is left before you try again.

[We measured both ways on 10 million rows](/answers/postgres/add-unique-constraint).

## Where NOT VALID is allowed

```sql works
ALTER TABLE users ADD CONSTRAINT email_has_at CHECK (email LIKE '%@%') NOT VALID;
ALTER TABLE users VALIDATE CONSTRAINT email_has_at;
```

Foreign keys can have it as well. Since Postgres 18, so can `NOT NULL`:

```sql works from=18
ALTER TABLE users ADD CONSTRAINT email_there NOT NULL email NOT VALID;
ALTER TABLE users VALIDATE CONSTRAINT email_there;
```

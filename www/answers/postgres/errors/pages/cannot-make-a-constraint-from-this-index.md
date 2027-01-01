---
title: "users_email_idx" is not a unique index
description: ADD CONSTRAINT USING INDEX only takes a plain unique index without condition, expression or special order. Which index fits, and how to build it.
message: "%s" is not a unique index | "%s" is a partial index | index "%s" contains expressions | index "%s" column number %d does not have default sorting behavior
kind: migration
related: constraints-cannot-be-marked-not-valid, could-not-create-unique-index, no-unique-constraint-matching-on-conflict
---
**A constraint can only take over an index that is unique, covers the whole table and uses plain columns in the normal order.** Build such an index next to the
old one, and use that.

```sql setup
CREATE TABLE users (id integer, email text, deleted boolean DEFAULT false);
INSERT INTO users VALUES (1, 'ada@example.com'), (2, 'grace@example.com');
CREATE INDEX users_email_idx ON users (email);
CREATE UNIQUE INDEX users_living_idx ON users (email) WHERE NOT deleted;
CREATE UNIQUE INDEX users_lower_idx ON users (lower(email));
CREATE UNIQUE INDEX users_desc_idx ON users (email DESC);
```

`USING INDEX` exists so that you can build the index without stopping your app, and then turn it into a constraint in a moment. Each of these four misses one
condition:

```sql fails
ALTER TABLE users ADD CONSTRAINT users_email_key UNIQUE USING INDEX users_email_idx;
```

```sql fails
ALTER TABLE users ADD CONSTRAINT users_email_key UNIQUE USING INDEX users_living_idx;
```

```sql fails
ALTER TABLE users ADD CONSTRAINT users_email_key UNIQUE USING INDEX users_lower_idx;
```

```sql fails
ALTER TABLE users ADD CONSTRAINT users_email_key UNIQUE USING INDEX users_desc_idx;
```

This one fits:

```sql works
CREATE UNIQUE INDEX CONCURRENTLY users_email_new ON users (email);
ALTER TABLE users ADD CONSTRAINT users_email_key UNIQUE USING INDEX users_email_new;
```

The notice tells you that the index now has the name of the constraint. The first index does the same work as the new one, so drop it.

## You may not need a constraint

A unique index protects the table just as well without one. The condition and the `lower()` are good reasons to stay with the index. `ON CONFLICT` works with it
too, if you repeat the expression or the condition there. A foreign key can point at columns with a plain unique index as well.

What needs a constraint is `DEFERRABLE`, a primary key and `ON CONFLICT ON CONSTRAINT`.

---
title: trigger functions can only be called as triggers
description: A function with RETURNS trigger was called with SELECT. How to try one out safely, and how to share its code with a normal function.
message: trigger functions can only be called as triggers
kind: query
related: record-has-no-field, record-is-not-assigned-yet, stack-depth-limit-exceeded
---
**A function that `RETURNS trigger` cannot be called with `SELECT` or `PERFORM`. Only a trigger can run it, because `NEW` and `OLD` come from there.** To test it, change a row of its table in a transaction and roll back.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, email text);
CREATE FUNCTION clean_email() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.email := lower(trim(NEW.email));
  RETURN NEW;
END $$;
CREATE TRIGGER clean_email BEFORE INSERT OR UPDATE ON users FOR EACH ROW EXECUTE FUNCTION clean_email();
```

```sql fails
SELECT clean_email();
```

## Try it out

```sql works
BEGIN;
INSERT INTO users VALUES (1, '  Ada@Example.com ') RETURNING email;
ROLLBACK;
```

## Use the same code in both places

Put the work into a normal function, and let the trigger call it:

```sql works
CREATE FUNCTION cleaned(email text) RETURNS text LANGUAGE sql IMMUTABLE AS $$ SELECT lower(trim(email)) $$;
CREATE OR REPLACE FUNCTION clean_email() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.email := cleaned(NEW.email);
  RETURN NEW;
END $$;
SELECT cleaned('  Ada@Example.com ');
```

The normal function can be tested by itself.

## Run it for the old rows

After you add a trigger, the rows that are there already are as they were. An update that changes nothing sends each of them through the trigger:

```sql works
ALTER TABLE users DISABLE TRIGGER clean_email;
INSERT INTO users VALUES (2, 'GRACE@example.com');
ALTER TABLE users ENABLE TRIGGER clean_email;
UPDATE users SET email = email;
SELECT * FROM users;
```

On a big table, do that in parts, for example a few thousand rows at a time. A single update writes every row again and locks all of them until it is done.

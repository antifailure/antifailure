---
title: syntax error at end of input
description: The statement stops before it is complete, often because a value was empty when the SQL was put together. How to find the missing part.
message: syntax error at end of input | syntax error at or near ";"
kind: query
related: syntax-error-at-or-near, unterminated-quoted-string, syntax-error-at-or-near-parameter
---
**The statement ended while Postgres still expected something, so a part at the end is missing.** Often a closing
bracket or a value is not there. In an app, a variable was probably empty when the SQL was put together.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text);
INSERT INTO users VALUES (1, 'Ada');
```

This is what the server gets if the code adds an id to the end of a text, and the id is empty:

```sql fails
SELECT name FROM users WHERE id = ;
```

The server names the `;` here. Without it, and that is how most apps send SQL, there is nothing left to name:

```sql fails
DO $$ BEGIN EXECUTE 'SELECT name FROM users WHERE id = '; END $$;
```

So the two messages have the same cause. An open bracket gives the same result:

```sql fails
DO $$ BEGIN EXECUTE 'INSERT INTO users VALUES (2, ''Grace'''; END $$;
```

## Send the value apart from the SQL

Then an empty value is `NULL`, and the statement stays complete:

```sql works
PREPARE find_user (integer) AS SELECT name FROM users WHERE id = $1;
EXECUTE find_user (1);
EXECUTE find_user (NULL);
```

Every driver can do this with a parameter. It also closes the door to SQL injection, which code that glues SQL
together leaves open.

## In a function

`EXECUTE` inside a function has `USING` for the same purpose:

```sql works
DO $$
DECLARE found_name text;
BEGIN
  EXECUTE 'SELECT name FROM users WHERE id = $1' INTO found_name USING 1;
  RAISE NOTICE 'found %', found_name;
END $$;
```

## In a migration tool

Some tools cut a file into statements at every `;`. A function with `BEGIN ATOMIC` has such signs inside, so the tool
sends only the first piece, and Postgres sees a statement without an end:

```sql fails
DO $$ BEGIN EXECUTE 'CREATE FUNCTION one() RETURNS integer LANGUAGE sql BEGIN ATOMIC SELECT 1;'; END $$;
```

If the body stands between `$$`, the same cut gives `unterminated dollar-quoted string` instead. Look for a setting that
sends the file as a whole.

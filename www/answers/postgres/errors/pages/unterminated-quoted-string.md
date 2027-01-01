---
title: unterminated quoted string at or near
description: A text in the SQL was opened with a single quote and never closed. Usually a value with a quote in it went into the statement. How to send it safely.
message: unterminated quoted string at or near "%s" | unterminated quoted identifier at or near "%s" | unterminated dollar-quoted string at or near "%s"
kind: query
related: syntax-error-at-or-near, syntax-error-at-end-of-input, zero-length-delimited-identifier
---
**A text was opened with a quote and never closed. Look for a value that ends with a quote or with half of a pair.** Send
values as parameters and not as a part of the SQL.

```sql setup
CREATE TABLE users (id integer GENERATED ALWAYS AS IDENTITY, name text);
```

Here the SQL is put together from pieces, as an app might do it:

```sql fails
DO $$
DECLARE given_name text := 'The Players''';
BEGIN
  EXECUTE 'INSERT INTO users (name) VALUES (''' || given_name || ''')';
END $$;
```

`QUERY` shows what came out. The name is `The Players'`. Its quote and the closing one stand side by side, and two
quotes in a row mean one quote inside the text. So the text goes on to the end, and nothing closes it.

With a quote in the middle, as in `O'Brien`, the same code gives another message, `syntax error at or near "Brien"`.

## Take it as a warning

If a name can break the statement, somebody can also write a name that changes it. This is SQL injection. So do not
only repair the one value.

```sql works
DO $$
DECLARE given_name text := 'The Players''';
BEGIN
  EXECUTE 'INSERT INTO users (name) VALUES ($1)' USING given_name;
END $$;
SELECT * FROM users;
```

In an app, use the parameters of your driver. They do the same.

## In SQL that you write by hand

Write the quote twice, or put the text between dollar signs:

```sql works
SELECT 'O''Brien' AS twice, $$O'Brien$$ AS dollars;
```

A backslash does not help. In a normal text it is only a backslash:

```sql works
SELECT 'C:\' AS path;
```

## The other two forms

`unterminated quoted identifier` is the same with a double quote, so a name was not closed.

```sql fails
DO $$ BEGIN EXECUTE 'SELECT name FROM "users'; END $$;
```

`unterminated dollar-quoted string` means that the second `$$` of a function is missing. If it is there in your file,
the migration tool has probably cut the file at a `;` in the middle of the function, and sent only the first half.

```sql fails
DO $do$ BEGIN EXECUTE 'CREATE FUNCTION one() RETURNS integer LANGUAGE sql AS $$ SELECT 1'; END $do$;
```

In `psql` you may see no error at all. It waits for the closing quote, and the prompt changes from `postgres=#` to `postgres'#`.

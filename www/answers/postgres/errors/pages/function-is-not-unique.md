---
title: function find_item(unknown) is not unique
description: Two functions or operators fit equally well, often because the type of a value is not known. How to say the type, and how a migration gets you here.
message: function %s is not unique | operator is not unique: %s
kind: query
related: function-does-not-exist, operator-does-not-exist, could-not-determine-polymorphic-type
---
**There are two or more functions with this name, and all of them fit the call equally well.** Say which type the value
has, for example `'5'::integer`. The word `unknown` in the brackets marks the values that need it.

```sql setup
CREATE TABLE items (id integer PRIMARY KEY, code uuid, name text);
INSERT INTO items VALUES (5, '00000000-0000-0000-0000-000000000005', 'Lamp');
CREATE FUNCTION find_item(wanted integer) RETURNS text LANGUAGE sql AS 'SELECT name FROM items WHERE id = wanted';
CREATE FUNCTION find_item(wanted uuid) RETURNS text LANGUAGE sql AS 'SELECT name FROM items WHERE code = wanted';
```

```sql fails
SELECT find_item('5');
```

A text in quotes has no type of its own. `'5'` could become a number or a uuid, and Postgres does not try them out.

```sql works
SELECT find_item('5'::integer), find_item(5);
```

If one of the functions took `text`, Postgres would have chosen that one, because it prefers text for an unknown value.

## An old version stayed behind

`CREATE OR REPLACE FUNCTION` only replaces a function with the same argument types. If you add an argument, even one with
a default, you get a second function:

```sql setup
CREATE FUNCTION greet(name text) RETURNS text LANGUAGE sql AS $$ SELECT 'Hello ' || name $$;
CREATE OR REPLACE FUNCTION greet(name text, word text DEFAULT 'Hi') RETURNS text LANGUAGE sql AS $$ SELECT word || ' ' || name $$;
```

```sql fails
SELECT greet('Ada');
```

Both fit a call with one text. A cast does not help here. Drop the old one, and name its types so that the right one
goes:

```sql works
DROP FUNCTION greet(text);
SELECT greet('Ada');
```

Write that `DROP` into the same migration that adds the argument.

## The same with an operator

```sql fails
SELECT '10' + '5';
```

```sql works
SELECT '10'::integer + '5'::integer;
```

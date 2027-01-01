---
title: function "total_of" already exists with same argument types
description: Use CREATE OR REPLACE for the same function. With other argument types you get a second function instead, and calls may pick the wrong one.
message: function "%s" already exists with same argument types | function %s already exists in schema "%s"
kind: migration
related: cannot-change-return-type-of-existing-function, relation-already-exists
---
**A function with this name and these argument types exists. Write `CREATE OR REPLACE FUNCTION` to give it a new body.** This keeps its owner and
its rights, and everything that calls it goes on working.

```sql setup
CREATE FUNCTION net(gross integer) RETURNS integer LANGUAGE sql AS 'SELECT gross * 100 / 119';
```

```sql fails
CREATE FUNCTION net(gross integer) RETURNS integer LANGUAGE sql AS 'SELECT round(gross / 1.19)::integer';
```

```sql works
CREATE OR REPLACE FUNCTION net(gross integer) RETURNS integer LANGUAGE sql AS 'SELECT round(gross / 1.19)::integer';
SELECT net(250);
```

It does not keep `SECURITY DEFINER` or a `SET` that stood behind the function. Write them again, or they are gone without a word:

```sql works
CREATE FUNCTION who() RETURNS name LANGUAGE sql SECURITY DEFINER AS 'SELECT current_user';
CREATE OR REPLACE FUNCTION who() RETURNS name LANGUAGE sql AS 'SELECT current_user';
SELECT prosecdef AS security_definer FROM pg_proc WHERE proname = 'who';
```

Another type after `RETURNS` or a new name for an argument is refused. For those, you have to drop the function first.

## Same name, other types

The name alone does not identify a function. The types of its arguments belong to it. So `OR REPLACE` with other types replaces nothing. It
adds one more:

```sql works
CREATE OR REPLACE FUNCTION net(gross numeric) RETURNS numeric LANGUAGE sql AS 'SELECT round(gross / 1.07, 2)';
SELECT net(250) AS whole_number, net(250.0) AS with_a_point;
SELECT oid::regprocedure AS function FROM pg_proc WHERE proname = 'net' ORDER BY 1;
```

Now two versions with different rates live side by side, and the type of the value decides which one answers. Nobody gets an error. If the new one should take the
place of the old one, drop the old one in the same migration:

```sql works
DROP FUNCTION net(integer);
SELECT net(250) AS whole_number, net(250.0) AS with_a_point;
```

## When you move or rename

Here the message names the schema too:

```sql setup
CREATE SCHEMA billing;
CREATE FUNCTION billing.net(gross numeric) RETURNS numeric LANGUAGE sql AS 'SELECT gross';
```

```sql fails
ALTER FUNCTION net(numeric) SET SCHEMA billing;
```

Look at both before you decide which one goes:

```sql works
SELECT oid::regprocedure AS function, prosrc FROM pg_proc WHERE proname = 'net' ORDER BY pronamespace::regnamespace::text;
```

```sql works
DROP FUNCTION billing.net(numeric);
ALTER FUNCTION net(numeric) SET SCHEMA billing;
```

`OR REPLACE` works for procedures as well. A function cannot be replaced by a procedure, though. That needs a `DROP`.

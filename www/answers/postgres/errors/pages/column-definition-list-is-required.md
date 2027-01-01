---
title: a column definition list is required for functions returning "record"
description: Functions such as json_to_recordset and crosstab do not know their own columns. Name them and their types after AS. With a way to avoid it.
message: a column definition list is required for functions returning "record"
kind: query
related: column-notation-applied-to-a-type-that-is-not-composite, function-does-not-exist, invalid-reference-to-from-clause-entry
---
**The function returns rows without saying which columns they have, so you have to say it in the query.** Write `AS name (column
type, column type)` after the call.

```sql fails
SELECT * FROM json_to_recordset('[{"id": 1, "name": "Ada"}, {"id": 2, "name": "Grace"}]');
```

```sql works
SELECT * FROM json_to_recordset('[{"id": 1, "name": "Ada"}, {"id": 2, "name": "Grace"}]') AS people (id integer, name text);
```

Postgres has to know the columns before it runs the function, for example to work out what `*` means.

## The names must be right

For JSON, the names are looked up in the data. A name that is not there gives an empty column and no error:

```sql works
SELECT * FROM json_to_recordset('[{"id": 1, "userName": "Ada"}]') AS people (id integer, username text, "userName" text);
```

`username` is empty because JSON keys keep their capital letters. If the whole column is empty, look for this first.

## If you have a table with these columns

Then its type can do the work, and there is no list to keep up to date:

```sql setup
CREATE TABLE people (id integer PRIMARY KEY, name text);
```

```sql works
INSERT INTO people SELECT * FROM json_populate_recordset(NULL::people, '[{"id": 1, "name": "Ada"}, {"id": 2, "name": "Grace"}]');
SELECT * FROM people ORDER BY id;
```

## Your own function

`RETURNS SETOF record` puts this work on everybody who calls the function:

```sql setup
CREATE FUNCTION newest() RETURNS SETOF record LANGUAGE sql AS 'SELECT id, name FROM people ORDER BY id DESC LIMIT 1';
```

```sql fails
SELECT * FROM newest();
```

Name the columns once, in the function:

```sql works
DROP FUNCTION newest();
CREATE FUNCTION newest() RETURNS TABLE (id integer, name text) LANGUAGE sql AS 'SELECT id, name FROM people ORDER BY id DESC LIMIT 1';
SELECT * FROM newest();
```

`crosstab` from the extension `tablefunc` and `dblink` return records for a good reason: their columns depend on the query that you
hand to them. For `dblink` the list is always needed. `tablefunc` also has `crosstab2`, `crosstab3` and `crosstab4`, which need no list. Their
columns are fixed, and all of them are text.

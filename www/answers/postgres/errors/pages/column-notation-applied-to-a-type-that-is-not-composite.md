---
title: column notation .color applied to type jsonb, which is not a composite type
description: A dot after brackets reads a field of a row type, not a key of JSON. Use ->> for JSON. What to do with record values that have no names.
message: column notation .%s applied to type %s, which is not a composite type | could not identify column "%s" in record data type | column "%s" not found in data type %s
kind: query
related: cannot-subscript-type, column-does-not-exist, missing-from-clause-entry-for-table, column-definition-list-is-required
---
**The dot reads a column of a row, and what stands before it has no columns. For JSON, use `->` or `->>`.** For a row type, check the
name of the field after the dot.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, settings jsonb);
INSERT INTO users VALUES (1, '{"color": "red", "size": {"width": 3}}');
```

```sql fails
SELECT (settings).color FROM users;
```

```sql works
SELECT settings ->> 'color' AS color, settings #>> '{size,width}' AS width FROM users;
```

Without the brackets, `settings.color` is read as a table `settings`, and you get a message about a missing table in `FROM`. Neither
form reads JSON, in any version from 15 to 19.

## A real row type

```sql setup
CREATE TYPE address AS (street text, city text);
CREATE TABLE shops (id integer PRIMARY KEY, place address);
INSERT INTO shops VALUES (1, ROW ('High Street 1', 'London'));
```

Here the dot is right, and the brackets around the column are needed. This time the name of the field is wrong:

```sql fails
SELECT (place).town FROM shops;
```

```sql works
SELECT (place).city FROM shops;
```

## A row without names

A `ROW (...)` that you make in the query has values, but nobody gave them names:

```sql fails
SELECT (pair).city FROM (SELECT ROW ('Ada', 'London') AS pair) AS x;
```

Give it a type that has names, right where you make it. Outside, `pair::address` is too late, and Postgres says `cannot cast type record to address`:

```sql works
SELECT (pair).city FROM (SELECT ROW ('Ada', 'London')::address AS pair) AS x;
```

`array_agg(ROW (...))` has the same problem one level deeper. If the result goes to an app, build JSON from the start with
`json_build_object('name', name, 'city', city)`. Then each value keeps its name all the way.

---
title: argument list must have even number of elements
description: jsonb_build_object takes a name, a value, a name, a value. One is missing or one too many. How to find it, and what to use for a whole row.
message: argument list must have even number of elements | array must have even number of elements
kind: query
related: null-value-not-allowed-for-object-key, invalid-input-syntax-for-type-json
---
**`json_build_object` and `jsonb_build_object` read their arguments in pairs, first the name and then the value. You gave an
odd number, so one name has no value.** Look for a forgotten name or a missing comma.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, email text);
INSERT INTO users VALUES (1, 'Ada', 'ada@example.com');
```

```sql fails
SELECT jsonb_build_object('id', id, name, 'email', email) FROM users;
```

The third argument is the column `name`, where the text `'name'` should come first:

```sql works
SELECT jsonb_build_object('id', id, 'name', name, 'email', email) FROM users;
```

## An even number can be wrong too

If two names are missing, the count is right again and nobody complains. The object is nonsense then, so look at the
result and not only at the missing error:

```sql works
SELECT jsonb_build_object(id, name) FROM users;
```

## Fewer names to write

For a whole row, let Postgres take the names from the columns:

```sql works
SELECT to_jsonb(u) AS all_columns, to_jsonb(u) - 'email' AS without_email FROM users u;
```

Think about what you leave open here. A column that somebody adds next year shows up in the result by itself. For an
answer to the outside, name the columns:

```sql works
SELECT to_jsonb(part) FROM (SELECT id, name FROM users) AS part;
```

## A list of pairs in one array

`jsonb_object` takes an array of text, with the same rule and its own message:

```sql fails
SELECT jsonb_object('{color,red,size}');
```

```sql works
SELECT jsonb_object('{color,red,size,XL}');
```

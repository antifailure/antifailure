---
title: malformed record literal: "Main Street 5"
description: The column has a composite type with several fields and got plain text or JSON. Use ROW or jsonb_populate_record. How to read one field.
message: malformed record literal: "%s"
kind: data
related: malformed-array-literal, malformed-range-literal, invalid-input-syntax-for-type-json
---
**The column holds a value with several fields, and Postgres could not take your text apart into them. As text, such a value has round brackets and commas, `(a,b)`.** Write `ROW('a', 'b')`, so that you do not have to think of the quotes.

```sql setup
CREATE TYPE address AS (street text, city text);
CREATE TABLE users (id integer PRIMARY KEY, home address);
```

```sql fails
INSERT INTO users VALUES (1, 'Main Street 5');
```

```sql works
INSERT INTO users VALUES (1, ROW('Main Street 5', 'Berlin'));
SELECT id, home, (home).city FROM users;
```

To read one field, the brackets around the name of the column are needed. Without them, Postgres takes `home` for a table.

## Your app sends JSON

```sql fails
INSERT INTO users VALUES (2, '{"street": "Main Street 6", "city": "Berlin"}');
```

Postgres can fill the fields from it by name:

```sql works
INSERT INTO users VALUES (2, jsonb_populate_record(NULL::address, '{"street": "Main Street 6", "city": "Berlin"}'));
SELECT id, home FROM users ORDER BY id;
```

A key that does not fit is skipped without an error, so check the spelling of the names.

## A comma in a field

It ends the field, and the details speak of too many columns:

```sql fails
INSERT INTO users VALUES (3, '(Main Street 7, 2nd floor,Berlin)');
```

```sql works
INSERT INTO users VALUES (3, '("Main Street 7, 2nd floor",Berlin)');
```

## After the type changed

With `ALTER TYPE address ADD ATTRIBUTE zip text`, every text with two fields becomes wrong, and says "Too few columns". A `ROW` with two values fails as well, with other words. Only the way with JSON goes on working, because it has the names:

```sql works
ALTER TYPE address ADD ATTRIBUTE zip text;
INSERT INTO users VALUES (4, jsonb_populate_record(NULL::address, '{"street": "Main Street 8", "city": "Berlin"}'));
SELECT home FROM users WHERE id = 4;
```

```sql fails
INSERT INTO users VALUES (5, '(Main Street 9,Berlin)');
```

If you search by the parts or change them one by one, normal columns are easier to live with than a composite type.

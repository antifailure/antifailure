---
title: data type json has no default operator class for access method "btree"
description: This index type cannot sort or search this data type. What to use for json, for search in text, and for a unique json value.
message: data type %s has no default operator class for access method "%s"
kind: migration
related: operator-class-does-not-exist-for-access-method, index-row-size-exceeds-maximum, functions-in-index-expression-must-be-marked-immutable
---
**The kind of index and the type of the column do not go together.** For `json`, change the column to `jsonb` or index one
field of it. For search inside a text, use `gin` with the operator class from the extension `pg_trgm`.

```sql setup
CREATE TABLE products (id integer PRIMARY KEY, name text, details json);
INSERT INTO products VALUES (1, 'Red shoe', '{"color": "red"}'), (2, 'Blue hat', '{"color": "blue"}');
```

## A json column

```sql fails
CREATE INDEX products_details ON products (details);
```

`json` keeps the text exactly as it came, with spaces and the order of the fields. Postgres has no way to say whether two such values are
equal, and an index needs that. `UNIQUE` and `PRIMARY KEY` fail the same way.

If you look for one field, index that field. Then the type of the column does not matter:

```sql works
CREATE INDEX products_color ON products ((details ->> 'color'));
```

If you look for many different fields, use `jsonb` with `gin`:

```sql works
ALTER TABLE products ALTER COLUMN details TYPE jsonb;
CREATE INDEX products_details ON products USING gin (details);
SELECT id, name FROM products WHERE details @> '{"color": "red"}';
```

The change to `jsonb` writes the table again. It also drops extra spaces and, when a field is there twice, all but the last
one.

A plain index on a `jsonb` column is possible, but it only helps for whole values and not for fields. So do not take that
one just because the error is gone.

## A text column with gin

```sql fails
CREATE INDEX products_name ON products USING gin (name);
```

Here you have to say how a text should be cut into pieces. For `LIKE '%shoe%'` that is `pg_trgm`:

```sql works
CREATE EXTENSION pg_trgm;
CREATE INDEX products_name ON products USING gin (name gin_trgm_ops);
SELECT id, name FROM products WHERE name ILIKE '%shoe%';
```

For whole words, index the text search form of the column instead:

```sql works
CREATE INDEX products_words ON products USING gin (to_tsvector('english', name));
```

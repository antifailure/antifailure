---
title: operator class "gin_trgm_ops" does not exist for access method "gin"
description: The operator class comes from an extension that this database lacks, or that sits in a schema you do not search. Both cases with the fix.
message: operator class "%s" does not exist for access method "%s"
kind: migration
related: data-type-has-no-default-operator-class, extension-is-not-available, schema-does-not-exist
---
**Postgres does not know this operator class. Most of them come with an extension, so create the extension before the
index.** If it is there already, it is in a schema that is not on your `search_path`.

```sql setup
CREATE TABLE products (id integer PRIMARY KEY, name text);
```

```sql fails
CREATE INDEX products_name ON products USING gin (name gin_trgm_ops);
```

`gin_trgm_ops` belongs to `pg_trgm`. An extension is made for one database, so each new database needs it again,
also the one for your tests.

## The extension is there

Some teams and hosts put extensions into a schema of their own. Then the name alone is not found:

```sql setup
CREATE SCHEMA extensions;
CREATE EXTENSION pg_trgm SCHEMA extensions;
```

```sql fails
CREATE INDEX products_name ON products USING gin (name gin_trgm_ops);
```

Ask where it is:

```sql works
SELECT extname, extnamespace::regnamespace AS schema FROM pg_extension;
```

Then write the schema in front, or put it on the path:

```sql works
CREATE INDEX products_name ON products USING gin (name extensions.gin_trgm_ops);
```

```sql works
SET search_path = public, extensions;
CREATE INDEX products_name_2 ON products USING gin (name gin_trgm_ops);
```

The first form does not depend on who runs the migration. The second needs the path to be the same everywhere.

## Which ones can I use

This lists all operator classes for one kind of index. Those without an extension are built in:

```sql works
SELECT o.opcname, o.opcintype::regtype AS for_type, o.opcdefault
FROM pg_opclass o JOIN pg_am a ON a.oid = o.opcmethod
WHERE a.amname = 'gin' ORDER BY o.opcname;
```

Look at the kind of index as well. `gin_trgm_ops` is only for `gin`, and `gist` has `gist_trgm_ops`.

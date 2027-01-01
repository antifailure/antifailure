---
title: new collation (C) is incompatible with the collation of the template database
description: A new database is a copy of template1 and must sort like it. Use TEMPLATE template0 to choose another collation or encoding.
message: new collation (%s) is incompatible with the collation of the template database (%s) | new encoding (%s) is incompatible with the encoding of the template database (%s)
kind: setting
related: database-already-exists, database-is-being-accessed-by-other-users
---
**A new database starts as a copy of `template1`, so it must have the same encoding and sort order. Add `TEMPLATE template0` to choose others.** `template0` contains nothing that could have been sorted in the old way.

```sql fails
CREATE DATABASE shop LC_COLLATE 'C';
```

```sql works
CREATE DATABASE shop TEMPLATE template0 LC_COLLATE 'C';
SELECT datname, datcollate FROM pg_database WHERE datname IN ('shop', 'template1') ORDER BY datname;
```

With `template0` you do not get what somebody added to `template1`, such as extensions or tables. Look whether there is anything that you need.

## The encoding

```sql fails
CREATE DATABASE old_shop ENCODING 'LATIN1' LC_COLLATE 'C' LC_CTYPE 'C';
```

```sql works
CREATE DATABASE old_shop TEMPLATE template0 ENCODING 'LATIN1' LC_COLLATE 'C' LC_CTYPE 'C';
```

Be sure that you want this. For a new app `UTF8` is right. If the server itself was set up with something else, for example `SQL_ASCII`, you meet the message the other way round, when you ask for `UTF8`. The fix is the same.

## What the sort order does

It decides how texts are compared, in every `ORDER BY` and in every index:

```sql works
SELECT string_agg(word, ' ' ORDER BY word COLLATE "C") AS with_c,
       string_agg(word, ' ' ORDER BY word COLLATE "en_US.utf8") AS with_en_us
FROM (VALUES ('apple'), ('Zebra'), ('banana')) AS words (word);
```

So a copy of production with another order can give other results in tests. Compare `datcollate` and `datctype` of both databases when a list comes in another order.

It cannot be changed later for a database that exists. You make a new one and load a dump into it. For a single column you can choose the order in the table, with `COLLATE`.

```sql setup hidden
DROP DATABASE shop;
DROP DATABASE old_shop;
```

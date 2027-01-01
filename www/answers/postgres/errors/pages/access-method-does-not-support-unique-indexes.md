---
title: access method "hash" does not support unique indexes
description: Only a btree index can be unique, and hash takes a single column. How to keep long texts unique without a btree on the whole text.
message: access method "%s" does not support unique indexes | access method "%s" does not support multicolumn indexes | access method "%s" does not support included columns
kind: migration
related: index-row-size-exceeds-maximum, data-type-has-no-default-operator-class
---
**A `hash` index cannot be unique, and it can have only one column. Leave out `USING hash`, and you get a `btree`, which can do
both.** For most tables that is all you need.

```sql setup
CREATE TABLE links (id integer PRIMARY KEY, url text, lang text);
INSERT INTO links VALUES (1, 'example.com/a', 'en'), (2, 'example.com/b', 'de');
```

```sql fails
CREATE UNIQUE INDEX links_url ON links USING hash (url);
```

```sql fails
CREATE INDEX links_url_lang ON links USING hash (url, lang);
```

```sql works
CREATE UNIQUE INDEX links_url ON links (url);
CREATE INDEX links_url_lang ON links (url, lang);
```

## If you chose hash because the texts are long

A `btree` refuses very long values. You can make a short value from the long one and index that:

```sql works
CREATE UNIQUE INDEX links_url_hashed ON links (md5(url));
```

Then a search has to use `md5(url)` as well to be quick. It is possible to make two different texts with the same MD5 on
purpose, so do not use this where strangers would gain from it.

There is also a rule that works with `hash` directly. It is not called unique, but it refuses the second row just the same:

```sql works
ALTER TABLE links ADD CONSTRAINT links_url_once EXCLUDE USING hash (url WITH =);
```

It compares the real texts, not only their hashes. An upsert can only use it as `ON CONFLICT DO NOTHING`, without a column in
brackets. `ON CONFLICT (url)` and `DO UPDATE` are refused.

## Other kinds of index

`gin`, `gist` and `brin` cannot be unique either. Extra columns with `INCLUDE` are possible for `btree`, `gist` and `spgist`, not
for the rest:

```sql fails
CREATE INDEX links_words ON links USING gin (to_tsvector('english', url)) INCLUDE (lang);
```

Ask Postgres what each kind can do:

```sql works
SELECT amname,
       pg_indexam_has_property(oid, 'can_unique') AS can_be_unique,
       pg_indexam_has_property(oid, 'can_multi_col') AS many_columns,
       pg_indexam_has_property(oid, 'can_include') AS include
FROM pg_am WHERE amtype = 'i' ORDER BY amname;
```

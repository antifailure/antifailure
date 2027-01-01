---
title: index row size exceeds btree version 4 maximum 2704
description: One value is too long for a btree index, so the insert or the CREATE INDEX fails. How to find such rows and what to index instead.
message: index row size %zu exceeds btree version %u maximum %zu for index "%s" | index row requires %zu bytes, maximum size is %zu
kind: data
related: access-method-does-not-support-unique-indexes, data-type-has-no-default-operator-class
---
**A `btree` index cannot hold a value of more than about 2700 bytes after packing, and this row has one.** Index a short form of the text, such as
a hash, or use a text search index if you look for words in it.

```sql setup
CREATE TABLE pages (id integer PRIMARY KEY, body text);
CREATE INDEX pages_body ON pages (body);
INSERT INTO pages VALUES (1, 'short');
```

An index like this can be fine for months. When one long text arrives, the whole `INSERT` fails, and the row is not stored:

```sql fails
INSERT INTO pages SELECT 2, string_agg(md5(n::text), '') FROM generate_series(1, 100) n;
```

A still longer one stops a step earlier, with other words for the same thing:

```sql fails
INSERT INTO pages SELECT 2, string_agg(md5(n::text), '') FROM generate_series(1, 300) n;
```

## It depends on the content

Postgres packs long values before it puts them in the index. So a long text that repeats itself can fit, although it is longer than
the one that failed:

```sql works
INSERT INTO pages VALUES (3, repeat('the same words again ', 1000));
SELECT id, length(body) FROM pages ORDER BY id;
```

Up to about 2690 bytes always fit. Above that it depends on the text. That is why you cannot tell your users an exact limit, and why tests with repeated letters do not find the problem.

## What to do instead

To find a row by its exact text, use a `hash` index. It has no such limit, and your queries stay as they are:

```sql works
DROP INDEX pages_body;
CREATE INDEX pages_body_hash ON pages USING hash (body);
INSERT INTO pages SELECT 2, string_agg(md5(n::text), '') FROM generate_series(1, 300) n;
SELECT id FROM pages WHERE body = 'short';
```

To keep texts unique, index their MD5, as the hint says:

```sql works
CREATE UNIQUE INDEX pages_body_once ON pages (md5(body));
```

To sort by the beginning of a text, index only that part:

```sql works
CREATE INDEX pages_start ON pages (left(body, 100));
```

A query only uses these two if it says the same, `md5(body) = md5(...)` or `ORDER BY left(body, 100)`. For `left(body, 100) LIKE 'abc%'`, the
index usually also needs `text_pattern_ops` after the expression.

To look for words, use text search, which stores the words and not the text:

```sql works
CREATE INDEX pages_words ON pages USING gin (to_tsvector('english', left(body, 100000)));
```

The notice is about the test text above, which has no spaces and counts as one word. `left` is there because text search has a
limit of its own: the words of one row may take 1 MB at most.

Often the best answer is to drop the index. A `btree` on a long free text is seldom used by any query.

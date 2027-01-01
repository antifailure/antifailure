---
title: syntax error in tsquery: "red shoes"
description: to_tsquery wants operators between the words. For what a user types into a search box, use websearch_to_tsquery, which never fails.
message: syntax error in tsquery: "%s" | no operand in tsquery: "%s"
kind: query
related: invalid-regular-expression, like-pattern-must-not-end-with-escape-character
---
**`to_tsquery` is for search terms with operators, such as `red & shoes`, and you gave it plain words.** For text that a user types, use
`websearch_to_tsquery`. It takes any text and gives no such error.

```sql setup
CREATE TABLE products (id integer PRIMARY KEY, name text);
INSERT INTO products VALUES (1, 'Red running shoes'), (2, 'Red shirt'), (3, 'Blue shoes');
```

```sql fails
SELECT name FROM products WHERE to_tsvector('english', name) @@ to_tsquery('english', 'red shoes');
```

```sql works
SELECT name FROM products WHERE to_tsvector('english', name) @@ websearch_to_tsquery('english', 'red shoes');
```

It also reads quotes, `or` and a minus sign, in the way people know from search engines:

```sql works
SELECT websearch_to_tsquery('english', '"running shoes" or shirt -blue');
SELECT websearch_to_tsquery('english', 'c++ (part & ''');
```

The second one is rubbish on purpose. It still works.

## Why not simply add the operator

A first try is often to replace each space with `&`. Then a space at the end is enough to break it:

```sql fails
SELECT to_tsquery('english', replace('red ', ' ', ' & '));
```

## The start of a word

There is one thing that `websearch_to_tsquery` cannot do. For a search while the user still types, you want `sho` to find `shoes`. That needs `:*`, and so
`to_tsquery`. Take the words apart and put each one into quotes. Inside the quotes, a quote and a backslash
have to be doubled. An empty search box gives `null` here, which finds nothing:

```sql works
SELECT string_agg('''' || replace(replace(word, '\', '\\'), '''', '''''') || ''':*', ' & ')::tsquery AS query
FROM regexp_split_to_table('red  sho', '\s+') AS word WHERE word <> '';
```

```sql works
SELECT name FROM products
WHERE to_tsvector('simple', name) @@ (
  SELECT string_agg('''' || replace(replace(word, '\', '\\'), '''', '''''') || ''':*', ' & ')::tsquery
  FROM regexp_split_to_table(lower('Red  Sho'), '\s+') AS word WHERE word <> '');
```

This uses `simple`, because the word is not finished and cannot be brought to its basic form yet.

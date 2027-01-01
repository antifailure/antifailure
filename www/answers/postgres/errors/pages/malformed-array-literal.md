---
title: malformed array literal: "urgent"
description: Postgres wanted an array and got other text, often JSON or a single word. How to write arrays, and why appending one word with || fails.
message: malformed array literal: "%s"
kind: query
related: invalid-input-syntax-for-type-json, cannot-extract-elements-from-a-scalar, cannot-accumulate-arrays-of-different-dimensionality, malformed-range-literal
---
**Postgres tried to read the text as an array, and an array has to look like `{a,b}`.** JSON brackets, a list with
commas or a single word do not work. Write `ARRAY['a', 'b']`, or let your driver send a real array.

```sql setup
CREATE TABLE posts (id integer PRIMARY KEY, tags text[]);
INSERT INTO posts VALUES (1, ARRAY['news']);
```

## You sent JSON

```sql fails
INSERT INTO posts VALUES (2, '["news", "urgent"]');
```

An app that turns lists into JSON does this. Either write the array in the way of Postgres, or unpack the JSON in SQL:

```sql works
INSERT INTO posts VALUES
  (2, '{news,urgent}'),
  (3, ARRAY(SELECT jsonb_array_elements_text('["news", "urgent"]')))
RETURNING *;
```

## You added one word with ||

This one surprises people, because the left side is an array and the right side looks like a plain word:

```sql fails
UPDATE posts SET tags = tags || 'urgent' WHERE id = 1;
```

Next to an array, Postgres reads the text without a type as another array. Say that it is one element:

```sql works
UPDATE posts SET tags = array_append(tags, 'urgent') WHERE id = 1 RETURNING tags;
```

`tags || 'urgent'::text` works as well.

## You have a list with commas

```sql fails
SELECT * FROM posts WHERE 'news' = ANY ('news,urgent');
```

```sql works
SELECT 'news' = ANY (string_to_array('news,urgent', ',')) AS found;
```

If your driver puts one value into `= ANY ($1)`, give it a list with one entry and not the entry itself.

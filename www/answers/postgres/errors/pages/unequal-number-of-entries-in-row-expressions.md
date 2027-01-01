---
title: unequal number of entries in row expressions
description: Two lists in brackets are compared, and one is longer. Typical for paging by two columns and for IN with pairs. How to write both.
message: unequal number of entries in row expressions
kind: query
related: subquery-has-too-many-columns, limit-comma-syntax-is-not-supported, values-lists-must-all-be-the-same-length
---
**You compare two rows in brackets, such as `(a, b) = (1, 2)`, and one side has more values than the other.** Give both sides
the same number. If you wanted a list of choices, you need `IN` with a bracket around each pair.

```sql setup
CREATE TABLE posts (id integer PRIMARY KEY, author text, posted date);
INSERT INTO posts VALUES (1, 'Ada', '2026-01-10'), (2, 'Grace', '2026-01-10'), (3, 'Ada', '2026-01-09'), (4, 'Alan', '2026-01-08');
```

## The next page of a list

The list is sorted by date and then by id, so the place where a page ends has two values. Somebody changed the sorting of
the list, and the app still sends the old values:

```sql fails
SELECT * FROM posts WHERE (posted, id) < ('2026-01-10', 2, 'Grace') ORDER BY posted DESC, id DESC LIMIT 2;
```

The columns in the brackets, the columns in `ORDER BY` and the values have to belong together:

```sql works
SELECT * FROM posts WHERE (posted, id) < ('2026-01-10', 2) ORDER BY posted DESC, id DESC LIMIT 2;
```

Postgres compares the first values, and only looks at the second ones when the first are equal. That is what paging needs.
`posted < '2026-01-10' AND id < 2` is not the same. It finds nothing here, and posts 1, 3 and 4 are lost. Both
columns have to be sorted in the same direction.

If only one text stands on the right side, its brackets have no meaning, and you get another message:
`input of anonymous composite types is not implemented`. The cause is the same.

## A list of pairs

```sql fails
SELECT * FROM posts WHERE (author, posted) IN (('Ada', '2026-01-10', 'Alan', '2026-01-08'));
```

```sql works
SELECT * FROM posts WHERE (author, posted) IN (('Ada', '2026-01-10'), ('Alan', '2026-01-08'));
```

If the list comes from an app, its length changes all the time. Send one array for each column instead:

```sql works
SELECT posts.* FROM posts
JOIN unnest('{Ada,Alan}'::text[], '{2026-01-10,2026-01-08}'::date[]) AS wanted (author, posted)
USING (author, posted) ORDER BY id;
```

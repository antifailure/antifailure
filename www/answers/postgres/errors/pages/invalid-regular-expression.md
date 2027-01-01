---
title: invalid regular expression: parentheses () not balanced
description: The pattern after ~ is broken, often because a user typed a bracket or C++ into a search. What each reason means and how to search literally.
message: invalid regular expression: %s
kind: query
related: like-pattern-must-not-end-with-escape-character, syntax-error-in-tsquery
---
**Postgres cannot read the pattern after `~` or in a function such as `regexp_replace`. The words after the colon say why.** If the pattern
comes from a search box, do not use it as a pattern at all. Search for the plain text.

```sql setup
CREATE TABLE jobs (id integer PRIMARY KEY, title text);
INSERT INTO jobs VALUES (1, 'C++ developer'), (2, 'Designer (part time)'), (3, 'C developer');
```

```sql fails
SELECT title FROM jobs WHERE title ~* '(part';
```

```sql fails
SELECT title FROM jobs WHERE title ~* 'c++ dev';
```

"Quantifier operand invalid" means that a `+`, `*` or `?` has nothing to repeat, or that two of them follow each other.

## Search for the text itself

```sql works
SELECT title FROM jobs WHERE strpos(lower(title), lower('C++ dev')) > 0;
```

If the query has to keep its `~`, put `***=` in front. Then all that follows is plain text:

```sql works
SELECT title FROM jobs WHERE title ~ '***=(part';
```

With `***=` you cannot add a pattern of your own, for example to find whole words. For that, put a backslash before each special
sign and build your pattern around it:

```sql works
SELECT title FROM jobs
WHERE title ~* ('^' || regexp_replace('C++', '([][\\.^$*+?(){}|])', '\\\1', 'g') || ' ');
```

## Patterns from another language

Postgres has its own kind of regular expressions. Most of what you know works, but groups with a name do not:

```sql fails
SELECT regexp_match('order 42', 'order (?<id>\d+)');
```

```sql works
SELECT (regexp_match('order 42', 'order (\d+)'))[1] AS id;
```

If the pattern is saved in a table, test it when it is saved. Later, one broken row stops every query that uses it.

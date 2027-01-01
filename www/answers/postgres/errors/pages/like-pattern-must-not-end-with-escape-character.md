---
title: LIKE pattern must not end with escape character
description: A search text ends with a backslash, which has a meaning in LIKE. How to escape what a user types, so that % and _ are safe as well.
message: LIKE pattern must not end with escape character
kind: query
related: invalid-regular-expression, too-few-arguments-for-format
---
**The pattern ends with a backslash. In `LIKE`, a backslash says that the next character is meant literally, and here nothing comes next.** Escape
what users type before you put it into a pattern.

```sql setup
CREATE TABLE files (path text);
INSERT INTO files VALUES ('C:\data\'), ('C:\data\a.txt'), ('D:\100%.txt'), ('D:\1000.txt');
```

```sql fails
SELECT path FROM files WHERE path LIKE 'C:\';
```

Postgres only notices when a row fits up to that place. So the same search works as long as no such row is there:

```sql works
SELECT path FROM files WHERE path LIKE 'X:\';
```

With a percent sign after it there is no error at all, but also no result. The backslash takes the meaning away from the
percent sign, and the search looks for a real one:

```sql works
SELECT path FROM files WHERE path LIKE 'C:\%';
```

## Escape the three signs

`\`, `%` and `_` have a meaning. Put a backslash in front of each, and do it in one step, so that nothing is escaped twice:

```sql works
SELECT regexp_replace('C:\data\', '([\\%_])', '\\\1', 'g') AS escaped;
SELECT path FROM files WHERE path LIKE regexp_replace('C:\data\', '([\\%_])', '\\\1', 'g') || '%';
```

This also repairs searches that never gave an error. Somebody who looks for `100%` means the percent sign. Without the escape, they find
every name with 100 at that place:

```sql works
SELECT path FROM files WHERE path LIKE 'D:_100%';
SELECT path FROM files WHERE path LIKE 'D:\\100\%%';
```

## Without a pattern

If you only want to know how a text starts or whether it contains something, use a function that has no special signs:

```sql works
SELECT path FROM files WHERE starts_with(path, 'C:\data\');
SELECT path FROM files WHERE strpos(path, '100%') > 0;
```

`strpos` cannot use a normal index, so on a big table stay with `LIKE` and the escaped text.

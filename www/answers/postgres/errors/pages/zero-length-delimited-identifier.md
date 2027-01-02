---
title: zero-length delimited identifier at or near """"
description: Two double quotes are an empty name in Postgres, not an empty text. Write two single quotes for a text, and see where the empty name came from.
message: zero-length delimited identifier at or near "%s"
kind: query
related: column-does-not-exist, unterminated-quoted-string, syntax-error-at-or-near
---
**Two double quotes (`""`) mean an empty name, which Postgres rejects. Use two single quotes (`''`) for empty text.**
That finds Ada, but not Grace. To include missing phone numbers too, also test for `NULL`.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, name text, phone text);
INSERT INTO users VALUES (1, 'Ada', ''), (2, 'Grace', NULL), (3, 'Alan', '555 0100');
```

```sql fails
SELECT name FROM users WHERE phone = "";
```

```sql works
SELECT name FROM users WHERE phone = '';
```

MySQL reads double quotes as a text unless it is told otherwise, so this often comes with SQL that was moved from
there.

## Grace is missing

She has no phone number either, but hers is `NULL` and not an empty text. If you mean both, say so:

```sql works
SELECT name FROM users WHERE phone = '' OR phone IS NULL ORDER BY id;
```

`coalesce(phone, '') = ''` does the same and is shorter, but a plain index on `phone` cannot help it.

## If the name comes from code

A program that quotes names itself makes `""` when the name is empty. Then a setting is missing, for example the
schema or the table of a model. Look at the full SQL: what stands before and after the `""` tells you which one.

```sql fails
SELECT name FROM ""."users";
```

```sql works
SELECT name FROM "public"."users" WHERE id = 1;
```

`format` does not protect you either. It turns an empty name into `""` without a word, and the error comes when the
SQL runs. So check the name before:

```sql works
SELECT format('SELECT * FROM %I', '') AS empty_name, format('SELECT * FROM %I', 'users') AS good_name;
```

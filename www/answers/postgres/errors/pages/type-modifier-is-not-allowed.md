---
title: type modifier is not allowed for type "text"
description: A length in brackets was given to a type that has none, such as text(255) or uuid(36). Remove it, or use varchar or a CHECK for a real limit.
message: type modifier is not allowed for type "%s"
kind: migration
related: syntax-error-from-mysql-or-sql-server, column-is-of-type-but-expression-is-of-type
---
**This type has no length, so nothing may stand in brackets after it. Write `text` instead of `text(255)`.** If the limit is
real, use `varchar(255)` or a `CHECK`. If it was only a habit, leave it out.

```sql fails
CREATE TABLE users (id integer PRIMARY KEY, name text(255));
```

```sql fails
CREATE TABLE users (id uuid(36) PRIMARY KEY, name text);
```

```sql works
CREATE TABLE users (id uuid PRIMARY KEY, name text);
```

Such tables come from MySQL, from SQLite or from a language model. SQLite accepts any number there and ignores it.

## Do you need a limit?

In Postgres, `text` and `varchar(255)` are stored in the same way. A length does not save space. If there is a limit in your
app, for example for a name that has to fit on a label, a rule with a name is easier to change later:

```sql works
ALTER TABLE users ADD CONSTRAINT name_length CHECK (char_length(name) <= 100);
```

Dropping this rule and adding another one does not touch the column, or the views that use it.

## Types that do take a number

It does not mean the same for all of them:

```sql works
SELECT 'abcdef'::varchar(3) AS letters,
       12.3456::numeric(5, 2) AS digits,
       timestamp '2026-01-10 09:00:00.123456'::timestamp(0) AS seconds;
```

`numeric(5, 2)` has five digits in all, and two of them stand behind the point. So the highest value is 999.99. `timestamp(0)`
rounds to whole seconds.

`jsonb`, `bytea` and `date` take no number either. For whole numbers such as `integer(11)`, you get a plain
syntax error instead, because `integer` is a word of the language itself.

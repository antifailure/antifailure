---
title: too few arguments for format()
description: format() found more placeholders than values, or a percent sign that is no placeholder. Double the percent sign, and use %I and %L with care.
message: too few arguments for format() | unrecognized format() type specifier "%s" | unterminated format() type specifier
kind: query
related: null-values-cannot-be-formatted-as-an-sql-identifier, too-few-parameters-specified-for-raise, query-string-argument-of-execute-is-null
---
**The text has more placeholders than you gave values.** Count them, or number them if one value is used twice. If a percent sign should
stay a percent sign, write `%%`.

```sql fails
SELECT format('Dear %s, your order %s is on its way', 'Ada');
```

```sql works
SELECT format('Dear %s, your order %s is on its way', 'Ada', 42);
```

Too many values are not an error. They are left out without a word.

## The percent sign of LIKE

Dynamic SQL with a `LIKE` in it runs into this. `format` reads the `%` of the pattern as a placeholder:

```sql fails
SELECT format('SELECT * FROM %I WHERE name LIKE ''A%''', 'users');
```

```sql works
SELECT format('SELECT * FROM %I WHERE name LIKE ''A%%''', 'users') AS doubled,
       format('SELECT * FROM %I WHERE name LIKE %L', 'users', 'A%') AS as_value;
```

The second form is better, because the pattern can come from anywhere and still cannot break out of its quotes.

## Only three letters

`%d` from other languages does not exist. There is `%s` for plain text, `%I` for names of tables and columns, and `%L` for values:

```sql fails
SELECT format('%d rows', 5);
```

```sql works
SELECT format('%s rows', 5) AS text, format('%I', 'Order') AS name, format('%L', 'O''Hara') AS value;
```

## One value twice

```sql works
SELECT format('ALTER TABLE %1$I RENAME TO %1$I_old', 'orders') AS broken_name,
       format('ALTER TABLE %1$I RENAME TO %2$I', 'orders', 'orders' || '_old') AS good_name;
```

The first one only looks right as long as the name needs no quotes. Build the whole name first and let `%I` quote it.

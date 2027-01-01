---
title: value for domain email violates check constraint "email_check"
description: A domain is a type with a rule, and the value breaks it. How to read the rule, change it, and why the message does not name the column.
message: value for domain %s violates check constraint "%s" | domain %s does not allow null values
kind: data
related: violates-check-constraint, violates-not-null-constraint, invalid-input-value-for-enum
---
**The column has a type of your own, a domain, and its rule refuses the value.** The message names the domain and the rule, but not the table or
the column. Look up what the rule says.

```sql setup
CREATE DOMAIN email AS text CHECK (VALUE ~ '^[^@\s]+@[^@\s]+$');
CREATE TABLE users (id integer PRIMARY KEY, contact email, billing email);
```

```sql fails
INSERT INTO users VALUES (1, 'ada@example.com', 'none');
```

```sql works
SELECT pg_get_constraintdef(oid) AS rule FROM pg_constraint WHERE contypid = 'email'::regtype;
```

```sql works
SELECT table_name, column_name FROM information_schema.columns WHERE domain_name = 'email' ORDER BY ordinal_position;
```

With `\errverbose` in psql, or in the fields of the error in your driver, there is the name of the domain, but no column. So if a table uses it
twice, as here, compare the values yourself.

## Change the rule

A rule cannot be edited. Drop it and add a new one. Postgres then checks all tables that use the domain:

```sql works
ALTER DOMAIN email DROP CONSTRAINT email_check;
ALTER DOMAIN email ADD CONSTRAINT email_check CHECK (VALUE = 'none' OR VALUE ~ '^[^@\s]+@[^@\s]+$');
INSERT INTO users VALUES (1, 'ada@example.com', 'none');
```

With `NOT VALID` at the end of the `ADD`, old rows are left alone, which is useful for a stricter rule.

## Also in a function

A domain checks every value that gets its type, not only what is stored. A variable or a cast is enough:

```sql fails
SELECT 'ada'::email;
```

## Null

A domain can forbid empty values too:

```sql fails
CREATE DOMAIN country AS char(2) NOT NULL;
SELECT NULL::country;
```

Think twice about that. A `LEFT JOIN` can still give `null` for such a column, because there the value was never made. The manual advises to put `NOT NULL`
on the column and not on the domain.

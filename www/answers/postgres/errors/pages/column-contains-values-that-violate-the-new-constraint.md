---
title: column "email" of table "users" contains values that violate the new constraint
description: You added a CHECK or NOT NULL to a domain, and a table that uses it has old rows that break it. How to find all tables and rows.
message: column "%s" of table "%s" contains values that violate the new constraint | column "%s" of table "%s" contains null values
kind: migration
related: check-constraint-is-violated-by-some-row, contains-null-values, type-does-not-exist
---
**You made the rule of a domain stricter, and a row in one of the tables that use the domain breaks it.** The message names the first such column. There can be more, so look at all columns with this domain.

```sql setup
CREATE DOMAIN email_address AS text;
CREATE TABLE users (id integer PRIMARY KEY, email email_address);
CREATE TABLE invoices (id integer PRIMARY KEY, sent_to email_address);
INSERT INTO users VALUES (1, 'ada@example.com'), (2, 'grace'), (3, NULL);
INSERT INTO invoices VALUES (1, 'ada@example.com');
```

```sql fails
ALTER DOMAIN email_address ADD CONSTRAINT has_an_at CHECK (VALUE LIKE '%@%');
```

A domain can also forbid empty values, and then the message is a little different:

```sql fails
ALTER DOMAIN email_address SET NOT NULL;
```

## Find all columns that use it

```sql works
SELECT table_name, column_name FROM information_schema.columns
WHERE domain_name = 'email_address' ORDER BY table_name;
```

Then look at the rows in each of them:

```sql works
SELECT id, email FROM users WHERE NOT (email LIKE '%@%');
```

## New values first, old ones later

With `NOT VALID` the rule counts from now on, and the old rows may stay until you have repaired them:

```sql works
ALTER DOMAIN email_address ADD CONSTRAINT has_an_at CHECK (VALUE LIKE '%@%') NOT VALID;
UPDATE users SET email = 'grace@example.com' WHERE id = 2;
ALTER DOMAIN email_address VALIDATE CONSTRAINT has_an_at;
```

`SET NOT NULL` has no such form. Be careful with it in general. A domain that forbids `NULL` still gives you one in the answer of an outer join, where the other table has no row. It is better to put `NOT NULL` on the column of each table.

## Think about the size

Postgres reads every table that uses the domain, in one statement, and holds locks on all of them. With a `CHECK` on the table itself, you can go table by table.
[We measured that for a CHECK](/answers/postgres/add-check-constraint).

---
title: could not create unique index
description: The table already has two rows with the same value, so it cannot become unique. How to list all duplicates and remove them safely.
message: could not create unique index "%s"
kind: migration
related: duplicate-key-value-violates-unique-constraint, check-constraint-is-violated-by-some-row
---
**Two or more rows have the same value already, so the column cannot become unique.** `DETAIL` names one such value,
but there may be many. List them all before you repair anything.

```sql setup
CREATE TABLE users (id integer PRIMARY KEY, email text, last_login date);
INSERT INTO users VALUES
  (1, 'ada@example.com', '2026-01-10'),
  (2, 'grace@example.com', '2026-02-11'),
  (3, 'ada@example.com', '2026-03-12');
```

```sql fails
ALTER TABLE users ADD CONSTRAINT users_email_key UNIQUE (email);
```

You get the same message from `CREATE UNIQUE INDEX`, from `ADD PRIMARY KEY` and from a `REINDEX`.

## List all duplicates

```sql works
SELECT email, count(*), array_agg(id ORDER BY last_login DESC NULLS LAST, id DESC) AS ids
FROM users
WHERE email IS NOT NULL
GROUP BY email
HAVING count(*) > 1;
```

The first number in `ids` is the row that was used last, which is often the one to keep. Rows without an email are
left out, because a unique column may hold `NULL` many times.

## Remove the ones you do not need

Other tables may point at the rows that go. Move those to the row that stays first. If you do not, the foreign key
stops the delete, or with `ON DELETE CASCADE` they are deleted too. Then delete all but the newest. The `coalesce` is for rows without a
date, which would never be found otherwise:

```sql works
DELETE FROM users u
USING users newer
WHERE newer.email = u.email
  AND (coalesce(newer.last_login, '-infinity'), newer.id) > (coalesce(u.last_login, '-infinity'), u.id);
```

```sql works
ALTER TABLE users ADD CONSTRAINT users_email_key UNIQUE (email);
SELECT id, email FROM users ORDER BY id;
```

## Capital letters

`Ada@example.com` and `ada@example.com` are two values for Postgres. If they are one person for you, make the index
on the small letters:

```sql works
CREATE UNIQUE INDEX users_email_lower ON users (lower(email));
```

## If you used CONCURRENTLY

Then a broken index stays in the table, although the command failed. Drop it before the next try.
[Create an index](/answers/postgres/create-index) shows how to see it.

## If you never allowed duplicates

If the message comes from a `REINDEX` of an index that is unique already, the old index was damaged. A known cause is
an update of the operating system that changed the order of letters. Treat it as a damaged database: take a backup
before you delete anything.

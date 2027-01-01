---
title: query would be affected by row-level security policy for table "notes"
description: A backup or a script switched row_security off, and the role is not allowed to see all rows. Why that is good, and which role to use instead.
message: query would be affected by row-level security policy for table "%s"
kind: access
related: violates-row-level-security-policy, permission-denied-for-table, permission-denied-to-set-parameter
---
**The session has `row_security` switched off, and a policy would hide rows from this role. Postgres stops, so that you do not get half
of the rows without noticing.** Use a role that may see everything, or accept the part and switch it on again.

```sql setup
CREATE TABLE notes (id integer PRIMARY KEY, owner text);
INSERT INTO notes VALUES (1, 'ada'), (2, 'grace');
ALTER TABLE notes ENABLE ROW LEVEL SECURITY;
CREATE ROLE ada;
CREATE POLICY own ON notes TO ada USING (owner = current_user);
GRANT SELECT ON notes TO ada;
```

`pg_dump` does this by itself at the start, which is why the message mostly shows up in backups:

```sql fails
SET ROLE ada;
SET row_security = off;
SELECT * FROM notes;
```

The name of the setting is easy to get wrong. It does not switch the policies off. It says that you want an error where a policy
would take rows away.

## With the setting on, you get a part

```sql works
SET row_security = on;
SELECT * FROM notes;
```

For a page in an app, that is right. A backup like this would miss the other rows, and you would find out on the day you need
them.

## A role for backups

```sql works
RESET ROLE;
CREATE ROLE backup BYPASSRLS;
GRANT SELECT ON notes TO backup;
SET ROLE backup;
SET row_security = off;
SELECT * FROM notes;
```

`BYPASSRLS` opens every table that the role can read, so give it to nobody else. The app must not sign in with it.

The owner of the table is not held back by its policies either, unless somebody ran `ALTER TABLE ... FORCE ROW LEVEL SECURITY`. If a
backup by the owner starts to fail, look for that:

```sql works
RESET ROLE;
SELECT relname, relrowsecurity, relforcerowsecurity FROM pg_class WHERE relname = 'notes';
```

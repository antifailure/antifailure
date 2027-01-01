---
title: new row violates row-level security policy for table "notes"
description: A policy does not allow this insert or update for the current role. Also when only RETURNING is the problem. How to see and repair policies.
message: new row violates row-level security policy for table "%s" | new row violates row-level security policy "%s" for table "%s" | new row violates row-level security policy (USING expression) for table "%s"
kind: access
related: permission-denied-for-table, query-would-be-affected-by-row-level-security, violates-check-option-for-view
---
**The table has row-level security, and no policy lets the current role write this row.** The right to insert into the table is there, or the
message would be another one. Look at the policies, and at the value that they compare.

```sql setup
CREATE TABLE notes (id integer PRIMARY KEY, owner text, body text);
ALTER TABLE notes ENABLE ROW LEVEL SECURITY;
CREATE ROLE ada;
GRANT SELECT, INSERT, UPDATE ON notes TO ada;
```

Security is on and there is no policy yet. That means that nothing is allowed:

```sql fails
SET ROLE ada;
INSERT INTO notes VALUES (1, 'ada', 'hello');
```

```sql works
RESET ROLE;
CREATE POLICY write_own ON notes FOR INSERT TO ada WITH CHECK (owner = current_user);
SELECT policyname, cmd, roles, qual, with_check FROM pg_policies WHERE tablename = 'notes';
```

`qual` is the rule for rows that are read, and `with_check` is the one for rows that are written. If a policy for `ALL` or `UPDATE` has no
`with_check`, its `qual` counts for both.

```sql works
SET ROLE ada;
INSERT INTO notes VALUES (1, 'ada', 'hello');
```

## RETURNING needs the right to read

The same insert with `RETURNING` fails, although the policy allows it:

```sql fails
INSERT INTO notes VALUES (2, 'ada', 'second') RETURNING id;
```

`RETURNING` reads the new row, and there is no policy for reading. Many libraries add `RETURNING` by themselves, so you see
an insert that works by hand and fails in the app:

```sql works
RESET ROLE;
CREATE POLICY read_own ON notes FOR SELECT TO ada USING (owner = current_user);
SET ROLE ada;
INSERT INTO notes VALUES (2, 'ada', 'second') RETURNING id;
```

## A row for somebody else

This one is the policy doing its work:

```sql fails
INSERT INTO notes VALUES (3, 'grace', 'not mine');
```

If the owner in your app comes from a setting or from a token, print that value first. When it is empty, it is equal to nothing, and
every insert is refused.

## Do not test as the owner

A superuser, a role with `BYPASSRLS` and the owner of the table are not checked, so everything works for them. Only `FORCE ROW LEVEL
SECURITY` makes the rules count for the owner too. Use `SET ROLE` as above.

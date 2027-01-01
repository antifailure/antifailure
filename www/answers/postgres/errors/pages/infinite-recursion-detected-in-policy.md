---
title: infinite recursion detected in policy for relation "members"
description: The policy asks the same table that it protects, so the check would start itself again. Move the question into a SECURITY DEFINER function.
message: infinite recursion detected in policy for relation "%s"
kind: access
related: relation-does-not-exist, cannot-insert-into-view, recursive-reference-must-not-appear-within
---
**The row level security policy reads the table that it protects. To read it, Postgres would have to apply the policy again, and
again.** Put the question into a function with `SECURITY DEFINER` that belongs to the owner of the table, and call it in the policy.

```sql setup
CREATE TABLE members (team integer, login text, role text);
INSERT INTO members VALUES (1, 'ada', 'admin'), (1, 'grace', 'member'), (2, 'alan', 'admin');
ALTER TABLE members ENABLE ROW LEVEL SECURITY;
CREATE ROLE ada;
GRANT SELECT ON members TO ada;
```

"You see the members of your own teams" sounds simple:

```sql setup
CREATE POLICY same_team ON members USING (
  team IN (SELECT team FROM members WHERE login = current_user)
);
```

Creating it gives no error. The first query does:

```sql fails
SET ROLE ada;
SELECT * FROM members;
```

## The fix

The function runs with the rights of its owner. The owner of a table is not held back by its policies, so the circle is broken:

```sql works
RESET ROLE;
CREATE FUNCTION my_teams(who text) RETURNS SETOF integer
LANGUAGE sql STABLE SECURITY DEFINER SET search_path = pg_catalog, public, pg_temp
AS 'SELECT team FROM public.members WHERE login = who';

DROP POLICY same_team ON members;
CREATE POLICY same_team ON members USING (team IN (SELECT my_teams(current_user)));

SET ROLE ada;
SELECT * FROM members;
```

`current_user` is handed over from outside. Inside the function it would be the owner. The fixed `search_path` keeps others from
slipping in a table of their own.

Anybody who may call the function can also call it with another name, and learns the team numbers of that person. If this matters to
you, let the function read the user from the same place as your policies, and not from an argument.

If you set `FORCE ROW LEVEL SECURITY`, policies count for the owner too, and the circle is back, unless the owner is a
superuser or has `BYPASSRLS`.

## Two tables that ask each other

The same happens when the policy of `teams` reads `members`, and the policy of `members` reads `teams`. The message then names only one
of the two. One function in one of the policies is enough.

## You may not notice it as an admin

A superuser and the owner skip all policies, so the query works for them. Test with the role that your app uses:

```sql works
RESET ROLE;
SELECT count(*) FROM members;
```

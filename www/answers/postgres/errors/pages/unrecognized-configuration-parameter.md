---
title: unrecognized configuration parameter "app.user_id"
description: Postgres does not know this setting. A typing mistake, another version, or a setting of your own that this session never set. Fixes for each.
message: unrecognized configuration parameter "%s"
kind: setting
related: invalid-value-for-parameter, permission-denied-to-set-parameter, parameter-cannot-be-changed-without-restarting-the-server
---
**There is no setting with this name in this session. If the name has a dot in it, it is probably one of your own, and nobody has set it on this connection yet.** It can also belong to an extension that is not loaded. Otherwise it is misspelled, or your version does not have it.

## A setting of your own

Policies for row-level security often read who is signed in from such a setting:

```sql fails
SELECT current_setting('app.user_id');
```

With `true` as the second argument, you get `null` and no error:

```sql works
SELECT current_setting('app.user_id', true) IS NULL AS not_set;
```

```sql works
SET app.user_id = '42';
SELECT current_setting('app.user_id');
```

## Null the first time, empty after that

If you set it only for a transaction, it does not go back to "not set" afterwards. It becomes an empty text. With a connection pool, the same code sees both:

```sql works
BEGIN;
SET LOCAL app.tenant = '7';
COMMIT;
SELECT current_setting('app.tenant', true) = '' AS empty_now;
```

So a policy with `current_setting('app.tenant', true)::integer` works on a fresh connection and fails on a used one. Turn the empty text into `null` first:

```sql works
SELECT NULLIF(current_setting('app.tenant', true), '')::integer IS NULL AS safe;
```

## A typing mistake

```sql fails
SET statment_timeout = '5s';
```

Look for the name in the list:

```sql works
SELECT name FROM pg_settings WHERE name LIKE '%timeout%' ORDER BY name LIMIT 5;
```

With a dot in the name, a typing mistake is not found. Postgres takes `SET ap.user_id = '42'` as a new setting, and the policy still sees nothing.

## Another version

A dump from a newer server can start with a setting that an older one does not know. Postgres 17 brought `transaction_timeout`, for example:

```sql fails to=16
SET transaction_timeout = 0;
```

Restore into the same or a newer version. If only this line fails and all others go through, you can leave it out.

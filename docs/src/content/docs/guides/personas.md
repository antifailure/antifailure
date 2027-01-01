---
title: Test users
description: Set up the users that agents sign in as, and choose how each one is created and signs in.
sidebar:
  order: 10
---

A test user is an account in your app that an agent signs in as. Antifailure creates it
in the temporary copy of your app, so you never use a real customer's account. List them
under `personas` in `antifailure.yaml`:

```yaml
personas:
  - name: owner
    email: owner@example.test
    role: admin
    login: password

  - name: member
    email: member@example.test
    role: member
    login: magic_link

  - name: secured
    email: secured@example.test
    role: member
    login: totp
    mfa: true
    attributes:
      plan: free
      onboarded: "false"
```

| Setting | Default | What it does |
| --- | --- | --- |
| `name` | none | The name that workflows use. |
| `email` | `<name>@example.test` | The sign in address. `example.test` can never receive real mail. |
| `phone` | a number starting `+1 555 01` | For `sms_code`. These numbers are reserved and reach nobody. |
| `role` | none | Your app's own name for the role. |
| `login` | `password` | How the user signs in. |
| `mfa` | `false` | Also set up a one time code secret. |
| `sign_in_path` | none | Where this user's sign in form is. |
| `session_storage` | detected | `cookie` or `local_storage`, for `login: session`. |
| `attributes` | none | Extra values your app reads, such as a plan. |

## How a user signs in

| `login` | What the agent does |
| --- | --- |
| `none` | Does not sign in. Use it for a public page or an app with no accounts. |
| `password` | Types the password. |
| `magic_link` | Waits for the email and opens the link. |
| `email_code` | Waits for the email and types the code. |
| `sms_code` | Types the code from the text message. |
| `totp` | Types the password, then a code from an authenticator secret. |
| `session` | Skips the sign in page. The environment makes a session. For hosted Supabase. |

Emails and texts are read from [the inbox](/docs/guides/inbox), so set your mail or SMS
provider to `capture` in the [network rules](/docs/concepts/egress).

A workflow always names a test user. For a public page, use one with `login: none`. No
account is created for it.

### How a sign in is judged

A field is found by its label, its placeholder, its title or its `name`. A form with a
label and a button such as *Sign in* or *Continue* is tried before one that only asks
for an address.

A sign in is refused in two cases:

- The server answered the request that carried the password or the code with a status from
  400 to 499, and the form is still there after a real wait.
- The page where the workflow starts leads to the same sign in form again.

In every other case the words on the page decide, such as *Sign out*, *Dashboard* or
*Invalid password*. When the form is still there although a word says that the user is signed
in, the report says so. A workflow that starts on the page with the sign in form is judged by
the words alone, so it can test what a refused sign in looks like. So is one whose user is
shown a page with a word such as *Sign out* after the button was pressed.

### `sign_in_path`

The agent looks for a sign in form where the workflow starts, then in the usual places. If
this user signs in somewhere else, say where:

```yaml
personas:
  - name: operator
    role: owner
    login: password
    sign_in_path: /admin
```

### `attributes`

Use these to reach a state that is slow to click through, such as a user who has not
finished onboarding. A value goes in the column with its name. If there is none, it goes in
your users table's JSON column, which is `raw_user_meta_data` on Supabase. If there is no
place for it, `af up` stops with an error.

## Where the account is created

Antifailure picks an adapter from your packages and your database, and what it finds in the
database wins. Set `auth.adapter` to choose one yourself.

| Adapter | Where the user is created | Chosen when |
| --- | --- | --- |
| `direct` | Your own users table | You own authentication |
| `supabase` | Supabase's `auth` schema, in the branch | `@supabase/supabase-js` and similar packages |
| `supabase_api` | A Supabase project's auth admin API | You set it, and give a project URL |
| `nextauth` | The NextAuth and Auth.js tables | `next-auth`, `@auth/core` |
| `clerk` | Clerk's API | `@clerk/nextjs` and similar packages |
| `auth0` | Auth0's Management API | `auth0`, `@auth0/nextjs-auth0` |
| `workos` | WorkOS User Management | `@workos-inc/node` |
| `seed` | A command you name | Nothing else fits |

If the address already exists, the account is updated. Passwords and secrets are derived
from the environment and the user's name, and are never stored. Each environment has
different ones.

### Your own users table

Name the columns if Antifailure does not find them:

```yaml
auth:
  adapter: direct
  table:
    name: accounts
    id: account_id
    email: email_address
    password: password_digest
    role: kind
    attributes:
      plan: subscription_tier
    timestamps: [created_at, updated_at]
```

A new user needs a value in every column that your table requires. When the database refuses
the user because one is missing, Antifailure fills in what it can tell from the column's name:
the test user's name for `name` or `username`, `0` for a counter, the current time for
`created_at` and the like, and `false` for a yes or no. A column such as `is_active` gets
`true`, so that the user can sign in. Your defaults and triggers come first.

Any other required column stops the run, and the message names it. Examples are a second
password column, `can_sign_in`, the end of a trial, or the key of a row in another table. Write its value
under `attributes`, or create the users with a command of your own and `adapter: seed`.

Passwords are hashed with bcrypt at cost 10. If your app has password rules, state them so
the generated password fits:

```yaml
auth:
  password:
    min_length: 16
    forbid: "!"
```

### Clerk, Auth0 and WorkOS

These create users through the provider's API, so you need a development or sandbox tenant:

```yaml
auth:
  adapter: clerk
  token_env: CLERK_SECRET_KEY
  sandbox: true
```

`token_env` is the name of the variable that holds the admin key. **Set `sandbox: true`
only if the key belongs to a tenant that is not production.** Without it, Antifailure
refuses to create users:

```
AF-DB-020 Test users cannot be created, because clerk only creates users
through its own API and no sandbox tenant is set.
```

`af init` never sets it for you.

- **Use one admin key per tenant.** The password is derived from the key. Two environments
  with different keys for one tenant overwrite each other's passwords.
- If you change the key, the next `af up` sets the new passwords. An empty key is refused
  with `AF-DB-025`.
- **`af down` leaves these accounts in the tenant**, because another environment may use
  them. To remove one, delete the user in the provider. The next `af up` creates it again.

| Provider | Where to delete the user | API |
| --- | --- | --- |
| Clerk | Users | `DELETE /v1/users/{id}` |
| Auth0 | User Management, then Users | `DELETE /api/v2/users/{id}` |
| WorkOS | User Management, then Users | `DELETE /user_management/users/{id}` |
| Supabase | Authentication, then Users | `DELETE /auth/v1/admin/users/{id}` |

### Your own command

```yaml
auth:
  adapter: seed
  seed: npm run seed:persona
```

The command runs once for each test user, with these variables:

| Variable | What it holds |
| --- | --- |
| `AF_PERSONA_NAME` | The user's name |
| `AF_PERSONA_EMAIL` | The address |
| `AF_PERSONA_PHONE` | The number, for `sms_code` |
| `AF_PERSONA_ROLE` | The role |
| `AF_PERSONA_LOGIN` | How the user signs in |
| `AF_PERSONA_PASSWORD` | The password it must end up with |
| `AF_PERSONA_TOTP_SECRET` | The base32 secret to enroll, when `mfa` is set |
| `AF_PERSONA_MFA` | `1` when a second factor is wanted |
| `AF_PERSONA_ATTRIBUTES` | The attributes, as a JSON object |
| `AF_DATABASE_URL` | The database to write to, also as `DATABASE_URL` |

- It must be safe to run twice, because it runs again on every branch.
- It must exit with an error if it did not create the account.
- It can print the account's id on its last line.

## Real sessions are removed

A real session in the copy could still sign in as a customer. So Antifailure empties the
session and token tables, whatever your test users are:

1. When it makes a masked copy, before the copy can be used.
2. In every branch of that copy, before a migration or your app runs on it.
3. In the same branch once more, after your migrations have run.

If a table cannot be emptied, the run stops with `AF-DB-053` and removes the environment.
A database that Antifailure cannot prove it made is not deleted. The message then names it and
says that it can still hold real people's sessions. Delete it where your databases are hosted,
or empty its session tables there. Until then it counts against the change, in this run and in
every later `af down` from the same checkout.

A database that may be production itself is never emptied, deleted or replaced. The run stops,
your services are removed and the database stays. Do not delete it before you have made sure
that it is a copy. Antifailure compares the address of the copy with the one in
`database.source_url_env`:

- **The two are the same.** Changing the address does not take this back, because one server can
  have several names. If the database really is a copy, delete it where your databases are hosted
  and run `af up` again. If it may be production, leave it there, correct your settings, and use
  another git branch for the app copy, for example with `af up --branch <name>`.
- **The two cannot be compared.** Correct the address and run `af up` again, which compares them
  once more. If it is a copy, delete it where your databases are hosted and run the command again.

Before a database is deleted, Antifailure also asks your provider for that very database. If
somebody renamed it, or made it the main branch of its Neon or Xata project, it is not deleted,
and the message says what it is called now. If the provider does not answer, or your settings
name another project now, nothing is emptied or deleted either: run the command again later. If you
changed the database provider or its project on purpose, run `af down` once with the old settings.

A new masked copy is compared in the same way before anything is written to it. If it may be
production, the refresh stops and the database is not deleted. An `af up` that made the refresh
because it was due stops too, and an app copy that is up stays up. Correct your settings, and delete
the new copy where your databases are hosted, once you are sure that it is not production. A
later refresh can remove a new copy that was kept, once it is some hours old (with Docker after 15
minutes), and only if it carries the name or the mark that Antifailure gives its copies.

Without the login of production there is nothing to compare, and `af down` removes a database
that this checkout made as usual, unless an earlier run found that it may be production.

Antifailure knows the tables of Supabase Auth, Auth.js, Better Auth, Lucia,
`connect-pg-simple`, Django, Rails, Laravel, Doorkeeper and Phoenix. In the `accounts` table
of Auth.js and Better Auth it clears the provider's tokens and keeps the rows. It never
guesses about another table. The report of `af ci` and the output of `af up` say what was
emptied, with the number of rows, and name what looks like it holds sessions and was not.

**List your own tables**, or they stay in the copy:

```yaml
auth:
  sessions: [app_sessions, api_tokens]
  keep_sessions: [visits]
```

`keep_sessions` is for a table that looks like it holds sessions and does not, also for one of
yours that looks exactly like a framework's. It is never emptied, and the report names it. If it
would lose rows all the same, because they are deleted together with a session, the run stops
before anything is emptied. The message names both tables and what to change.

- **Do not list a table of revoked tokens.** When it is empty, those tokens are valid again.
- If a migration renames a table in `sessions`, list both names. The old one is emptied
  before the migration runs. A table that has only its new name in the list is emptied after
  your services have started, and the report says so.
- Names have to match in upper and lower case. If the copy has no table with a name in
  `sessions`, the output says so. Such a copy is not published to a store. To publish one,
  list only tables that your production database has.
- List tables, not views. If a name in `sessions` is a view, the run stops, because the
  sessions are in the tables behind it.
- If a migration renames a table and leaves a view under the old name, the run stops, also
  with both names in the list. Rename the table without the view first. When production has
  the new name, take the old one out of the list. Then a later migration can add the view.
- Only Postgres is emptied. If a MySQL datastore has a table that looks like it holds
  sessions, the report names it. Give its columns a masking rule.
- The check with the previous release uses the lists of both releases.
- A change to either list needs a new masked copy. Run `af golden refresh`.
- `af up` on an environment that is running signs everybody out of it.

If another table refers to a session, its foreign key decides what happens to those rows,
as when a session ends in your app. A reference that forbids the removal is set to null. The
report names each table that lost rows or a reference. If a reference cannot be null, the run
stops and names the table to add to `auth.sessions`.

Row level security does not get in the way when the login of the copy owns the table, even
with `FORCE ROW LEVEL SECURITY`. Antifailure lifts the force while it empties the table and
puts it back. A login that may not see every row stops the run.

A materialized view over one of these tables is filled again. If that fails, the run stops
and names the view. If a view calls a function of your app, or can store statistics of the
database, nobody can say whether it is clean. In an environment the report names that view if
there were sessions to remove, and again at every later start on the same database. Such a
copy is not published, and the check with the previous release stops.

The query planner keeps values of a column in its statistics. Antifailure takes them again
for every table and view that it emptied. If an old value can be left there, or your login
cannot see whether one is, the run stops and names the table.

Your own triggers and rules do not run while sessions are removed. One that keeps a history
would write the tokens down again. Your foreign keys go on working, and each trigger is as it
was afterwards. If the login may not switch one off, the run stops and names it.

A masked copy that an older version made is not used, because it can hold sessions. `af up`
says so. Make a new one with `af golden refresh`, then remove the old one with `af golden gc --yes`.

### Sessions without a table

Some apps keep no session in the database. They sign it, as a JWT or a cookie, or they keep
it in Redis. Emptying tables does nothing for those. A session signed with your production
secret is valid in any environment that has the same secret, and one signed in the
environment is valid in production. **Give the environment a secret of its own** for names
such as `JWT_SECRET`, `AUTH_SECRET` and `SECRET_KEY_BASE`. Antifailure passes on the value
it finds and does not check whose it is. See [secrets](/docs/guides/secrets).

## Emailed codes on a Supabase branch

Antifailure turns off your production mail provider on each environment's Supabase branch.
If it cannot confirm that, `af up` stops, removes the environment and exits with
`AF-DB-050`. The branch then only has Supabase's own mailer. That mailer
[sends only to your project's team](https://supabase.com/docs/guides/auth/auth-smtp), at
two messages an hour. So a page that emails a code to a test user does not work.

**Use `login: session`.** `af init` drafts it when your code calls `signInWithOtp` with an
email and never `signInWithPassword`. The environment gets a code from the branch, verifies
it, and gives the browser the session. The report says that the sign in page was not used.

```yaml
personas:
  - name: owner
    email: owner@example.test
    role: admin
    login: session
    session_storage: cookie   # optional; detected from package.json when absent
```

**To test the sign in page itself, use `login: email_code`** and give the branch an SMTP
server of your own that Supabase can reach. Supabase accepting SMTP settings on a branch
project has not been tested.

`role` is written to `user_metadata.role`. The database role stays `authenticated`.

### Read a code yourself

```sh
af inbox wait --persona owner
```

This returns the newest code sent after the wait began, or after `--since <number>`. If none
arrives, it asks the branch for one, once. Supabase allows one code per address every 60
seconds, so it may have to wait, up to `--timeout`. `--no-mint` only waits. `af inbox list`
never makes a code.

The link in a code's message must lead to the environment's own address. If it does not, only
the code is shown.

Known limits:

- A message that arrives late can share a number with a code Antifailure made.
- Sign in by session was tested against simulated Supabase servers, and still has to be
  proven on a real branch.

Related: [workflows](/docs/guides/workflows), [the inbox](/docs/guides/inbox),
[user flow tests](/docs/concepts/agents).

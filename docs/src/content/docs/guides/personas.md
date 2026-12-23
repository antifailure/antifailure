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
| `google` | Presses your app's Google button. Antifailure answers in Google's place. |
| `github` | Presses your app's GitHub button. Antifailure answers in GitHub's place. |
| `oidc` | Presses your app's company login button. Antifailure answers in the issuer's place. |

Emails and texts are read from [the inbox](/docs/guides/inbox), so set your mail or SMS
provider to `capture` in the [network rules](/docs/concepts/egress).

A workflow always names a test user. For a public page, use one with `login: none`. No
account is created for it.

### Sign in with Google, GitHub or a company login

Your app may have no password form, only a button such as "Continue with Google".
Antifailure can test it without a Google account. Inside the environment,
Antifailure answers at Google's own addresses. Your app runs its normal sign in
code and needs no test setting.

This example has two people with different roles:

```yaml
services:
  - name: web
    path: .
    port: 3000
    env:
      - name: GOOGLE_CLIENT_ID
        value: any-value
      - name: GOOGLE_CLIENT_SECRET
        value: any-value

auth:
  adapter: direct
  table:
    name: users
    id: id
    email: email
    role: role

personas:
  - name: owner
    login: google
    role: administrator
  - name: member
    login: google
    role: member

workflows:
  - name: owner-sees-billing
    description: Open the billing page and see the invoices.
    persona: owner
    start_path: /billing
    expect: ["Invoices"]
  - name: member-has-no-billing
    description: Open the billing page and see that it is closed to members.
    persona: member
    start_path: /billing
    expect: ["Only administrators can see billing"]
```

1. `af up` creates both people in your `users` table, with their roles.
2. The agent opens your app and presses its Google button.
3. The browser shows a page called "Antifailure test sign in". It says that it is
   not Google, and it has one button for each person.
4. The agent presses `Sign in as owner`. Nothing is typed.
5. Your app gets a code, changes it for a token, and checks the token's signature
   against keys made for this environment.

For GitHub, use `login: github`. For a company login that uses OpenID Connect, use
`login: oidc` and name the issuer exactly as your app is given it:

```yaml
auth:
  url: https://login.example.com
personas:
  - name: owner
    login: oidc
```

With an Auth0 tenant you can set `auth.domain` in place of `auth.url`.

**Nothing reaches the real provider.** Antifailure adds `mock` rules for the
provider's sign in addresses, and `af explain` shows them. A rule of yours that
would open one of those addresses is refused when the file is read. If the browser
arrives at any other page, the workflow stops before anything is typed. To see
every request and who answered it, run `af net log`.

**Use placeholder credentials.** The client id and secret can be any text. Do not
put the real ones in the environment.

**Your app still does its own checks.** A code works once, for one app and one
return address. The state and nonce come back unchanged. If your app does not
compare them, Antifailure does not hide it.

**Return address.** Your app must ask to come back to the environment. Build that
address from `AF_PUBLIC_URL`, or from the request. The test sign in page refuses
any other address and names it.

**Accounts that already exist.** Auth.js refuses a Google sign in for an address
that has an account and no link to Google. For `google` and `github`, `af up` adds
that link in the table Auth.js uses. With `oidc` it does not, because the provider's
name is one you chose.

These do not work yet:

- A button that Google's own script draws, such as One Tap.
- Clerk, WorkOS, hosted Supabase or Auth0 asking Google for you. They ask from
  their own servers, which the environment does not contain. For Supabase, use
  `login: session`.
- Any response type except `code`.
- Roles that your app reads from the token. It carries the name and the address.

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
through its own API and no sandbox tenant is configured.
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

Masking does not remove session tokens, and a real one could still sign in as a customer.
So Antifailure empties the session and token tables of the adapter in use. **If your app
has its own, list them**, or they stay in the copy:

```yaml
auth:
  sessions: [app_sessions, api_tokens]
```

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

---
title: Personas
description: The users an agent signs in as, and how they come to exist.
sidebar:
  order: 10
---

A persona is a user of your application. Agents sign in as one, and different
roles see different things, which is the point.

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

`example.test` is a reserved domain that can never receive mail, so a persona
address is safe by construction even before capture mode is considered. A
persona that signs in by SMS gets a number from the `+1 555 0100` block, which
is reserved for fictional use, for the same reason.

## Login strategies

| Strategy | How the agent signs in |
| --- | --- |
| `none` | Does not sign in at all, for an application with no sign in or a page that is public. |
| `password` | Types the password. |
| `magic_link` | Waits for the mail, opens the link. |
| `email_code` | Waits for the mail, reads the code. |
| `sms_code` | Reads the code from the captured text. |
| `totp` | Types the password, then generates the code from the enrolled secret. |
| `session` | Does not use the sign in page: the environment makes the session and the runner installs it (hosted Supabase). |

Everything except `none` and `password` depends on capture mode: a magic link
that was really emailed is a link the agent cannot read, and a real address
receiving it is a person getting mail from a pull request.

### Sign in by an emailed code on a Supabase branch

An environment's Supabase branch is not allowed to send mail through your
production provider. A branch inherits its parent project's custom SMTP
settings, production's mail provider and credentials included, so at `af up`
Antifailure clears the custom SMTP settings on the environment's own branch
only, then reads them back to prove they are gone. If it cannot prove that,
`af up` stops, removes the environment and exits with `AF-DB-050`; Antifailure
sent no mail. What remains is Supabase's built-in mailer. Per Supabase's
documentation (https://supabase.com/docs/guides/auth/auth-smtp, read
2026-12-11) it refuses to deliver to addresses that are not part of the
project's team and is limited to 2 messages per hour. Supabase documents no
way to turn auth email off entirely, so Antifailure does not try. When the
application asks for a code (`signInWithOtp`) to a synthetic address, the
branch refuses it, the application turns that into an error, and its page never
shows the field the code goes in. The egress capture never sees the mail either,
because the application did not send it. So on a branch the page's own code
step cannot be driven, and nothing Antifailure does can change what the
application does with that error. There are two honest ways through.

**`login: session` (what `af init` drafts for a Supabase project).** The
environment signs the persona in and the page's sign in is not used. The engine
asks the branch's auth admin API (`generate_link`, with the branch's own service
role key, never production's) for a code, verifies it against the branch's own
`/auth/v1/verify` with the branch's publishable key (the call the page's
`verifyOtp` makes), and the runner installs the resulting session the way the
application's auth library keeps it: as the `sb-<ref>-auth-token` cookie in the
`@supabase/ssr` format (chunked past 3180 characters), or as the same key in
`localStorage` for `supabase-js` alone. The engine reads which from the
project's `package.json`; `session_storage: cookie` or `local_storage` on the
persona overrides it. The report says the session was installed and that the
sign in page was not used, so nobody mistakes it for the page flow.

```yaml
personas:
  - name: owner
    email: owner@example.test
    role: admin
    login: session
    session_storage: cookie   # optional; detected from package.json when absent
```

**`login: email_code` drives the page.** It works when the branch can deliver
mail, which means giving the branch a working SMTP server of your own (Supabase
documents branch secrets and the `[auth.smtp]` block of `config.toml`; the
Management API takes `smtp_host`, `smtp_port`, `smtp_user`, `smtp_pass` on
`PATCH /v1/projects/{ref}/config/auth`). Antifailure does not point a branch at
an SMTP sink of its own: Supabase's auth would have to reach that sink from
Supabase's network, and the capture runs on the machine that runs the
environment, a laptop or a runner with no public mail port, so nothing it hosts
is reachable from there. Whether Supabase accepts SMTP settings on a branch
project through that endpoint has not been measured.

#### The inbox contract

* `af inbox list` never makes a code. Reading the inbox must not use up GoTrue's
  60 second per address allowance, because the application's own request for a
  code is refused for as long as that allowance is spent.
* `af inbox wait --persona <name>` (or `--to <address>`) returns the newest code
  for that persona issued after the wait began, or after `--since <number>`. A
  code the application's own request or an earlier wait already replaced is
  never returned. When none has arrived it asks the branch's auth for one, once,
  and waits out GoTrue's cooldown inside `--timeout`; if the cooldown is longer
  than the time left it says how many seconds remain. `--no-mint` only waits for
  what arrives.
* The runner reads the inbox before it presses the button only to learn where
  the numbering stood, and asks for the code after the button, so the
  application's own request always comes first.
* A code is minted with `redirect_to` set to the environment's own address. A
  link whose redirect leads anywhere else is withheld and only the code is
  shown. At `af up` the branch's site URL and redirect allow list are set to the
  environment's address, on the environment's own branch only; the call is
  refused for production and for the default branch.
* Two waits for one persona at the same time share one code.

A persona's `role:` is the application's own word for the role. On Supabase it is
written to `user_metadata.role`, and the database role in the token
(`auth.users.role`) is always `authenticated`, because the database API runs every query
as that role and an application role such as `member` is not a database role.

Known limits: a code made by the engine is numbered one above everything the
inbox holds, so a capture that arrives later can share a number with it; and
all of this was written against fake auth and management servers, so a run on a
real branch is still to be proven.

`af init` writes `login: session` for the personas when the project has a
Supabase directory and the source calls `signInWithOtp` with an email and never
`signInWithPassword`, and `login: email_code` with the sign in page's `sign_in_path` when it
finds one for the same source without one.

A persona set to `none` has no account, so nothing is created for it and your
application does not need anywhere to put one. That is the shape an API with no
sign in has, and until it was actually run, such a manifest was refused with
"no users table could be found" for an account that was never going to be used.
A workflow still has to name a persona, because a workflow runs as somebody
even when that somebody is a visitor who never signed in.

## Where personas come from

They are created before the agents run, by an authentication adapter, and the
adapter is chosen for you. A repository that depends on `@supabase/supabase-js`
gets the Supabase adapter written into its manifest by `af init`; at run time
the engine looks at the branch's actual schema, and what it finds there wins,
because a table is a fact and a dependency list is an intention.

| Adapter | Where the persona is created | Chosen when |
| --- | --- | --- |
| `direct` | Your own users table | You own authentication |
| `supabase` | Supabase's `auth` schema, in the branch | `@supabase/supabase-js` and friends |
| `supabase_api` | A Supabase project's auth admin API | You set it, and give a project URL |
| `nextauth` | The NextAuth and Auth.js tables | `next-auth`, `@auth/core` |
| `clerk` | Clerk, through its backend API | `@clerk/nextjs` and friends |
| `auth0` | Auth0, through the Management API | `auth0`, `@auth0/nextjs-auth0` |
| `workos` | WorkOS User Management | `@workos-inc/node` |
| `seed` | A command you name | Nothing else fits |

Provisioning is idempotent and reconciles rather than duplicates. That matters
because a golden is a masked copy of production, so a persona's address may
already be there as a real user who has since been masked. Two rows with one
email is a broken fixture that looks exactly like a broken application, and
takes a day to find. Running twice is safe, which is also what lets a persona
be created once in the golden and reconciled again on every branch.

Passwords and TOTP secrets are derived from the environment and the persona
name, never stored and never transmitted. The adapter that writes the hash and
the runner that types the password compute the same value independently. Two
branches of the same repository therefore have different passwords for the same
persona, and neither is a secret that outlives its branch.

## Sessions do not survive

Masking rewrites a customer's name and address. It does not touch the row in
`auth.sessions` that still authenticates as them, because a session token is
not personal data by any rule a scanner applies. A branch published with those
rows intact hands anybody who can reach it a working login belonging to a real
person.

So provisioning empties the session and token tables of whichever scheme is in
use, every time. If your application keeps its own alongside the framework's,
name them:

```yaml
auth:
  sessions: [app_sessions, api_tokens]
```

## Hosted providers

Clerk, Auth0 and WorkOS will not accept a row written into a table, because the
table is not in your database. Personas are created through their APIs instead,
and they need somewhere that is not production to create them:

```yaml
auth:
  adapter: clerk
  token_env: CLERK_SECRET_KEY
  sandbox: true
```

`token_env` is the name of the variable holding the admin key, never the key
itself. `sandbox: true` says that the tenant the key belongs to is a
development instance, a sandbox or a staging environment. Without it,
provisioning refuses:

```
AF-DB-020 Personas cannot be provisioned because clerk creates users only
through its own API, and no sandbox tenant is configured.
```

That refusal is deliberate and `af init` will never set `sandbox` for you. The
only tenant left to fall back to is the production one, and a persona created
there is a real user of your real product with a password Antifailure
generated. It is the one setting that has to come from a person.

### A hosted persona's credentials

A hosted provider keeps one account per address, so every environment that
reaches the tenant uses the same account. Its password and second factor are
derived from the tenant's admin token, the one `token_env` names, so every
environment arrives at the same values and one environment's `af up` does not
lock another out. Two rules follow from that.

- Environments that share a tenant share its admin token. Two environments
  that reach one tenant with different tokens, such as two Auth0 machine to
  machine clients, derive different passwords and overwrite each other's on
  every `af up`.
- Rotating the admin token changes every persona's password. The next `af up`
  finds each account and sets the new one, so there is nothing to do by hand.

An empty admin token is refused with AF-DB-025 rather than used.

### What `af down` leaves in the tenant

`af down` does not delete a hosted persona, because the account does not belong
to one environment: another environment reaching the same tenant may be signed
in with it. So one account per persona address stays in the tenant after the
last environment is gone. To remove it, delete the user with that address in the
provider's dashboard or through its admin API, and the next `af up` creates it
again:

- Clerk: Users in the development instance, or `DELETE /v1/users/{id}`.
- Auth0: User Management, then Users, or `DELETE /api/v2/users/{id}`.
- WorkOS: User Management, then Users, or `DELETE /user_management/users/{id}`.
- Supabase: Authentication, then Users, or `DELETE /auth/v1/admin/users/{id}`.

## An application that owns its users

With no `auth` block the engine looks for a users table and reads its columns.
Where the names are not ones it would guess, say them:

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

Passwords are hashed with bcrypt at cost 10, which is what most frameworks
write. If your application's rules are stricter than the generator, say so, and
the generated password is shaped to fit rather than being refused at sign in:

```yaml
auth:
  password:
    min_length: 16
    forbid: "!"
```

## `seed`

For anything else. The command runs once per persona, against the branch, with
the persona in its environment:

```yaml
auth:
  adapter: seed
  seed: npm run seed:persona
```

| Variable | What it holds |
| --- | --- |
| `AF_PERSONA_NAME` | The persona's name |
| `AF_PERSONA_EMAIL` | Its address |
| `AF_PERSONA_PHONE` | Its number, for `sms_code` |
| `AF_PERSONA_ROLE` | Its role |
| `AF_PERSONA_LOGIN` | Its login strategy |
| `AF_PERSONA_PASSWORD` | The password it must end up with |
| `AF_PERSONA_TOTP_SECRET` | The base32 secret to enrol, when `mfa` is set |
| `AF_PERSONA_MFA` | `1` when a second factor is wanted |
| `AF_PERSONA_ATTRIBUTES` | The attributes, as a JSON object |
| `AF_DATABASE_URL` | The branch to write to, also as `DATABASE_URL` |

Two rules. It must be idempotent, because it runs again on every branch. And it
must exit non zero if it did not create the account, because an exit code of
zero is read as "the persona exists", and an agent told about an account that
was never created reports the application refusing a correct password.

It can print the account's identifier on its last line, and that is recorded.
Anything else it prints is ignored unless it fails, in which case its output is
what explains why.

## `sign_in_path`

Where this persona's sign-in form is, when it is not where the workflow starts.

```yaml
personas:
  - name: operator
    role: owner
    login: password
    sign_in_path: /admin
```

The runner looks for a sign-in form at the workflow's start path first, then at
the usual paths. That is right for the persona the workflow acts as, and wrong
for one whose form is somewhere else on the same origin: an operator portal at
`/admin` beside a console that answers every other route with the console's own
sign-in screen. Without this the runner finds the console's email field at the
start path and types an operator's address into the wrong form. A persona's own
path is tried ahead of the workflow's.

## `attributes`

Anything your application reads to decide what a user sees: plan, feature
flags, onboarding state. An attribute with a column of its own goes there; the
rest go to the scheme's JSON column, which for Supabase is
`raw_user_meta_data`. An attribute with nowhere to go is an error rather than a
silent omission, because a persona quietly in the wrong state fails a workflow
for a reason nobody can see.

Use them to reach states that are otherwise hard to arrange. A persona that has
never onboarded is one line here and twenty minutes of clicking otherwise.

Related: [workflows](/docs/guides/workflows), [the inbox](/docs/guides/inbox),
[agents](/docs/concepts/agents).

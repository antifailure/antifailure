---
title: SCIM provisioning
description: Users and groups managed by your identity provider, with deprovisioning that actually removes access.
sidebar:
  order: 4
---

Your identity provider creates, updates and removes members here, so that
somebody who leaves loses access without anybody remembering to do it.

SCIM 2.0, Users and Groups. This is an enterprise feature; it lives in
`ee/web/scim`, under the Antifailure Enterprise License, and the community build
does not contain it.

## Connecting

Your provider needs two things:

```
Base URL   https://<your-control-plane>/scim/v2
Token      a bearer token issued per organisation
```

Create the token in the control plane. Only its hash is stored, so it is shown
once. Tokens can be given an expiry and rotated: two are live during the
overlap, because a cutover means provisioning is broken for however long it
takes somebody to paste the new value into the identity provider.

Map a stable identifier to `externalId` and send it with every create and every
update. Two people must never have the same one, also years apart, so do not take
it from the address or the user name. Those are given to somebody new after a
person leaves, and then nothing tells the two apart.

For Microsoft Entra ID, map `objectId` to `externalId` for users. Microsoft's
[example table](https://learn.microsoft.com/en-us/entra/identity/app-provisioning/use-scim-to-provision-users-and-groups)
maps `mailNickname` instead, and the same page says that its value may not be
unique in the directory. The object ID is
[the immutable identifier](https://learn.microsoft.com/en-us/entra/identity-platform/id-token-claims-reference)
of a user account.

You can add or change the identifier while a user is active, and they keep their
account. If a user is reactivated without an identifier, or with another one than
before, they can get a new account here. Their earlier role and history then stay
on the old one. [The table below](#when-an-address-is-used-again) has each case.

Check this for Okta. Its [SCIM reference](https://developer.okta.com/docs/api/openapi/okta-scim/guides/scim-20/)
shows `externalId` in the request that creates a user and not in the sample that
updates one.

What is supported is published where a client will look for it:

```sh
curl -H "Authorization: Bearer <token>" \
  https://<your-control-plane>/scim/v2/ServiceProviderConfig
```

`patch`, `filter` and `etag` are supported. `bulk`, `sort` and `changePassword`
are not, and say so.

## What each operation does here

| SCIM | Effect |
| --- | --- |
| Create a user | An account and a membership, with the default role. They can sign in once the domain of their address [is verified](#verify-your-domain-first). |
| `active: false` | **The membership is deleted and every live session is revoked**, in the same transaction. |
| `active: true` | The membership is restored with the default role, on the same account when [the identifier shows that it is the same person](#when-an-address-is-used-again). |
| Delete a user | The same as deactivation, and the SCIM resource goes too. Terminals and assistants the person had connected have to be connected again if they return. The account row stays. |
| Change `userName` | The directory entry changes. The address somebody signs in with follows only as described below. |
| Create a group | A group. Members are recorded whether or not those users exist here yet. |
| Add a group member | Recorded. If the user does not exist yet, the reference is kept and resolved when they arrive. |

### Verify your domain first

A directory can name any address, so an address alone says nothing about who
reads its mail. Verify your domain in the single sign-on settings. From then on
the people your directory created can sign in with single sign-on or a sign-in
link.

You can connect the directory before that. Every person is created and shown on
the Members page, and their accounts start working when the domain is verified.
Until then they cannot sign in to your organization.
Somebody who is already a member through GitHub is linked by address and keeps
signing in with GitHub.

### Deactivation removes the membership

The cost: a role you set by hand here is not remembered across a deactivate and
reactivate cycle. Somebody promoted to admin and then deactivated comes back as
a member. That is the right trade against a departed employee keeping access,
and mapping the role from a group avoids it entirely.

Sessions are revoked in the same transaction as the membership, not by a job
that runs later. Deprovisioning that took effect at the end of somebody's
current session would mean a person removed at nine still reading data at five.

Everybody who signs in here with the address of the entry is removed with it,
so a second account made with GitHub does not stay behind. That includes the
address the person had before you renamed them, unless the directory has another
user for that account by then.

Some entries shared one account with another entry before each had its own.
Removing one of those answers 403 while the other entry still has access, and
names it. Deactivate the named entry first, then this one. If you want to
reactivate the named entry afterwards, make sure that it has an `externalId`
before you deactivate it.

The only owner cannot be removed or deactivated. The answer is a 403, and nothing
changes. The audit log records it, and the Members page says that your directory
removed this person and that another owner is needed. Make somebody else an
owner, then remove the person in your provider again.

### When the sign-in address changes

An account can belong to more than one organization, and a sign-in link is sent
to its address. So a changed `userName` changes that address only when all of
this is true:

- your directory or your single sign-on created the account
- the account is in no other organization and in no other directory
- your organization has verified the domain of the present address and of the
  new one

Otherwise the entry in the directory changes and the account keeps its address.
The name follows your directory while the first two are true. A GitHub account
always gets both from GitHub. The audit entry says for each change whether the
account and its address were `changed` or `kept`.

### When an address is used again

Providers give an address to somebody new after a person leaves. What tells the
two apart is `externalId`, so send it. Without two identifiers that are the same,
an account that was removed is never given back, and the person gets a new one:

| What your provider does | What happens here |
| --- | --- |
| Deletes a user and creates them again with the same `externalId` | The same account |
| Deletes a user and creates one with another `externalId`, or without one before or now | A new account |
| Reactivates a user who has an `externalId`, and says only `active` or sends the same one | The same account |
| Reactivates a user with another `externalId`, a first one, or none where it sent one before | A new account for that entry |
| Reactivates a user and never sent an `externalId` | A new account if you have verified the domain of the address, or if the earlier account is also in another organization. Otherwise the same account |
| Creates a user with the old address of somebody it renamed | A new account |
| Renames a user to the address of a member it has not created | 409 `uniqueness` |

An `externalId` that is empty or only spaces counts as none. When an entry leaves
its earlier account, the Audit page shows the reason under the action, and the
export has it in `earlierAccountLeft`. The earlier account loses its membership, its sessions, and
the terminals and assistants it had connected to your organization.

Verify your domain, and send an `externalId` for everybody while they are active.
Without either, nothing can tell a person who returns from somebody new with the
same address, and a reactivated entry keeps the account it had.

Somebody who gets a new account has their membership at once and signs in with
single sign-on or a sign-in link. That needs a verified domain. Until then they
cannot sign in to your organization, and what helps is that an administrator
[verifies the domain](#verify-your-domain-first). A role you set by hand on the
account before is not carried over, and a GitHub sign-in still opens the old
account, which is not a member any more.

To bring the GitHub account back, invite the person at another address of theirs
and have them open the link while signed in with GitHub. An invitation to their
work address is refused, because the new account is a member with it.

They are then two members and take two seats. To go back to one, remove the
GitHub account on the Members page. Your directory does not add it again. A sync
from GitHub does, if the person is in your GitHub organization. The member your
directory provides has no Remove button there. It leaves when you deactivate the
person in your directory, and that removes both accounts.

Once you have verified the domain, an address opens the account of the active user
your directory has under it now. The account of somebody who was renamed,
deactivated or deleted is not opened by that address, also not in another
organization they belong to. If they joined with GitHub, they still sign in there
with GitHub. Single sign-on answers `AF-EE-SSO-003` for a deactivated user, and
`AF-EE-SSO-004` until your directory has a user with that address.

If the person who left was never in your directory, create a user with their
address there and deactivate it before you give the address to somebody else. That
removes them here, and the address stops opening their account.

A sign-in link opens only the account it was sent for. If the address goes to
somebody else before it is opened, it stays shut, and the person asks for another
one.

If the organization whose directory created an account is deleted, the address
stops opening it. It opens again when another organization the person belongs to
has verified the domain.

### Before you upgrade an installation that has a directory

Version 0058 of the database applies the rules above to the accounts that are
there. Most people notice nothing. Some have to be added to the directory again:

- **Who:** members whose directory user was deleted, and who came back later with
  single sign-on. That includes everybody in a company that stopped using its
  directory and deleted the users.
- **What they see:** no sign-in link arrives, and single sign-on answers
  `AF-EE-SSO-004`. Somebody who joined with GitHub still signs in with GitHub.
- **What to do:** add the person to the directory again. They get a new account
  and sign in with it.

If the company has no directory any more, delete the person's membership after the
upgrade, as `antifailure_admin`. The next single sign-on gives them a new account.
Make somebody else an owner first if this is the only one.

```sql
DELETE FROM members m USING users u, organizations o
WHERE u.id = m.user_id AND o.id = m.org_id
  AND u.email = 'ada@example.com' AND o.slug = 'acme' AND m.role <> 'owner';
```

Everybody whose directory account has an address on a domain you have not verified
also stops getting sign-in links. Verify the domain before the upgrade.

This query lists all of them, and an empty answer means that nobody is affected.
It only reads. Run it before the upgrade, as `antifailure_admin`: the role the
application uses sees no rows and would give an empty answer too.

```sql
WITH account AS (
  SELECT u.id, u.email, u.identity_source, d.org_id AS company
  FROM users u
  LEFT JOIN sso_domains d ON d.verified_at IS NOT NULL AND d.domain = substring(u.email from '[^@]*$')
  WHERE u.closed_at IS NULL AND EXISTS (SELECT 1 FROM members m WHERE m.user_id = u.id)
), judged AS (
  SELECT a.*,
    a.identity_source <> 'github' AND NOT (
      EXISTS (SELECT 1 FROM scim_resources e WHERE e.org_id = a.company AND e.user_id = a.id)
      OR EXISTS (SELECT 1 FROM members m WHERE m.org_id = a.company AND m.user_id = a.id
                 AND m.source IN ('sso', 'scim'))) AS not_verified,
    (EXISTS (SELECT 1 FROM scim_resources e WHERE e.org_id = a.company AND e.user_id = a.id)
      OR (a.identity_source = 'scim' AND EXISTS (
        SELECT 1 FROM members m WHERE m.org_id = a.company AND m.user_id = a.id
          AND m.source IN ('sso', 'scim'))))
      AND NOT EXISTS (SELECT 1 FROM scim_resources e WHERE e.org_id = a.company AND e.user_id = a.id
                      AND e.active AND e.user_name = a.email) AS not_in_directory,
    EXISTS (SELECT 1 FROM scim_resources e JOIN users holder ON holder.id = e.user_id
            WHERE e.org_id = a.company AND e.user_name = a.email
              AND holder.email = a.email AND holder.id <> a.id) AS address_of_another_user
  FROM account a
)
SELECT email,
       (SELECT string_agg(o.slug, ', ' ORDER BY o.slug) FROM members m JOIN organizations o ON o.id = m.org_id
        WHERE m.user_id = judged.id) AS organizations,
       not_verified, not_in_directory, address_of_another_user
FROM judged
WHERE not_verified OR not_in_directory OR address_of_another_user
ORDER BY email;
```

| Column | What helps |
| --- | --- |
| `not_verified` | The organization whose directory has the person verifies the domain of the address |
| `not_in_directory` | Sign in with GitHub, for somebody who joined with it. Otherwise add the person to the directory again, if they still work there |
| `address_of_another_user` | Nothing to do: the directory has given the address to another user, and it opens their account |

### Group membership can arrive before the user

Okta and Entra ID both send group membership naming users they have not created
yet. An implementation that resolves the reference at write time either drops
the member silently or rejects the request, and both leave the group
permanently missing somebody while every response was a 200.

Here the reference is stored as it arrived and resolved when the user is
created. Until then the group reports the member using the provider's own
identifier, because reporting a smaller group than the provider believes is how
a reconciliation job decides to add everybody again.

## PATCH, and why your provider's shape works

RFC 7644 describes one operation shape. Providers send at least five. All of
these are handled, and every one of them is a real message:

```jsonc
// Okta deactivating somebody: no path, attributes inside the value
{"op": "replace", "value": {"active": false}}

// Entra ID: capitalised op, and the boolean sent as a string
{"op": "Replace", "path": "active", "value": "False"}

// Entra ID again: the value wrapped in the multi-valued shape
{"op": "Replace", "path": "active", "value": [{"value": "False"}]}

// Removing one group member, with a filter inside the path
{"op": "remove", "path": "members[value eq \"<id>\"]"}
```

The string `"False"` is the one that quietly does nothing elsewhere: it is
truthy, so an implementation writing `Boolean(value)` deactivates nobody while
answering 200 to everything.

An operation this server does not understand is a **400 with a `scimType`**, not
a skip. A skipped operation returns 200 and your provider records the change as
applied; the first time anybody notices is when a departed employee still has
access. Profile attributes this schema does not keep (`title`, `department`,
`locale` and similar) are accepted and ignored on purpose, and are listed by
name in the code so that "ignored deliberately" and "not understood" stay
distinguishable.

## Filters

```
GET /scim/v2/Users?filter=userName eq "ada@example.com"
```

Filterable: `id`, `userName`, `externalId`, `active`, `displayName`,
`emails.value`, `name.givenName`, `name.familyName`. Groups: `id`,
`displayName`, `externalId`.

A filter this server cannot answer is refused with `invalidFilter`.

The filter is parsed into a syntax tree and never concatenated into SQL. Every
attribute maps to a known column through a closed list, and every literal is a
bound parameter, including the wildcards in `co`, `sw` and `ew`, which are
escaped so a value cannot smuggle one.

## Errors

| Status | When |
| --- | --- |
| 400 | A filter, a patch, or a body this server cannot act on. Carries a `scimType`. |
| 401 | No token, or a token that is revoked, expired or never existed. All four answer the same. |
| 403 | The only owner would be removed, no seat is free, or the plan does not include SCIM. |
| 404 | No such resource. **A delete for an unknown user is a 404 and is fine**, because deprovisioning arrives twice more than anything else. |
| 409 | `uniqueness`: another entry has that `userName`, or another member signs in with it. |
| 412 | A stale `If-Match`. Fetch the resource again and retry. |
| 429 | Rate limited. Bursts of 200 are absorbed; a first directory sync will not trip it. |
| 500 | Ours, and the only case a client should retry. Logged here with the underlying cause. |

## What is audited

Every write: `scim.user.created`, `scim.user.activated`,
`scim.user.deactivated`, `scim.user.updated`, `scim.user.deleted`,
`scim.user.removal_refused`,
`scim.group.created`, `scim.group.replaced`, `scim.group.deleted`. The audit log
is append-only and hash chained, and the application role holds `INSERT` and
`SELECT` on it and nothing else, so those entries cannot be rewritten by the
thing being audited.

## What is not here yet

- **`sort`** and **bulk operations**. Both are declared unsupported.
- **A reconciliation report** showing drift between your directory and this
  organisation. The data is all present; the report is not written.
- **Group-to-role mapping through SCIM.** Groups sync, and a group can carry a
  role, but the mapping is configured through the single sign-on connection
  rather than through SCIM.

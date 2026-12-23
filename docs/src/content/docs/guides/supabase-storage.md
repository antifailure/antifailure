---
title: Supabase Storage
description: How an environment whose database is not Supabase answers an application's Supabase Storage calls, and what it leaves out.
sidebar:
  order: 42
---

An application that keeps files in Supabase Storage builds
`https://<project>.supabase.co/storage/v1` from its own configuration. In an
environment whose database is not Supabase's (a Docker container, Neon or another
Postgres) there is no Supabase project behind that address, and the keys the
application holds are production's. Without a rule the call reaches production,
which is exactly what an environment must not do.

With any database other than `supabase`, `af init` drafts this rule:

```yaml
egress:
  rules:
    - host: "*.supabase.co"
      mode: emulate
      emulator: supabase-storage
      paths:
        - /storage/v1
```

The sidecar answers `/storage/v1` itself, at the project's own host name, so the
application changes nothing. Every other path on that host, the database,
`/auth/v1` and `/rest/v1` included, is refused by the default rule. They are not
emulated, and an answer that looked right would be believed.

Do not write `mode: allow` for `*.supabase.co` in its place. That rule is refused
when the manifest loads, because with a database that is not Supabase's nothing
confines it to one project, and it would send the application's production key
to the real service.

With `database.provider: supabase` nothing changes: the environment is its own
Supabase project and reaches its own storage.

## Why this one runs in the sidecar

Antifailure does not write emulators for Azure, AWS or Google, because LocalStack,
Azurite and the others are better than a copy. This is the exception, and the
reason is specific. The official Supabase storage container needs a Postgres
with Supabase's roles, which a Docker database does not have, and it verifies
every request against a JWT secret that the application's production keys were
not signed with. The emulator registry cannot hand a container the environment's
database address or a generated secret. Running the container would have meant
rewriting every key in every service, which is a larger change to the
application than this feature exists to avoid.

So the handler is a small piece of code inside the sidecar, answering in
Supabase's response shapes. It makes no network call and holds its state in
memory.

## What it answers

| Area | Calls |
| --- | --- |
| Buckets | create, list, get, update, empty, delete |
| Objects | upload (multipart or raw body, `x-upsert`), replace, download, public download, info, exists, list with prefixes and folders, remove one or many, move, copy |
| Signed URLs | sign one or many, download with the token, create a signed upload URL, upload with the token |
| Reads | `Range` requests, `ETag`, `Last-Modified`, `Content-Disposition` for `download` on signed URLs |

Per-bucket `file_size_limit` and `allowed_mime_types` are enforced. Whole
environment limits are 64 MiB per object, 256 MiB in total, 1000 buckets and
100000 objects.

## Who may read what

No key is verified, and a production key is accepted. It is not stored, logged or
sent anywhere. What the emulator reads from a key is its role. A JWT's `role` claim is read without
checking the signature, `sb_secret_` keys count as the service role, and
everything else, including `sb_publishable_` keys and a request with no key, is
anonymous. The service role reads any bucket. An anonymous caller reads only a
public bucket, and a private one answers `Bucket not found`, as Supabase does.

## What it does not do

- **Row level security.** Policies are not evaluated, so uploads, moves and
  deletes are accepted from any caller. A bug that depends on a policy refusing
  a write does not show up here.
- **Resumable uploads, image transformations, the S3 protocol, `list-v2`,
  vector storage and Iceberg.** Each is answered `501` with a message
  that says it is not emulated, so an application using one fails where you can
  see it. Object versions are not kept either. A `transform` option on a signed URL is ignored, and the original image is
  served.
- **Persistence.** Objects live in memory and are gone with the environment.
  Production's buckets are not recreated, so an application that assumes a bucket
  exists must create it, as it would against a new Supabase project.
- **A browser.** A page that loads files straight from
  `<project>.supabase.co` needs the browser to reach the sidecar as well, which
  is not covered here.

Related: [egress](/docs/concepts/egress), [Azure](/docs/guides/azure).

---
title: Leaked keys
description: Every run reads the files in your repository and stops the merge when one holds a live key.
sidebar:
  order: 22
---

A key committed to a repository works for anyone who can read the repository,
and it keeps working after the line is deleted. Every run reads every file git
tracks, whatever the change touched, and fails when it finds one. There is
nothing to set up. A key that was already in the code of a test is a warning in
a pull request that does not touch it, because most of those are made up. So is
an old private key in any file, because nothing in it says what it opens.

The report names the kind of key, the file and the lines. It never shows the key.

## What it finds

- Private keys, including one hidden in base64.
- Live keys from Stripe, GitHub, AWS, Google Cloud, Azure, Slack, OpenAI,
  Anthropic, Supabase, Neon and npm.

Sandbox keys, such as a Stripe test key, are left alone. So are the keys in
provider manuals and text that only stands for a key, such as a row of x. A key
is left alone only for what it is, never for what is written near it.

## When it finds one

Revoke the key at the provider first. Then load the new one from the
environment, and delete the old one from the file.

If the key was made up for a test, say so on the same line or the line above:

```ts
// antifailure: test key
const token = makeBelieveToken;
```

The words cover one key: one on the same line, or the first on the next line.
Mark each test key on its own. The words work in any kind of file, including the
line before a PEM block. A marked key in a file your change touches is a
warning, so that somebody looks at it. In any other file the report only counts
it.

## Choosing what each finding does

```yaml
policy:
  security:
    security.secret_exposure.in_repository: fail
    security.secret_exposure.private_key_in_test: warn
    security.secret_exposure.in_untouched_test: warn
    security.secret_exposure.private_key_untouched: warn
    security.secret_exposure.public_identifier: ignore
    security.secret_exposure.marked_as_test: warn
    security.secret_exposure.not_checked: warn
```

These are the defaults.

- `in_repository` is a live key or a private key in any tracked file.
- `private_key_in_test` is a private key in a test file. Most are made for the
  test, so it warns.
- `in_untouched_test` is any other key in the code of a test that a pull request
  into the default branch does not touch. Everywhere else such a key counts as
  `in_repository`: on the main branch, in a merge queue, in settings such as YAML,
  and when the change cannot be read. So does a Google service account key, which
  names its account. Settings written as code, such as `environment.test.ts`,
  count as code.
- `private_key_untouched` is a private key outside the tests, in a file that the pull
  request does not touch. Many projects keep one for a test server. If something
  real trusts it, replace it. On the main branch in CI, and in a merge queue, it
  counts as `in_repository`. A key in settings that names its service, such as a
  Stripe key, counts as `in_repository` everywhere.
- `public_identifier` is a live value the provider treats as public: a Stripe
  publishable key, a Twilio account identifier, or the key field of a Firebase
  app configuration.
- `marked_as_test` is a key marked as made up for a test, in a file this change
  touches.
- `not_checked` lists the files that could not be read in full. A key in the part
  that was not read would not be found.

## What it does not find

- A password, or a key from a provider that is not listed above.
- A key in the git history that is no longer in a file.
- A file git does not track, a submodule that is not checked out, and the
  content of a file kept in Git LFS.
- A key inside a compressed file.

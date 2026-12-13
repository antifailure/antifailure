---
title: Mocking
description: Answering an API from fixtures when it has no sandbox worth using.
sidebar:
  order: 14
---

Some third party APIs have no sandbox, or one that does not resemble the real
thing. `mock` answers them from a fixture pack, with no network involved at all.

```yaml
egress:
  rules:
    - host: api.clearbit.com
      mode: mock
      fixtures: ./fixtures/clearbit
      note: "no sandbox; these are recordings of real responses"
```

## Fixture packs

A pack is one JSON file, named by `fixtures`, that holds a list of routes. Each
route is a method, a path, a status and an answer. Packs for common APIs ship
with the engine and need no `fixtures` path; a pack in the repository is for
your own third parties and for cases the shipped ones do not cover.

A route matches on method and path, and on any `when` conditions it names. A
condition can test a request body field, a query parameter (`query.NAME`), a
request header (`header.NAME`) or a value from either (`param.NAME`), and each
value is `*` for present, `prefix:X` for a value that starts with X, or an exact
match. The most specific route wins, so a general route for `GET /v1/people/{id}`
and one with a `when` on a body field can coexist.

A route answers with `body` (JSON), `text` (verbatim, for server sent events and
other text that is not one JSON value), or `body_base64` (for binary). `headers`
adds response headers. `literal` answers exactly as written, with no placeholder
filled in. `discard` drains an upload and keeps none of it, so the decision log
records how many bytes arrived and their type.

## Nothing matched

```
AF-NET-010 No mock matched GET /v1/companies/find on api.clearbit.com.
  Next: Add a fixture for it, or change the rule to another mode.
```

The request is refused rather than answered with something invented, because a
plausible wrong answer is worse than a refusal: it produces a green run that
proves nothing.

Three ways forward: record the fixture, use [`synth`](/docs/guides/synth) if the
shape matters more than the content, or set the host to `block` and check what
your application does when the service is unavailable.

## Recording

A pack can be made from what the real service answered, so a fixture is never
written by hand from a guess. Set `record: true` on a rule in `allow` or
`sandbox` mode, run the flow, then run:

```
af net record --host api.clearbit.com
```

The command reads what the sidecar kept for that host, writes
`fixtures/api.clearbit.com.json` and prints the rule to use. Put that rule in
place of the recording rule, or remove `record: true`, and the next run answers
from the pack instead of reaching the service. `--out` writes the pack somewhere
else, `--force` replaces an existing pack, and `--dry-run` builds the pack and
writes nothing.

Nothing is recorded unless a rule asks for it. `record` is refused on `mock`,
`capture`, `block`, `emulate` and `synth`, because those modes do not make a
real call, so there is no real response to keep.

**What is kept.** The method, the path, the status, the media type and the
response body. The query string is dropped from the path, so a route answers
every query for that path. One response is kept per method, path and status, and
the first one wins: recording the same route again does not change a fixture you
have already reviewed. The sidecar keeps at most 200 responses per host in one
run.

**What is never kept.** Request headers, request bodies and query values are
never read, so a credential in them cannot reach a recording. Response headers
are not kept either, except the media type.

**Which bodies are kept.** Text, JSON, XML and form encoded responses, and a
response compressed with gzip, which is decoded for the copy only. The copy is
capped at 256 KiB. A body over the cap, or one in another type such as an image
or a PDF, is not kept: the route answers with no body, and the command says which
route and why. A body in a type the sanitizer cannot read as structure is dropped
the same way, because a stub is safe to commit and a leaked token is not.

**Paths.** A path segment that looks like a credential or a long token, and the
tail of a Slack, Discord or Teams webhook path, becomes a placeholder, and a UUID
becomes `{id}`. This over-redacts: a segment such as a long model name can be
replaced too, and the route then matches any value in that position.

**Secrets and personal data.** The sidecar removes them before anything is
written. A field named like a credential (token, secret, password, cookie, api
key and similar) is replaced, and so is a value that has the shape of one, such
as a Stripe or OpenAI style key, a JSON web token, a private key or a signed URL
parameter. Email addresses, phone numbers, names and postal addresses are
replaced with obviously fake values. The replacement is made in the sidecar, so
a credential never reaches the container log, and the copy kept under
`.antifailure/recordings` is already clean. The sanitizer works from shapes, so
read the pack before you commit it.

**Markup.** A body that holds XML or HTML is cleaned element by element. When a
credential name and its value sit in different elements, or a token is split
across elements, the whole value is replaced instead of cleaned in place. A
recorded page that shows a credential-named tag as escaped text followed by more
content has its whole body replaced. One
case is not found: a long token of 32 or more letters and digits, or a phone
number, that is split between an attribute value and the text of its element.
Tokens with a known prefix, such as an `sk_` key, are found there too. Read the
pack before you commit it.

## Mock and capture

`capture` records what your application sent and answers with the provider's
success shape. `mock` answers with content from a fixture. Use `capture` when
you only need the call to succeed, such as sending mail, and `mock` when your
application reads the response and does something with it.

Resend, SendGrid, Postmark, Mailgun, Twilio, Amazon SES and Slack each have a
handler that answers what their own client library parses. For any other host,
capture records the body and answers `200 {}`, and it does that only when the
rule **names the host**. A host swept in by a leading wildcard is refused
instead, because an invented success is believed and nobody wrote that host
down. Name the host in a rule of its own to say you meant it.

Related: [egress](/docs/concepts/egress), [synth](/docs/guides/synth).

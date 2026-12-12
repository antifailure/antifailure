---
title: A pipeline with a worker, storage and third parties
description: Running a web app, a background worker, object storage, model APIs and social platforms in one environment where every outbound call gets an answer and none reaches a real service.
sidebar:
  order: 41
---

Many applications are not one web service. A web app writes a job row to
Postgres. A worker claims the row, asks a model API for a script and a voice,
runs ffmpeg, uploads the finished video to object storage, publishes it to a
social platform, and reads the customer's billing state from Stripe. The page a
person sees is the smallest part of that.

An environment can run all of it. The worker is an ordinary `kind: worker`
service. Every call it makes to the outside gets one of three answers, chosen
per host: an emulator running inside the environment, a pack of fixed answers
shaped exactly like the provider's, or a sandbox the provider itself runs. None
of them reaches a real account, and the worker's code does not change.

## The manifest

```yaml
version: 1
name: video-pipeline

services:
  - name: web
    kind: web
    command: npm run start
    port: 3000
  - name: worker
    kind: worker
    path: worker
    command: python -m worker.main
    depends_on: [web]
    env:
      - name: OPENAI_API_KEY
      - name: STRIPE_SECRET_KEY
        sandbox: true

database:
  provider: docker

egress:
  default: block
  rules:
    - host: api.openai.com
      mode: mock
      note: "model calls cost nothing and return the same answer twice"
    - host: "*.blob.core.windows.net"
      mode: emulate
      emulator: azure-blob
    - host: open.tiktokapis.com
      mode: mock
    - host: open-upload.tiktokapis.com
      mode: mock
    - host: api.stripe.com
      mode: sandbox
      credential: STRIPE_SECRET_KEY

invariants:
  - name: every-job-is-published
    description: A job the worker has had time for is published.
    sql: SELECT id FROM render_jobs WHERE status <> 'published'
    timeout: 3m
    wait: 5s
```

Nothing else is reachable. A host with no rule is refused, and `af net explain`
says which rule would have to exist.

## What answers each call

| The worker calls | Rule | Answered by |
| --- | --- | --- |
| Postgres | `database` | A branch of the golden, with masked data. |
| `api.openai.com`, `api.anthropic.com` | `mock` | The shipped packs: chat, responses, embeddings, speech, transcription and images for OpenAI, messages for Anthropic. |
| `*.blob.core.windows.net` | `emulate` | Azurite, at the provider's own host name. See [Azure](/docs/guides/azure). |
| `open.tiktokapis.com`, `graph.facebook.com`, `www.googleapis.com`, `api.x.com`, `api.linkedin.com` | `mock` | The shipped publishing packs. |
| `api.elevenlabs.io`, `api.replicate.com`, `queue.fal.run`, Azure Speech | `mock` | The shipped speech and video model packs. |
| `api.stripe.com` | `sandbox` | Stripe's own test mode. |

`af init` writes these rules for the dependencies it finds, so a repository
that lists `openai`, `tweepy` or `replicate` starts with a rule for each.

## The worker

A `worker` has no port and no URL. It starts after the services it depends on,
and receives the environment's proxy settings and the certificate authority the
environment trusts, so a plain HTTP client reaches the sidecar the way it
reaches the internet in production. It gets `DATABASE_URL` for its own branch.
The worker polls or listens exactly as it does elsewhere; nothing about it is
special.

The one thing a worker changes is timing. A web request returns, and a worker's
work finishes later. A check that runs the moment the workflows end looks at a
job that has not been claimed yet. An invariant with a `timeout` is asked again
every `wait` until it returns no rows or the timeout passes, so a job that
publishes in time passes and one that never does fails with the last rows as
evidence. See [invariants](/docs/guides/invariants).

## Models

The OpenAI pack answers the way the SDKs read the answer. A chat completion
carries every field the SDK models, including usage. With `stream: true` the
reply is a Server-Sent Events stream of chunks that ends with `[DONE]`, and with
`stream_options.include_usage` it ends with the usage chunk first. The
Responses API streams its events in order. Embeddings are 1536 numbers, as
floats or as the base64 form the official SDKs ask for when you leave
`encoding_format` out. Speech returns a short, silent, valid audio file in the
format asked for, so an ffmpeg step downstream has something to decode.

Every answer is obviously synthetic, and none of it echoes the prompt. The
limits are stated in the pack and in `af net log`:

- Tool and function calling answer in plain text, because the pack cannot read
  the tools array.
- A `json_schema` response format answers `{}`, because the pack cannot invent an
  object for your schema. A caller that needs fields from it needs a pack of its
  own.
- Anthropic `tool_use` and thinking blocks are not produced.

A pack of your own wins a tie against a shipped one, so a route you write for a
host overrides the shipped route for the same request. See [mocking](/docs/guides/mocking).

## Publishing

Each publishing pack answers the whole publish flow with synthetic ids: TikTok's
creator query, upload initialization and status, Instagram's container create,
status and publish, YouTube's resumable session and the final video resource,
X's post and chunked media upload, and LinkedIn's post and video upload. A
publish returns an id, a status poll says the work is finished, and the worker
moves on.

**Uploads are counted and thrown away.** A video sent to a publishing host is
read to the end, so the client sees a normal upload, and nothing of it is kept,
hashed or logged. `af net log` shows how many bytes arrived and their media
type, and that is all there is to know about it.

What the packs cannot do is stated in each pack. The common ones: a chunked
upload that expects a partial-content answer between chunks is answered as
finished on the first, a status poll never reports a failure, and a response
shape the provider's public documentation does not show is not shipped, so a
request for it is refused with a skeleton to fill in rather than answered with a
guess.

## Seeing what happened

```
af net log
```

lists every request the environment made, the rule that decided it, and for a
mocked request the pack and route that answered. If something the worker needs
is missing, the refusal names the request and prints the route to add:

```
af net explain POST https://open.tiktokapis.com/v2/post/publish/video/init/
```

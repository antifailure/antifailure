---
title: Webhooks
description: Inbound callbacks reach an environment that has no public address.
sidebar:
  order: 6
---

An environment is not on the internet, so a provider cannot call it. Without
something in between, every flow that waits for a callback stops halfway: a
checkout that never completes, a subscription that never activates, a webhook
handler nothing has ever exercised.

A rule with a `webhook_path` closes that loop. When a sandboxed provider emits
an event, it is delivered to that path on the service that owns it.

```yaml
egress:
  rules:
    - host: api.stripe.com
      mode: sandbox
      credential: STRIPE_SECRET_KEY
      webhook_path: /api/webhooks/stripe
```

## Signatures verify

The delivery is signed the way the provider signs it, with the sandbox signing
secret, so your existing verification code runs and passes. A webhook handler
that skips verification in previews is a handler nobody has tested, and the
first time it matters is in production.

The secret is derived per environment and handed to every service under the
provider's conventional name: `STRIPE_WEBHOOK_SECRET`, `GITHUB_WEBHOOK_SECRET`,
`RESEND_WEBHOOK_SECRET`. `af webhook list` names the variable for each provider.
An application that reads the same value under a name of its own says so with
`from`, and receives what the environment will sign with:

```yaml
services:
  - name: api
    env:
      - name: AF_STRIPE_WEBHOOK_SECRET
        from: STRIPE_WEBHOOK_SECRET
```

`af explain` reports that variable as coming from the environment's webhook
signing secrets. A value typed into the manifest instead would be the first
thing to drift from the one the sender uses, and every event would then be
refused as unsigned by the very verification this exists to exercise.

## The GitHub App's own key

A GitHub App is three credentials, and the webhook secret is only one of them.
The other two are the numeric App id and the private key the App signs its JWT
with, and an application that reads all three usually refuses to start with
some of them: a webhook secret with no private key is an endpoint that verifies
deliveries and can do nothing with them.

So a manifest that declares a webhook path for GitHub is offered a private key
as well, under `GITHUB_APP_PRIVATE_KEY`, generated for the life of the
environment:

```yaml
services:
  - name: api
    env:
      - name: AF_GITHUB_APP_ID
        value: "1"
      - name: AF_GITHUB_APP_PRIVATE_KEY
        from: GITHUB_APP_PRIVATE_KEY
      - name: AF_GITHUB_APP_WEBHOOK_SECRET
        from: GITHUB_WEBHOOK_SECRET
```

It is a real RSA key in PKCS#8, because the applications that read one reject a
placeholder, and it is a different key in every environment. It authenticates
nothing: GitHub has never seen it, and `api.github.com` is reachable only if
your own egress rules allow it.

Exporting `GITHUB_APP_PRIVATE_KEY` yourself wins over the generated one, for
the case where you are rehearsing against an App you really registered.

Writing the key into the manifest instead is the thing this replaces. A
manifest is committed, so a key written there is a key in the repository for as
long as the file is there, and the engine refuses a value that carries one.

## Delivery failed

```
AF-NET-012 The webhook could not be delivered to web: connection refused.
```

The service was not accepting connections when the event arrived. Usually the
event was emitted during startup, before the service was ready. Setting
`health_path` to something that answers only when the application is genuinely
ready is what fixes it, rather than a longer timeout.

A 4xx or 5xx from your handler is not this error. That is delivered and
recorded, and `af net log` shows the status, because a handler that returns 500
is a bug in the handler and reporting it as a delivery failure would point at
the wrong place.

## Retries

A provider retries the same event with the same identifier, and a handler that
is right about that does nothing the second time. Two triggers a second apart
are two different events, so to rehearse a retry pin the identifier:

```sh
af webhook trigger stripe invoice.paid --set event_id=evt_retry_1
af webhook trigger stripe invoice.paid --set event_id=evt_retry_1
```

`event_id` is the one `--set` name that is not a payload field. The MCP tool
`send_webhook_event` takes it the same way, in `fields`.

## Replaying

```sh
af net log              # every decision, including deliveries and what answered
af net log --blocked    # only what was refused
```

Every delivery is recorded, so a handler that failed can be examined against
exactly what it received rather than against what you think it received.

## Scheduled routes

A platform cron is the same problem the other way round: the host calls a path of
your application on a schedule, with a secret header, and in an environment
nothing has a clock to call it. A pipeline that runs on schedules was never
exercised, and every test passed over the part of the product that had not run
once.

`af init` reads `crons` and `schedules` out of `vercel.json` and `vercel.ts`
and writes each route that has a path as a service of `kind: cron` with a
`schedule`, a `health_path` that is the route, a `method` when it is not GET,
and `depends_on` naming the web service that serves it. No container is built or
started for one. A schedule whose target is a private function or a queue topic
has no address to call, so it is reported and not written.

```yaml
services:
  - name: tick
    kind: cron
    schedule: "* * * * *"
    health_path: /api/cron/tick
    depends_on: [web]
```

With the environment up, fire one now:

```sh
af cron list
af cron run tick
af cron run tick --expect-status 200 --expect-body '"ran"'
```

The request is the platform's: the route's method, and `Authorization: Bearer`
with the environment's `CRON_SECRET`. That value is made for the environment from
its identifier and a random key this project keeps in `.antifailure/cron.key`, so
an environment's identifier alone does not give it away. It is handed to the web
service the route belongs to and is never the one in your shell or your secret
store, so a route that checks the header takes the same branch it takes in
production. It is never printed: not in a log, an error or `af explain`, and a
response that echoes it is shown with the value hidden. A route that rejects the header answers 401 and `af cron run` exits
with the response shown. To prove the check works, assert the refusal with
`--expect-status 401` against a request the route should refuse. Without
`--expect-status` any 2xx passes. The MCP tools `list_scheduled_routes` and
`fire_scheduled_route` do the same for an agent, with the same assertions.

Nothing fires on the clock. The schedule is the record of when the platform
would, and a run that waited for the minute to turn would make two runs differ.
A cron that runs a `command` rather than calling a path cannot be fired this way
yet.

## Capture and mock modes

`capture` records outbound calls and does not generate events. `mock` answers
from a fixture pack, and a pack may include events to deliver, which is how a
provider with no sandbox still exercises a callback path.

Related: [egress](/docs/concepts/egress), [mocking](/docs/guides/mocking),
[sandbox credentials](/docs/guides/sandbox).

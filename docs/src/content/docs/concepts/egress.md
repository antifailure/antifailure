---
title: Network rules
description: Choose which outside APIs a test environment can call, and what happens to every other request.
sidebar:
  order: 5
---

An environment is a temporary copy of your app, and it cannot call the internet
until you allow it. You list the outside APIs your app uses in `antifailure.yaml`
and choose what happens to each one. This keeps a test from charging a card, emailing
a customer or filling your production error tracker.

```yaml
egress:
  default: block
  rules:
    - host: api.stripe.com
      mode: sandbox
      credential: STRIPE_SECRET_KEY
      webhook_path: /api/webhooks/stripe
      note: "Stripe has a real sandbox, so billing runs end to end"

    - host: api.resend.com
      mode: capture
      note: "mail goes to the inbox; no real address receives anything"

    - host: "*.ingest.sentry.io"
      mode: block
      note: "preview errors would drown the production feed"
```

All traffic leaves through a network proxy that applies these rules.

## The modes

| Mode | What happens |
| --- | --- |
| `block` | The request is refused with a reason. This is the default. |
| `allow` | The request goes to the real service, unread and unchanged. |
| `sandbox` | The request goes to the provider's sandbox, with your sandbox key added on the way out. |
| `capture` | The message is recorded in [the inbox](/docs/guides/inbox) and your app gets a success. Nothing is sent. |
| `mock` | The answer comes from a fixture file. Nothing is sent. |
| `emulate` | A local emulator answers, such as LocalStack for S3. |
| `synth` | A model makes up an answer, for an API with no sandbox and no fixture. Workflows that use it report `unverified`. |

With `sandbox`, your app only holds a placeholder. The proxy replaces it with the
key that `credential` names. A websocket is refused under `sandbox`, because the proxy
does not read what is sent inside one. Under `allow` it is passed on, and the log and the
report say that its inside was not looked at. `sandbox` and `emulate` need a rule of their own and
are refused as the default.

## The test browser

The browser that runs your workflows follows the same rules. It opens your
application directly. Everything else a page asks for goes through the proxy.

A workflow that signs in on another company's page needs a rule for that page:

```yaml
egress:
  default: block
  rules:
    - host: login.example.com
      mode: allow
      note: "the sign in page our workflow uses"
```

Without it the page never opens. The workflow is then blocked and not failed,
because the setup has a gap and your change is not to blame. Its result opens with
the host and the rule to add. An error of the application's own is still a failure,
and the refused host is named beside it. The same goes for a host you block on
purpose: your page has to work without it.

A rule with `mode: allow` opens the host for your services too, not only for the
browser. Look twice at a host that the change under test added.

The report lists every host your pages asked for and no rule mentions,
as one block to paste. Look for sign in pages, payment forms and scripts that come
from another host. A rule for `api.stripe.com` does not cover `js.stripe.com`.

A host that no workflow needed, such as a font, is a warning. Add it with
`mode: block` to stop hearing about it.

In `sandbox` mode the browser reaches the provider without the sandbox key, because
your customers' browsers do not have it. If the page sends a key of its own, the
report says so: that key is in your front end, where every visitor can read it.

A page can reach the addresses your services are published on, and nothing else on
the machine that runs the test. The names your services use for each other, such as
`http://api:4000`, do not work in a page, and the report names them on a line of their
own.

Phones and desktop applications do not follow these rules. When a run drives one, or
when the runner is older than this version, the report says that its counts are not
all that left.

## Check a rule

```sh
af net policy         # every rule in effect
af net explain GET https://api.stripe.com/v1/charges
af net log            # everything the environment tried
af net log --blocked  # only what was refused
```

```
GET https://api.stripe.com/v1/charges

  SANDBOX

  The rule for api.stripe.com decided sandbox because the host matches exactly.
  Stripe has a real sandbox, so billing runs end to end.

  Credential   STRIPE_SECRET_KEY, substituted at the proxy
  Webhooks     delivered to /api/webhooks/stripe

  No other rule matches this request.
```

When a request is refused, your app gets HTTP 403 with the reason in the body, or
a closed connection for HTTPS that the proxy does not read. `af net log --blocked`
always has the reason. Add a rule if your app needs that API. Leaving analytics and error tracking blocked is usually right.

## Settings for a rule

```yaml
    - host: api.github.com
      mode: allow
      methods: [GET]
      paths: ["/repos/acme"]
      rate_limit: 10/s
      note: "reading our own repositories only"
```

| Setting | What it does |
| --- | --- |
| `host` | The host the rule covers. Required. |
| `mode` | What happens to the request. Required. |
| `methods`, `paths` | Limit the rule to these. Other requests go to the next matching rule, then the default. |
| `rate_limit` | A limit such as `10/s` or `600/m`, for `allow` and `sandbox`. |
| `credential` | The variable that holds the sandbox key. |
| `webhook_path` | Where the provider's webhooks are delivered in your app. |
| `fixtures` | The fixture pack or OpenAPI document for `mock`. |
| `emulator` | The emulator for `emulate`. Required there and refused elsewhere. |
| `record` | `true` keeps a sanitized copy of each real response, for `allow` and `sandbox`. `af net record` turns them into fixtures. Off by default. |
| `note` | Why the rule exists. |

## Matching a path

A path in `paths` covers that path and everything under it. `/v1/charges` covers
`/v1/charges/ch_1` and not `/v1/chargesheet`. A star has no special meaning here.

The same path can be written in several ways, for example with a doubled slash, `..`
or percent encoding, and services read them differently. The proxy looks at every way
a service could read the path. If they all fall under the same rule, that rule
decides, so a storage key with a doubled slash works as usual.

If they fall under different rules, the request is refused, because the proxy cannot
know which way the service takes. The refusal names the path, both rules and a plain
spelling to send instead:

```
The path //v1/charges can be read in more than one way, and the readings fall under
different rules: the rule for api.example.com (allow) and the rule for api.example.com
with the path /v1/charges (mock). [...] Send it in its plain form, such as /v1/charges.
```

This is most often a client whose base address ends in a slash. A host whose rules
name no path is not affected. A request that is let through is sent on unchanged.

An address with no slash before its path, such as `https:v1/charges`, is answered with
a 400 on every host, because each service makes its own path of it.

Services also differ on letter case. A path that is only in another case than a rule's
path does not fall under that rule. If the rule is stricter than the one that does
apply, the request is refused: with a rule that blocks `/v1/charges`, `/V1/charges` is
refused too. To use both as different paths, name each in a rule.

Some services accept a header, such as `X-Original-URL` or `X-HTTP-Method-Override`,
that replaces the path or the method. A rule sees the path and the method of the
request, and not those headers.

## Matching a host

| Pattern | Matches |
| --- | --- |
| `api.stripe.com` | that host only |
| `10.0.0.1` | that address, and no name that resolves to it |
| `*.stripe.com` | one or more labels before `.stripe.com`, but not `stripe.com` itself |
| `email.*.amazonaws.com` | exactly one label at the star, such as a region |
| `*.s3.*.amazonaws.com` | an S3 bucket in any region |

A star must be a whole label, so `web-*.example.com` is refused. A bare `*` works
only with `block`. So does a pattern such as `*.com` or `*.co.uk`, which would
cover names anybody can register.

Write a name with other letters in its `xn--` form, which is what clients send.
A rule written with the letters is refused, and the error has the form to write. A request whose host is not a plain name or address is
answered with a 400.

The most specific rule wins, and order does not matter. An exact host beats a star
in the middle, and that beats a star at the front. Between two patterns with a star
at the front, the longer one wins.

**Take care with `*.` in `allow` or `sandbox`.** `*.zapier.com` lets out every host
under `zapier.com`, so a test could post to a live automation. `af net explain`,
`af net policy` and `af init` print a caution for these rules.

### Supabase hosts

If `database.provider` is `supabase`, each environment has its own Supabase
project. That project is allowed with no rule. Every other host under
`supabase.co`, `supabase.in` and `supabase.com` is refused, unless a rule names it
exactly.

With any other database, a wildcard in `allow` under Supabase's domains is refused
with `egress_wildcard_platform_allow`, because it could send your production key to
a real project. You can do one of these:

- Use `mode: emulate` with `emulator: supabase-storage` on `/storage/v1`.
- Name the exact project host. Your app's own key for that project is then sent to
  the real service, and `af up` prints a notice.

See [Supabase Storage](/docs/guides/supabase-storage).

## Capture

`capture` answers in the format each provider's client expects. It supports Resend,
SendGrid, Postmark, Mailgun, Twilio, Amazon SES and Slack.

For any other host that a rule names, it records the body and answers `200 {}`. A
host that only matches a leading `*.` or `default: capture` is refused, because a
made up success could hide a problem.

## Emulate

```yaml
    - host: "s3.*.amazonaws.com"
      mode: emulate
      emulator: aws
    - host: "*.s3.*.amazonaws.com"
      mode: emulate
      emulator: aws
      note: "the bucket is in the hostname, so this is a second rule"
```

Your app keeps its production settings. The real host name leads to the emulator,
so you do not change an endpoint or a client. The emulator runs beside your
services and has no internet access. The `Host` and `Authorization` headers reach
it unchanged.

An unknown emulator name stops `af up` before anything starts.

## Live credentials are refused

The proxy blocks any request it can read that carries a live key, in every mode
that reads the request. It checks headers, query parameters and bodies, including
JSON and forms. The refusal says what kind of key it found and where. The key is
never printed.

Replace the key with a sandbox one, or use `mode: sandbox`.

Limits of this check:

- It recognizes keys by the prefixes providers use.
- A request body over 8 MiB, or one it cannot decode, is refused.
- gRPC bodies are not read. Their headers are.
- HTTPS traffic to an `allow` host is not read, unless another rule for that host
  needs inspection.

## Always refused

Some requests are refused under any rule or default:

- **Private, loopback, link local and carrier grade addresses**, and names that
  resolve to them. This includes the cloud metadata address `169.254.169.254`.
- **DNS lookups other than addresses**, such as `TXT`, `NULL`, `CNAME` and `SRV`,
  for outside names.
- **A port chosen in the `Host` header.** HTTP and HTTPS use ports 80 and 443.

To reach a private address on purpose, name it in a rule. A wildcard does not count:

```yaml
    - host: 10.0.4.20
      mode: allow
      note: "the staging API on our own network"
```

## Certificate pinning

To read a request, the proxy presents its own certificate, which your services
trust. An app that pins a provider's certificate rejects it in every mode except
`allow` and `block`. Set the host to `allow`, or turn off pinning for tests.

## IPv6

IPv6 is off. A host with both kinds of address is reached over IPv4, and a host
with only IPv6 is refused with that reason. Set `egress.allow_ipv6: true` to allow
it. The same rules apply to both.

## Databases, brokers and other traffic that is not HTTP

To allow one of these connections, name the port in the rule:

```yaml
    - host: broker.example.com:5671
      mode: allow
```

A rule with no port opens no port of this kind. The connection must also use TLS
from the first byte, because the proxy reads the host name from the TLS handshake.
Use `amqps` on 5671, `rediss` on 6380, `SASL_SSL` for Kafka on 9093, or mail on 465.
Plain connections, and PostgreSQL, MySQL or mail that switches to TLS later, carry
no host name and are refused.

Only `block` and `allow` work here. The proxy cannot read the contents, so it
refuses `capture`, `mock`, `synth` and `sandbox` for these ports. It also refuses
the connection if any rule for that host and port uses `paths` or `methods`.

Antifailure knows the usual ports and names the protocol when it refuses one:

| Protocol | Ports |
| --- | --- |
| AMQP | 5671, 5672 |
| Kafka | 9092, 9093 |
| MongoDB | 27017 |
| Redis | 6379, 6380 |
| PostgreSQL | 5432 |
| MySQL | 3306 |
| Mail | 25, 465, 587 |
| MQTT | 8883 |
| LDAP | 636 |
| NATS | 4222 |
| SSH | 22 |

`af net log` marks these connections with `stream`, because their contents were
not read.

## Model calls made by the test agents

The agents that test your app run on your own machine, so these rules do not block
their model calls. You do not need a rule for Anthropic or OpenAI. A
[`synth`](/docs/guides/synth) rule's model call also needs none.

If your **app** calls a model, that is a normal outside call and needs a rule. See
[your own model key](/docs/guides/model-keys).

Related: [mocking](/docs/guides/mocking), [sandbox credentials](/docs/guides/sandbox),
[the inbox](/docs/guides/inbox), [webhooks](/docs/guides/webhooks).
